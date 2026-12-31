package opensearch

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strings"

	"nebula.dev/nebula/core/server/connector/internal/cx"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/tenant"
)

// Who may be sent the server's own AWS identity (p73a, R159-01).
//
// awsCredentials "environment" signs a request with a role that belongs to the server, not to the workspace. Signing puts the access key id and the
// whole session token on the wire, so the host that receives the request must be one the operator can vouch for. Four things have to hold, each
// checked when the datasource is saved and again on every call, before the credentials are even looked up:
//
//  1. the operator switch is on (connectors.allow_aws_environment_credentials) and this workspace is named in connectors.aws_environment_tenants
//     (empty: nobody, so the switch alone lends nothing);
//  2. the datasource carries awsIdentityLabel equal to connectors.aws_environment_identity, the operator's name of the lent role (audit rows name it);
//  3. baseUrl is https, on the default port, and its host is an AWS OpenSearch endpoint for the datasource's own region and service
//     (<name>.<region>.es.amazonaws.com or <name>.<region>.aoss.amazonaws.com, and the .com.cn forms in a cn- region), or matches an operator
//     pattern in connectors.aws_environment_hosts; never an IP address, never a user name in the URL;
//  4. the connection itself refuses loopback, unspecified, multicast and link-local addresses whatever name resolved to them (the check runs on the
//     address that is dialed, so a changed DNS answer cannot turn an allowed name into the server itself), and redirects are never followed.
//
// A request that fails any of these never gets a signature and never reads a credential.

const envLabelMax = 64

func envRefusal(format string, a ...any) error { return cx.Errf(cx.KindBadRequest, format, a...) }

// hostLabelOK is one DNS label of a name we are willing to talk about.
func hostLabelOK(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for _, r := range l {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// cleanHost lower-cases a host and refuses anything that is not a plain DNS name: an IP literal, a trailing dot, an empty or odd label.
func cleanHost(h string) (string, bool) {
	h = strings.ToLower(h)
	if h == "" || len(h) > 253 {
		return "", false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return "", false
	}
	for _, l := range strings.Split(h, ".") {
		if !hostLabelOK(l) {
			return "", false
		}
	}
	return h, true
}

// awsEndpointHost reports whether host is an AWS OpenSearch endpoint of region and service: exactly one name label, then region, service and the AWS
// domain of the region's partition.
func awsEndpointHost(host, region, service string) bool {
	if !regionRe.MatchString(region) || (service != "es" && service != "aoss") {
		return false
	}
	suffixes := []string{"." + region + "." + service + ".amazonaws.com"}
	if strings.HasPrefix(region, "cn-") {
		suffixes = []string{"." + region + "." + service + ".amazonaws.com.cn"}
	}
	for _, sfx := range suffixes {
		if !strings.HasSuffix(host, sfx) {
			continue
		}
		name := strings.TrimSuffix(host, sfx)
		if hostLabelOK(name) { // one label: no dots, so nothing can be put in front of the endpoint's own name
			return true
		}
	}
	return false
}

// patternMatch is an operator pattern: an exact name, or "*.suffix" (one or more labels in front of the suffix).
func patternMatch(pat, host string) bool {
	pat = strings.ToLower(strings.TrimSpace(pat))
	if strings.HasPrefix(pat, "*.") {
		sfx := pat[1:]                       // ".suffix"
		if !strings.Contains(sfx[1:], ".") { // "*.com" is not a pattern for one organisation
			return false
		}
		return strings.HasSuffix(host, sfx) && len(host) > len(sfx)
	}
	return pat != "" && pat == host
}

// environmentEndpointOK is rule 3 for an already parsed base URL.
func environmentEndpointOK(u *url.URL, region, service string, patterns []string) error {
	if u.Scheme != "https" {
		return envRefusal("awsCredentials environment sends the server's AWS identity: baseUrl must be https")
	}
	if u.User != nil {
		return envRefusal("awsCredentials environment: baseUrl must not contain a user name or password")
	}
	if p := u.Port(); p != "" && p != "443" {
		return envRefusal("awsCredentials environment: baseUrl must use the default https port")
	}
	host, ok := cleanHost(u.Hostname())
	if !ok {
		return envRefusal("awsCredentials environment: baseUrl must name an AWS OpenSearch endpoint, not an address or an unusual name")
	}
	if awsEndpointHost(host, region, service) {
		return nil
	}
	for _, p := range patterns {
		if patternMatch(p, host) {
			return nil
		}
	}
	return envRefusal("awsCredentials environment: baseUrl must be an AWS OpenSearch endpoint for region %s and service %s (<name>.%s.%s.amazonaws.com), or a host the operator listed in connectors.aws_environment_hosts", region, service, region, service)
}

// checkEnvironmentUse is rules 1 to 3 for a config. It reads the operator's policy and the workspace from ctx and returns the refusal in words a
// workspace administrator can act on. It never reads or returns a credential.
func checkEnvironmentUse(ctx context.Context, cfg config) error {
	pol := netguard.Platform()
	if !pol.AllowAWSEnvironmentCredentials {
		return envRefusal("awsCredentials environment is disabled by the operator (connectors.allow_aws_environment_credentials); store the keys in the datasource instead")
	}
	tn, err := tenant.ID(ctx)
	if err != nil || tn == "" {
		return envRefusal("awsCredentials environment is not available here: no workspace")
	}
	allowed := false
	for _, t := range pol.AWSEnvironmentTenants {
		if strings.TrimSpace(t) == tn {
			allowed = true
		}
	}
	if !allowed {
		return envRefusal("awsCredentials environment is not enabled for this workspace: ask the operator to list it in connectors.aws_environment_tenants")
	}
	want := pol.AWSEnvironmentIdentity
	if want == "" {
		return envRefusal("awsCredentials environment is not set up: the operator has not named the role in connectors.aws_environment_identity")
	}
	if cfg.AWSIdentityLabel != want {
		return envRefusal("awsCredentials environment needs awsIdentityLabel to be the operator's name for the role it lends (connectors.aws_environment_identity)")
	}
	u, err := cx.ParseBaseURL(cfg.BaseURL)
	if err != nil {
		return err
	}
	service := cfg.Service
	if service == "" {
		service = "es"
	}
	return environmentEndpointOK(u, cfg.Region, service, pol.AWSEnvironmentHosts)
}

// CheckConfig is run by the datasource service when a datasource is created or changed: a configuration that could never be used for what it asks
// is refused at save time, with the same rules the call applies again.
func (c *Connector) CheckConfig(ctx context.Context, raw json.RawMessage) error {
	var cfg config
	if err := c.cfgS.Strict("config", raw, &cfg); err != nil {
		return nil // the schema check reports it
	}
	if cfg.AuthType != "sigv4" || cfg.AWSCredentials != "environment" {
		return nil
	}
	if err := checkEnvironmentUse(ctx, cfg); err != nil {
		var ce *cx.Error
		if errors.As(err, &ce) {
			return errors.New(ce.Msg)
		}
		return err
	}
	return nil
}

// CheckSecrets refuses, at save time, the mix that fails on every call: the server's own identity together with keys stored in the datasource.
func (c *Connector) CheckSecrets(_ context.Context, raw json.RawMessage, secrets map[string]string) error {
	var cfg config
	if err := c.cfgS.Strict("config", raw, &cfg); err != nil || cfg.AuthType != "sigv4" || cfg.AWSCredentials != "environment" {
		return nil
	}
	for _, k := range []string{"awsAccessKeyId", "awsSecretAccessKey", "awsSessionToken"} {
		if secrets[k] != "" {
			return errors.New("awsCredentials environment uses the server's own AWS identity: remove the stored AWS keys from this datasource (or set awsCredentials to stored)")
		}
	}
	return nil
}

// LentIdentity is the operator's name of the role a datasource uses, "" when it uses none: audit rows carry it.
func (c *Connector) LentIdentity(raw json.RawMessage) string {
	var cfg config
	if err := c.cfgS.Strict("config", raw, &cfg); err != nil || cfg.AuthType != "sigv4" || cfg.AWSCredentials != "environment" {
		return ""
	}
	l := cfg.AWSIdentityLabel
	if len(l) > envLabelMax {
		l = l[:envLabelMax]
	}
	return l
}
