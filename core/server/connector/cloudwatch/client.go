package cloudwatch

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

const maxResponseBytes = 32 << 20

var (
	regionRE = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]+)+-[0-9]{1,2}$`)

	// endpointFor builds the base URL for a service. Only tests replace it; config never carries a host,
	// so a stored datasource cannot point the server at an arbitrary address.
	endpointFor = func(service, region string) string {
		suffix := "amazonaws.com"
		if strings.HasPrefix(region, "cn-") {
			suffix = "amazonaws.com.cn"
		}
		return "https://" + service + "." + region + "." + suffix + "/"
	}
	now = time.Now

	httpClient = &http.Client{
		// Never follow redirects: a signed request must not be replayed to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

type instanceCfg struct {
	Region         string `json:"region"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

type session struct {
	region  string
	creds   credentials
	timeout time.Duration
}

func vErr(msg, hint string) error { return apierr.Validation(msg, hint) }

func newSession(raw json.RawMessage, secrets map[string]string) (*session, error) {
	var c instanceCfg
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := dec.Decode(&c); err != nil {
			return nil, vErr("invalid cloudwatch config: "+err.Error(), "See the connector config schema.")
		}
	}
	if !regionRE.MatchString(c.Region) {
		return nil, vErr("region is missing or malformed", "Use an AWS region id such as us-east-1.")
	}
	if c.TimeoutSeconds < 0 || c.TimeoutSeconds > 300 {
		return nil, vErr("timeoutSeconds must be between 1 and 300", "")
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = 60
	}
	s := &session{region: c.Region, timeout: time.Duration(c.TimeoutSeconds) * time.Second}
	s.creds = credentials{secrets["accessKeyId"], secrets["secretAccessKey"], secrets["sessionToken"]}
	if s.creds.AccessKeyID == "" || s.creds.SecretAccessKey == "" {
		return nil, vErr("secrets accessKeyId and secretAccessKey are required", "Store both in the vault.")
	}
	return s, nil
}

// post sends one signed POST and returns the body of a 2xx response; anything else becomes an apierr.
func (s *session) post(ctx context.Context, service, contentType, target string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointFor(service, s.region), bytes.NewReader(body))
	if err != nil {
		return nil, apierr.Internal()
	}
	req.Header.Set("Content-Type", contentType)
	if target != "" {
		req.Header.Set("X-Amz-Target", target)
	}
	signV4(req, body, s.creds, s.region, service, now())
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, apierr.New(http.StatusBadGateway, "upstream_unreachable", "cannot reach "+service+" endpoint", "Check the region and network egress.")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, apierr.New(http.StatusBadGateway, "upstream_error", "failed reading "+service+" response", "")
	}
	if len(data) > maxResponseBytes {
		return nil, apierr.New(http.StatusBadGateway, "upstream_too_large", "response exceeds size limit", "Narrow the query or time range.")
	}
	if resp.StatusCode/100 != 2 {
		return nil, mapAWSError(resp.StatusCode, data)
	}
	return data, nil
}

// mapAWSError turns the XML (Query protocol) or JSON (1.1) error body into an apierr.
func mapAWSError(status int, body []byte) error {
	code, msg := "", ""
	trim := bytes.TrimSpace(body)
	if len(trim) > 0 && trim[0] == '{' {
		var j struct {
			Type    string `json:"__type"`
			Message string `json:"message"`
			Msg     string `json:"Message"`
		}
		_ = json.Unmarshal(trim, &j)
		code, msg = j.Type, j.Message+j.Msg
	} else {
		var x struct {
			Error struct{ Code, Message string }
		}
		_ = xml.Unmarshal(trim, &x)
		code, msg = x.Error.Code, x.Error.Message
	}
	if i := strings.LastIndexAny(code, "#:"); i >= 0 {
		code = code[i+1:]
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	detail := strings.TrimSpace(code + ": " + msg)
	switch {
	case status == 429 || strings.Contains(code, "Throttl") || code == "LimitExceededException":
		return apierr.New(http.StatusTooManyRequests, "upstream_rate_limited", "AWS throttled the request ("+detail+")", "Retry later or reduce query volume.")
	case status == 401 || status == 403 || code == "AccessDenied" || code == "AccessDeniedException" ||
		code == "InvalidClientTokenId" || code == "SignatureDoesNotMatch" || code == "ExpiredToken" ||
		code == "ExpiredTokenException" || code == "UnrecognizedClientException" || code == "MissingAuthenticationToken":
		return apierr.New(http.StatusBadGateway, "upstream_unauthorized", "AWS rejected the credentials or permissions ("+detail+")", "Check the stored keys and the IAM policy (cloudwatch:GetMetricData, ListMetrics, logs:StartQuery, GetQueryResults).")
	case code == "ResourceNotFoundException" || code == "ResourceNotFound" || status == 404:
		return apierr.New(http.StatusNotFound, "upstream_not_found", "AWS resource not found ("+detail+")", "Check log group names and region.")
	case status == 400 && code != "":
		return apierr.Validation("AWS rejected the query ("+detail+")", "Fix the query and retry.")
	case status >= 500:
		return apierr.New(http.StatusBadGateway, "upstream_error", fmt.Sprintf("AWS returned %d (%s)", status, detail), "Retry later.")
	}
	return apierr.New(http.StatusBadGateway, "upstream_error", fmt.Sprintf("AWS returned %d (%s)", status, detail), "")
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// timeoutErr converts our own deadline into a gateway timeout, leaving caller cancellation untouched.
func timeoutErr(parent context.Context, err error, what string) error {
	if err == nil {
		return nil
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return apierr.New(http.StatusGatewayTimeout, "upstream_timeout", what+" did not finish before the timeout", "Narrow the time range or raise timeoutSeconds.")
	}
	return err
}
