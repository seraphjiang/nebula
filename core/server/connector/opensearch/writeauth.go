package opensearch

import (
	"context"
	"encoding/json"
	"net/http"

	"nebula.dev/nebula/core/server/connector/internal/cx"
)

// WriteAuth signs the requests of another caller (the sample data writer, X50.1) for an OpenSearch domain (service es) or Serverless collection
// (service aoss) datasource with authType sigv4, with the same rules the connector applies to its own calls: stored keys or the server's own AWS
// identity behind the operator switch, the workspace list, the role label and the endpoint host rules, and the same credential cache. There is no
// second copy of the signing code.
type WriteAuth struct{ s *session }

// WriteAuth validates a sigv4 datasource's stored config and secrets (no network, no context needed) and returns its signer. The gates that need the
// workspace and the operator's policy run in Check and again in Sign.
func (c *Connector) WriteAuth(cfg json.RawMessage, secrets map[string]string) (*WriteAuth, error) {
	s := session{now: c.opt.Now, conn: c}
	if err := c.cfgS.Strict("config", cfg, &s.cfg); err != nil {
		return nil, err
	}
	if s.cfg.AuthType != "sigv4" {
		return nil, cx.Errf(cx.KindBadRequest, "authType is not sigv4")
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	raw, _ := json.Marshal(secrets)
	if err := c.secS.Strict("secrets", raw, &s.sec); err != nil {
		return nil, err
	}
	if s.cfg.Service == "" {
		s.cfg.Service = "es"
	}
	if s.cfg.AWSCredentials == "environment" {
		if s.sec.AWSAccessKeyID != "" || s.sec.AWSSecretAccessKey != "" || s.sec.AWSSessionToken != "" {
			return nil, cx.Errf(cx.KindBadRequest, "awsCredentials environment uses the server's own AWS identity: remove the stored AWS keys from this datasource")
		}
		s.env = true
	} else if s.sec.AWSAccessKeyID == "" || s.sec.AWSSecretAccessKey == "" {
		return nil, cx.Errf(cx.KindBadRequest, "authType sigv4 needs awsAccessKeyId and awsSecretAccessKey secrets (or awsCredentials environment, when the operator allows it)")
	}
	if s.cfg.Region == "" {
		return nil, cx.Errf(cx.KindBadRequest, "authType sigv4 needs the region")
	}
	return &WriteAuth{s: &s}, nil
}

// Check applies the gates for the server's own identity (nothing for stored keys) so a refusal comes before any request is built.
func (w *WriteAuth) Check(ctx context.Context) error {
	if w.s.env {
		return checkEnvironmentUse(ctx, w.s.cfg)
	}
	return nil
}

// Sign signs req, whose body is body, in place.
func (w *WriteAuth) Sign(ctx context.Context, req *http.Request, body []byte) error {
	return w.s.sign(ctx, req, body)
}

// Aoss is true for a Serverless collection: no refresh parameter, no document ids, no index settings (it offers a subset of the API).
func (w *WriteAuth) Aoss() bool { return w.s.cfg.Service == "aoss" }

// NoLocal is true when the request carries the server's own identity, so a local address is never dialled whatever the operator allowed.
func (w *WriteAuth) NoLocal() bool { return w.s.env }

// UseAWSEnv replaces the sources of the server's AWS identity of the registered connector and returns a function that restores them (tests only).
func UseAWSEnv(e *AWSEnv) (restore func()) {
	old := std.opt.AWS
	std.opt.AWS = e
	std.creds = &credCache{}
	return func() { std.opt.AWS = old; std.creds = &credCache{} }
}
