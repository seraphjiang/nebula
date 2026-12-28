package main

import (
	"encoding/json"
	"fmt"
	"net/url"

	"nebula.dev/nebula/core/server/alerting"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/notify"
)

// Configuration keys of alerting, anomaly detection and notifications (X34.2a, ADR 0010, docs/ALERTING.md 12, docs/NOTIFICATIONS.md 11).
// Only the keys are declared here; the services that read them are X34.2b to X34.2e. The security level lowers the limits (SECURITY-LEVELS
// C23 to C25) and a tenant may tighten them for itself, never loosen them.
func init() {
	i64 := func(v int64) *int64 { return &v }
	ik := func(name, env string, def, lo, hi int64, bound, desc string) config.Key {
		k := config.Key{Name: name, Type: config.Int, Default: def, Min: i64(lo), Max: i64(hi), Hot: true, Env: env, Description: desc}
		if bound != "" {
			k.Tenant, k.TenantBound = true, bound
		}
		return k
	}
	config.Default.Register(
		config.Key{Name: alerting.KeyEnabled, Type: config.Bool, Default: true, Hot: true, Tenant: true, Env: "NEBULA_ALERTING_ENABLED",
			Description: "Whether alert rule groups are evaluated. When off, groups stay stored and active but are not evaluated, and Home shows alerting as off (never silently). A tenant may turn it off for itself."},
		ik(alerting.KeyMaxRules, "NEBULA_ALERTING_MAX_RULES", 500, 1, 100000, "max", "Alert rules one workspace may have. A tenant may lower it for itself, never raise it."),
		ik(alerting.KeyMaxGroupRules, "NEBULA_ALERTING_MAX_GROUP_RULES", 50, 1, 50, "max", "Rules in one rule group (one scheduled evaluation). At most 50."),
		ik(alerting.KeyMaxSeries, "NEBULA_ALERTING_MAX_SERIES", 1000, 1, 100000, "max", "Series (alert instances) one rule may produce in one evaluation. More is an error state with a notice, never a silent cut."),
		ik(alerting.KeyGroupTimeoutSec, "NEBULA_ALERTING_GROUP_TIMEOUT_SECONDS", 20, 1, 300, "max", "Time budget of one rule group evaluation in seconds (at most half the interval is used)."),
		ik(alerting.KeyEvalBudgetPerMin, "NEBULA_ALERTING_EVAL_BUDGET_PER_MIN", 600, 1, 1000000, "max", "Query executions of alert evaluation one workspace may use per minute; over budget, evaluations are skipped and counted."),
		ik(alerting.KeyErrorPauseAfter, "NEBULA_ALERTING_ERROR_PAUSE_AFTER", 20, 1, 1000, "max", "Consecutive failed evaluations after which a rule is paused with a system notice."),
		config.Key{Name: alerting.KeyLabels, Type: config.JSON, Default: "[]", Hot: true, Tenant: true, Env: "NEBULA_ALERTING_LABELS",
			Description: "The label registry: a list of {key, enum, pattern, external}. A rule may only use these label keys, with values from the enum or matching the pattern. `external: true` lets the key appear in a message to an external channel. Empty (default): rules carry no labels.",
			Validate: func(v any) error {
				var reg alerting.LabelRegistry
				if err := jsonInto(v, &reg); err != nil {
					return fmt.Errorf("the label registry is a list of {key, enum, pattern, external}")
				}
				return reg.Valid()
			}},
		ik(alerting.KeyNoDataRounds, "NEBULA_ALERTING_NODATA_ROUNDS", 3, 1, 100, "", "Evaluation rounds without any series before a rule goes to the nodata state."),
		ik(alerting.KeySilenceMaxHours, "NEBULA_ALERTING_SILENCE_MAX_HOURS", 168, 1, 168, "max", "Longest silence or group pause in hours. The security level lowers it (strict 24, hardened 4). A tenant may lower it for itself, never raise it."),
		ik(alerting.KeyHistoryDays, "NEBULA_ALERTING_HISTORY_DAYS", 90, 1, 365, "max", "Days alert history is kept. The security level shortens it (strict 30, hardened 14). A tenant may shorten it for itself, never extend it."),
		config.Key{Name: alerting.KeyAgentTools, Type: config.Bool, Default: true, Hot: true, Tenant: true, Env: "NEBULA_ALERTING_AGENT_TOOLS",
			Description: "Whether the agent may list alerts and propose silences, pauses and draft rules. Silence and pause always need a person's approval, and the agent never activates a rule."},
		config.Key{Name: alerting.KeyAnomalyEnabled, Type: config.Bool, Default: true, Hot: true, Tenant: true, Env: "NEBULA_ANOMALY_ENABLED",
			Description: "Whether anomaly rules are fitted and evaluated."},
		ik(alerting.KeyAnomalyMaxModels, "NEBULA_ANOMALY_MAX_MODELS", 200, 1, 10000, "max", "Stored baselines (models) one workspace may have."),
		ik(alerting.KeyAnomalyMaxSeries, "NEBULA_ANOMALY_MAX_SERIES", 100, 1, 1000, "max", "Series one anomaly rule may follow."),
		config.Key{Name: alerting.KeyAnomalyAIExplain, Type: config.Bool, Default: false, Hot: true, Tenant: true, Env: "NEBULA_ANOMALY_AI_EXPLAIN",
			Description: "Whether a person may ask an AI model to explain a firing alert (through the AI gateway, its policy and its data class ceilings). Off by default. The explanation is shown to the requester only and never enters a notification."},

		config.Key{Name: notify.KeyThirdParty, Type: config.Bool, Default: false, Hot: true, Tenant: true, Env: "NEBULA_NOTIFY_THIRD_PARTY",
			Description: "Whether a workspace may create notification channels to hosts that are not on the operator's internal list (a chat service, a paging service). Off by default. Turning it on is not enough on its own: each channel needs its named host approved, and the security level may require the host on notify.allowed_hosts."},
		config.Key{Name: notify.KeyAllowedHosts, Type: config.List, Hot: true, Env: "NEBULA_NOTIFY_ALLOWED_HOSTS",
			Description: "Exact host names notification channels may reach. Empty (default): no restriction beyond the guarded dialer. When set, a channel to another host is refused at every send. At strict and hardened a third party host must be on this list."},
		config.Key{Name: notify.KeyInternalHosts, Type: config.List, Hot: true, Env: "NEBULA_NOTIFY_INTERNAL_HOSTS",
			Description: "Exact host names the operator treats as internal (a corporate mail relay or chat server): a channel to one of them is not a third party channel."},
		ik(notify.KeyRateTenantPerMin, "NEBULA_NOTIFY_RATE_TENANT_PER_MIN", 120, 1, 240, "max", "Notifications one workspace may send per minute. The security level lowers the ceiling (open 240, strict 60, hardened 30). Above it, messages are merged into digests."),
		ik(notify.KeyRateChannelPerMin, "NEBULA_NOTIFY_RATE_CHANNEL_PER_MIN", 30, 1, 600, "max", "Notifications one channel may send per minute."),
		ik(notify.KeyRateRecipientHour, "NEBULA_NOTIFY_RATE_RECIPIENT_PER_HOUR", 20, 1, 1000, "max", "Messages one address may receive per hour over all channels; more become one rate limited digest."),
		ik(notify.KeyMaxRecipients, "NEBULA_NOTIFY_MAX_RECIPIENTS", 25, 1, 25, "max", "Recipients of one message (at most 25)."),
		ik(notify.KeyStormThreshold, "NEBULA_NOTIFY_STORM_THRESHOLD", 10, 2, 1000, "max", "Messages per group and receiver within 5 minutes before one digest replaces them."),
		ik(notify.KeyQueueMax, "NEBULA_NOTIFY_QUEUE_MAX", 5000, 10, 100000, "max", "Queued messages one workspace may have; beyond it alert messages merge into the digest."),
		ik(notify.KeyRetryMax, "NEBULA_NOTIFY_RETRY_MAX", 5, 0, 10, "max", "Delivery attempts after the first before a message is dead lettered (spread over about 30 minutes)."),
		config.Key{Name: notify.KeyLinkOrigin, Type: config.String, Hot: true, Env: "NEBULA_NOTIFY_LINK_ORIGIN",
			Description: "The public origin (scheme://host, https) that links in notifications are built on, for example https://nebula.example.com. Empty (default): links are site paths only. A link is always this origin plus a checked path of the workspace, never data.",
			Validate: func(v any) error {
				s, _ := v.(string)
				if s == "" {
					return nil
				}
				u, err := url.Parse(s)
				if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
					return fmt.Errorf("the link origin is https://host with no path")
				}
				return nil
			}},
		config.Key{Name: notify.KeySystemReceivers, Type: config.List, Hot: true, Tenant: true, Env: "NEBULA_NOTIFY_SYSTEM_RECEIVERS",
			Description: "Channel ids that receive system notifications (a late scheduler, a failing channel, a security level alarm). Empty (default): only the banner and the audit log; nothing leaves the system."},
	)
}

// jsonInto decodes the canonical text of a JSON key.
func jsonInto(v any, out any) error {
	switch t := v.(type) {
	case config.JSONValue:
		return json.Unmarshal([]byte(t), out)
	case string:
		return json.Unmarshal([]byte(t), out)
	}
	return fmt.Errorf("not JSON")
}
