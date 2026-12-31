package opensearch

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/connector/internal/cx"
	"nebula.dev/nebula/core/server/connector/netguard"
)

// Credentials from the server's own AWS identity (X46.1), the chain the AWS SDKs use, in this order: the AWS_* environment variables, a web identity
// token file (AWS_WEB_IDENTITY_TOKEN_FILE and AWS_ROLE_ARN: Kubernetes service accounts, EKS), the container credentials endpoint
// (AWS_CONTAINER_CREDENTIALS_RELATIVE_URI: ECS, Fargate) and the instance profile (EC2 instance metadata, IMDSv2 only).
//
// This lends the server's IAM permissions to a datasource, so it is a platform decision: a datasource asks for it with awsCredentials "environment"
// and it works only when the operator set connectors.allow_aws_environment_credentials (off by default). The endpoints it calls are fixed (the two
// link-local metadata addresses and the regional STS host), never a value a datasource supplies, and the clients refuse every other address. The
// resolved credentials are cached until shortly before they expire. Nothing here logs or returns a key, a token or a role name.

const (
	credRefreshBefore = 5 * time.Minute
	credFailureHold   = 15 * time.Second // a failed lookup is not repeated on every query
	credMaxBody       = 1 << 20
)

var (
	regionRe   = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	roleNameRe = regexp.MustCompile(`^[A-Za-z0-9+=,.@_-]{1,128}$`)
	roleArnRe  = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]{1,512}$`)
	relURIRe   = regexp.MustCompile(`^/[A-Za-z0-9._~%-][A-Za-z0-9._~/%-]{0,511}$`)
)

// AWSEnv is the source of the server's AWS identity. The zero value reads the real environment and the real endpoints; the fields exist so a test can
// point the chain at fixtures (they are never set from configuration).
type AWSEnv struct {
	Getenv   func(string) string
	ReadFile func(string) ([]byte, error)
	// IMDS, ECS and STS override the base URLs; STS takes the region. Client replaces the restricted clients (tests only).
	IMDS, ECS string
	STS       func(region string) string
	Client    *http.Client
	Now       func() time.Time
}

type credCache struct {
	mu      sync.Mutex
	cr      awsCreds
	expires time.Time // zero: does not expire
	have    bool
	failed  error
	failAt  time.Time
}

func (e *AWSEnv) env(k string) string {
	if e != nil && e.Getenv != nil {
		return e.Getenv(k)
	}
	return os.Getenv(k)
}

func (e *AWSEnv) read(p string) ([]byte, error) {
	if e != nil && e.ReadFile != nil {
		return e.ReadFile(p)
	}
	return os.ReadFile(p)
}

func (e *AWSEnv) now() time.Time {
	if e != nil && e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// restrictedClient is the client of one credential endpoint (dials that address only), or with an empty service any public address through the
// connector guard (STS).
func (e *AWSEnv) restrictedClient(svc netguard.MetadataService) *http.Client {
	if e != nil && e.Client != nil {
		return e.Client
	}
	if svc == "" {
		c, _ := cx.NewClient(cx.NetPolicy{}, cx.TLSOptions{})
		return c
	}
	return netguard.NewMetadataClient(svc)
}

func (e *AWSEnv) get(ctx context.Context, c *http.Client, method, u string, hdr map[string]string, body io.Reader) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, 0, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, credMaxBody))
	return b, resp.StatusCode, err
}

type resolved struct {
	cr      awsCreds
	expires time.Time
}

// resolve walks the chain once. The error names which sources were found and failed, never a value from them.
func (e *AWSEnv) resolve(ctx context.Context, cfgRegion string) (resolved, error) {
	if id, sec := e.env("AWS_ACCESS_KEY_ID"), e.env("AWS_SECRET_ACCESS_KEY"); id != "" && sec != "" {
		return resolved{cr: awsCreds{id, sec, e.env("AWS_SESSION_TOKEN")}}, nil
	}
	var tried []string
	if tf, arn := e.env("AWS_WEB_IDENTITY_TOKEN_FILE"), e.env("AWS_ROLE_ARN"); tf != "" && arn != "" {
		r, err := e.webIdentity(ctx, tf, arn, cfgRegion)
		if err == nil {
			return r, nil
		}
		tried = append(tried, "web identity token ("+err.Error()+")")
	}
	if rel := e.env("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI"); rel != "" {
		r, err := e.container(ctx, rel)
		if err == nil {
			return r, nil
		}
		tried = append(tried, "container credentials ("+err.Error()+")")
	}
	r, err := e.instanceProfile(ctx)
	if err == nil {
		return r, nil
	}
	tried = append(tried, "instance profile ("+err.Error()+")")
	return resolved{}, errors.New(strings.Join(tried, "; "))
}

func (e *AWSEnv) webIdentity(ctx context.Context, tokenFile, roleArn, cfgRegion string) (resolved, error) {
	if !roleArnRe.MatchString(roleArn) {
		return resolved{}, errors.New("AWS_ROLE_ARN is not a role ARN")
	}
	region := e.env("AWS_REGION")
	if region == "" {
		region = e.env("AWS_DEFAULT_REGION")
	}
	if region == "" {
		region = cfgRegion
	}
	if !regionRe.MatchString(region) {
		return resolved{}, errors.New("no valid AWS region for the STS endpoint")
	}
	tok, err := e.read(tokenFile)
	if err != nil || len(strings.TrimSpace(string(tok))) == 0 {
		return resolved{}, errors.New("the token file cannot be read")
	}
	stsURL := "https://sts." + region + ".amazonaws.com/"
	if e != nil && e.STS != nil {
		stsURL = e.STS(region)
	}
	form := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {roleArn}, "RoleSessionName": {"nebula-opensearch"},
		"WebIdentityToken": {strings.TrimSpace(string(tok))}, "DurationSeconds": {"3600"}}
	b, status, err := e.get(ctx, e.restrictedClient(""), http.MethodPost, stsURL, map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/xml"}, strings.NewReader(form.Encode()))
	if err != nil {
		return resolved{}, errors.New("STS did not answer")
	}
	if status != http.StatusOK {
		return resolved{}, fmt.Errorf("STS refused the token (status %d)", status)
	}
	var x struct {
		Credentials struct {
			AccessKeyID     string `xml:"AccessKeyId"`
			SecretAccessKey string `xml:"SecretAccessKey"`
			SessionToken    string `xml:"SessionToken"`
			Expiration      string `xml:"Expiration"`
		} `xml:"AssumeRoleWithWebIdentityResult>Credentials"`
	}
	if xml.Unmarshal(b, &x) != nil || x.Credentials.AccessKeyID == "" || x.Credentials.SecretAccessKey == "" {
		return resolved{}, errors.New("STS answered without credentials")
	}
	exp, _ := time.Parse(time.RFC3339, x.Credentials.Expiration)
	return resolved{cr: awsCreds{x.Credentials.AccessKeyID, x.Credentials.SecretAccessKey, x.Credentials.SessionToken}, expires: exp}, nil
}

type jsonCreds struct {
	Code            string
	AccessKeyID     string `json:"AccessKeyId"`
	SecretAccessKey string
	Token           string
	Expiration      string
}

func (j jsonCreds) resolved() (resolved, error) {
	if (j.Code != "" && j.Code != "Success") || j.AccessKeyID == "" || j.SecretAccessKey == "" {
		return resolved{}, errors.New("the endpoint answered without credentials")
	}
	exp, _ := time.Parse(time.RFC3339, j.Expiration)
	return resolved{cr: awsCreds{j.AccessKeyID, j.SecretAccessKey, j.Token}, expires: exp}, nil
}

func (e *AWSEnv) container(ctx context.Context, rel string) (resolved, error) {
	if !relURIRe.MatchString(rel) || strings.Contains(rel, "..") {
		return resolved{}, errors.New("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI is not a path")
	}
	base := netguard.MetadataBase(netguard.ContainerMetadata)
	if e != nil && e.ECS != "" {
		base = e.ECS
	}
	b, status, err := e.get(ctx, e.restrictedClient(netguard.ContainerMetadata), http.MethodGet, base+rel, nil, nil)
	if err != nil || status != http.StatusOK {
		return resolved{}, errors.New("the container endpoint did not answer")
	}
	var j jsonCreds
	if json.Unmarshal(b, &j) != nil {
		return resolved{}, errors.New("the container endpoint answered with something else")
	}
	return j.resolved()
}

func (e *AWSEnv) instanceProfile(ctx context.Context) (resolved, error) {
	if e.env("AWS_EC2_METADATA_DISABLED") == "true" {
		return resolved{}, errors.New("disabled by AWS_EC2_METADATA_DISABLED")
	}
	base := netguard.MetadataBase(netguard.InstanceMetadata)
	if e != nil && e.IMDS != "" {
		base = e.IMDS
	}
	c := e.restrictedClient(netguard.InstanceMetadata)
	tok, status, err := e.get(ctx, c, http.MethodPut, base+"/latest/api/token", map[string]string{"X-aws-ec2-metadata-token-ttl-seconds": "300"}, nil) // IMDSv2 only
	if err != nil || status != http.StatusOK || len(tok) == 0 || len(tok) > 1024 {
		return resolved{}, errors.New("the instance metadata service did not answer")
	}
	h := map[string]string{"X-aws-ec2-metadata-token": strings.TrimSpace(string(tok))}
	role, status, err := e.get(ctx, c, http.MethodGet, base+"/latest/meta-data/iam/security-credentials/", h, nil)
	name := strings.TrimSpace(strings.SplitN(string(role), "\n", 2)[0])
	if err != nil || status != http.StatusOK || !roleNameRe.MatchString(name) {
		return resolved{}, errors.New("this instance has no role")
	}
	b, status, err := e.get(ctx, c, http.MethodGet, base+"/latest/meta-data/iam/security-credentials/"+name, h, nil)
	if err != nil || status != http.StatusOK {
		return resolved{}, errors.New("the role credentials could not be read")
	}
	var j jsonCreds
	if json.Unmarshal(b, &j) != nil {
		return resolved{}, errors.New("the instance metadata service answered with something else")
	}
	return j.resolved()
}

// get returns cached credentials or resolves them. A failure is held for a few seconds so a broken host is not asked on every query.
func (c *credCache) get(ctx context.Context, e *AWSEnv, region string) (awsCreds, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := e.now()
	if c.have && (c.expires.IsZero() || now.Add(credRefreshBefore).Before(c.expires)) {
		return c.cr, nil
	}
	if c.failed != nil && now.Sub(c.failAt) < credFailureHold {
		return awsCreds{}, c.failed
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := e.resolve(cctx, region)
	if err != nil {
		// the detail (which identity sources the host has and why each failed) is for the operator; the datasource editor gets one plain sentence (R159-02)
		slog.Warn("the AWS identity of the server could not be resolved for a datasource", "detail", err.Error())
		c.failed, c.failAt, c.have = cx.Errf(cx.KindUnauthorized, "The server could not find AWS credentials in its own environment. Ask the person who runs this server."), now, false
		return awsCreds{}, c.failed
	}
	c.cr, c.expires, c.have, c.failed = r.cr, r.expires, true, nil
	return c.cr, nil
}
