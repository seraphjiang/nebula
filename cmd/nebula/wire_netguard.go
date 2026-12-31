package main

import (
	"fmt"
	"strings"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector/netguard"
)

// Outbound network policy for connectors (SSRF). These are platform (operator) keys only: no tenant override, and a
// datasource's own config can only narrow what they allow, never widen it.
func init() {
	config.Default.Register(
		config.Key{Name: "connectors.allowed_address_ranges", Type: config.List, Env: "NEBULA_CONNECTORS_ALLOWED_RANGES", Hot: true,
			Description: "CIDRs or IPs connectors may reach although blocked by default (loopback, unspecified, multicast, and private ranges when connectors.block_private_ranges is on). Empty by default. Example for a local dev stack: 127.0.0.1/32. Cloud metadata and link-local addresses can never be allowed."},
		config.Key{Name: "connectors.extra_blocked_ranges", Type: config.List, Env: "NEBULA_CONNECTORS_EXTRA_BLOCKED_RANGES", Hot: true,
			Description: "CIDRs or IPs connectors must never reach, in addition to the built-in cloud metadata and link-local list. Cannot be overridden by connectors.allowed_address_ranges or by a datasource."},
		config.Key{Name: "connectors.block_private_ranges", Type: config.Bool, Default: true, Hot: true,
			Description: "Block RFC 1918 (10/8, 172.16/12, 192.168/16), unique local (fc00::/7) and shared (100.64/10) addresses for connectors, except ranges in connectors.allowed_address_ranges. On by default; in dev mode (server.dev) it is off unless set explicitly."},
		config.Key{Name: "connectors.allow_insecure_tls", Type: config.Bool, Default: false, Hot: true,
			Description: "Let a datasource turn TLS verification off (tlsInsecureSkipVerify). Off by default; a datasource cannot enable it for itself."},
		config.Key{Name: "connectors.allow_aws_environment_credentials", Type: config.Bool, Default: false, Hot: true,
			Description: "Let an OpenSearch datasource sign with the server's own AWS identity (AWS_* environment variables, a web identity token, the container credentials endpoint or the instance role) with awsCredentials \"environment\", instead of keys stored in the datasource. Off by default: it lends the server's IAM permissions to whoever can edit a datasource, so grant the server's role only what those datasources may read. A datasource cannot enable it for itself."},
		config.Key{Name: "connectors.aws_environment_tenants", Type: config.List, Env: "NEBULA_CONNECTORS_AWS_ENVIRONMENT_TENANTS", Hot: true,
			Description: "The workspaces (tenant ids) whose datasources may use awsCredentials \"environment\". Empty (the default): none, so connectors.allow_aws_environment_credentials alone lends the server's role to nobody."},
		config.Key{Name: "connectors.aws_environment_hosts", Type: config.List, Env: "NEBULA_CONNECTORS_AWS_ENVIRONMENT_HOSTS", Hot: true,
			Description: "Host patterns (an exact name, or *.suffix) that may receive a request signed with the server's own AWS identity, in addition to the AWS OpenSearch endpoints of the datasource's region and service (the OpenSearch Service and Serverless endpoint names, one label in front of the region and service, as listed in docs/AWS.md). Empty: the AWS endpoints only. Never an IP address."},
		config.Key{Name: "connectors.aws_environment_identity", Type: config.String, Env: "NEBULA_CONNECTORS_AWS_ENVIRONMENT_IDENTITY", Hot: true,
			Description: "The operator's name for the role that awsCredentials \"environment\" lends (for example search-reader-prod). A datasource that uses it must carry the same awsIdentityLabel, and the audit rows of that datasource name it. Empty: environment credentials are refused."},
	)
}

// netguardPolicy resolves the connector network policy from configuration.
func netguardPolicy(cf *config.Config) (netguard.Policy, error) {
	ranges, err := netguard.ParseRanges(cf.List("connectors.allowed_address_ranges"))
	if err != nil {
		return netguard.Policy{}, fmt.Errorf("connectors.allowed_address_ranges: %w", err)
	}
	extra, err := netguard.ParseRanges(cf.List("connectors.extra_blocked_ranges"))
	if err != nil {
		return netguard.Policy{}, fmt.Errorf("connectors.extra_blocked_ranges: %w", err)
	}
	block := cf.Bool("connectors.block_private_ranges")
	if cf.Bool("server.dev") && cf.Source("connectors.block_private_ranges") == config.LayerDefault {
		block = false
	}
	return netguard.Policy{Allowed: ranges, BlockPrivate: block, AllowInsecureTLS: cf.Bool("connectors.allow_insecure_tls"), AllowAWSEnvironmentCredentials: cf.Bool("connectors.allow_aws_environment_credentials"),
		AWSEnvironmentTenants: cf.List("connectors.aws_environment_tenants"), AWSEnvironmentHosts: cf.List("connectors.aws_environment_hosts"), AWSEnvironmentIdentity: strings.TrimSpace(cf.String("connectors.aws_environment_identity")), ExtraBlocked: extra}, nil
}

// applyNetguard installs the policy now and again whenever one of its keys changes.
func applyNetguard(cf *config.Config, log interface{ Warn(string, ...any) }) error {
	p, err := netguardPolicy(cf)
	if err != nil {
		return err
	}
	netguard.SetPlatform(p)
	cf.Watch(func(config.Change) {
		if np, err := netguardPolicy(cf); err != nil {
			log.Warn("connector network policy not updated", "err", err.Error())
		} else {
			netguard.SetPlatform(np)
		}
	}, "connectors.allowed_address_ranges", "connectors.block_private_ranges", "connectors.allow_insecure_tls", "connectors.allow_aws_environment_credentials", "connectors.aws_environment_tenants", "connectors.aws_environment_hosts", "connectors.aws_environment_identity", "connectors.extra_blocked_ranges")
	return nil
}
