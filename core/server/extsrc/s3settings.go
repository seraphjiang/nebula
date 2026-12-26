package extsrc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/s3"
)

// s3SettingsSchema is shared by the s3 source and the s3 package store. There is deliberately no field for a key or
// secret: credentials come from credentialsRef, resolved through the vault (tenant sources) or the operator's
// environment (platform sources).
var s3SettingsSchema = json.RawMessage(`{
 "type":"object","additionalProperties":false,"required":["bucket"],
 "properties":{
  "bucket":{"type":"string","pattern":"^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$"},
  "prefix":{"type":"string","maxLength":512,"description":"Key prefix inside the bucket, e.g. nebula/extensions/"},
  "region":{"type":"string","pattern":"^[a-z0-9-]{2,32}$","description":"Default us-east-1"},
  "endpoint":{"type":"string","maxLength":512,"description":"S3 compatible endpoint (http or https URL). Empty means Amazon S3. Subject to the operator network allowlist."},
  "credentialsRef":{"type":"string","maxLength":256,"pattern":"^(vault|env|file):.+$","description":"secretRef to {accessKeyId, secretAccessKey, sessionToken}; omit for anonymous read"}
 }}`)

type s3Settings struct {
	Bucket         string `json:"bucket"`
	Prefix         string `json:"prefix"`
	Region         string `json:"region"`
	Endpoint       string `json:"endpoint"`
	CredentialsRef string `json:"credentialsRef"`
}

func s3ClientFromSettings(env Env, settings json.RawMessage) (*S3Client, error) {
	var s s3Settings
	if err := json.Unmarshal(settings, &s); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	cfg := S3Config{Endpoint: s.Endpoint, Bucket: s.Bucket, Region: s.Region, Prefix: s.Prefix}
	if s.CredentialsRef != "" {
		// A tenant admin may only point at its own vault; env: and file: read the operator's machine and are for
		// operator configuration alone. Without this a tenant could read any environment variable as "credentials".
		scheme, _, _ := strings.Cut(s.CredentialsRef, ":")
		if (env.Scope == ScopeTenant && scheme != "vault") || (env.Scope == ScopePlatform && scheme == "vault") {
			return nil, fmt.Errorf("%w: credentialsRef %q: %s sources use %s", ErrInvalid, scheme+":...", env.Scope, map[Scope]string{ScopeTenant: "vault:extsrc/<name>", ScopePlatform: "env:<VAR> or file:<path>"}[env.Scope])
		}
		if env.Scope == ScopeTenant && !strings.HasPrefix(s.CredentialsRef, "vault:"+VaultPrefix) {
			return nil, fmt.Errorf("%w: credentialsRef must be vault:%s<name>", ErrInvalid, VaultPrefix)
		}
		if env.Secret == nil {
			return nil, fmt.Errorf("%w: credentialsRef is set but this server has no secret resolver", ErrInvalid)
		}
		ref := s.CredentialsRef
		cfg.CredFunc = func(ctx context.Context) (s3.Credentials, error) {
			m, err := env.Secret(ctx, env.Scope, ref)
			if err != nil {
				return s3.Credentials{}, fmt.Errorf("credentialsRef: %w", err)
			}
			return s3.Credentials{AccessKeyID: m["accessKeyId"], SecretAccessKey: m["secretAccessKey"], SessionToken: m["sessionToken"]}, nil
		}
	}
	return NewS3Client(cfg, env.httpClient(), env.Now)
}

func (e Env) httpClient() *http.Client {
	if e.HTTP != nil {
		return e.HTTP()
	}
	return netguard.NewClient(netguard.Options{})
}
