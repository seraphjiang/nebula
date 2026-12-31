package secscan

import (
	"encoding/json"
	"net"
	"path"
	"regexp"
	"strings"
)

// manifestRules documents the manifest checks (findings are built in scanManifest).
var manifestRules = []Rule{
	{ID: "MAN-PARSE", Severity: High, Category: "manifest", Message: "nebula.json is missing or is not valid JSON", Fix: "Fix the manifest."},
	{ID: "MAN-PERM-HTTP-WILDCARD", Severity: High, Category: "permissions", Message: "http permission allows any host", Fix: "Name the exact hosts (http:https://api.example.com). Egress goes through the operator's network guard, but a wildcard grants all of it."},
	{ID: "MAN-PERM-HTTP-PLAIN", Severity: Medium, Category: "permissions", Message: "http permission over plain http", Fix: "Use https."},
	{ID: "MAN-PERM-HTTP-INTERNAL", Severity: High, Category: "permissions", Message: "http permission names a loopback, link-local or private address", Fix: "An extension must not be granted the operator's internal network (SSRF)."},
	{ID: "MAN-PERM-DATASOURCE-ALL", Severity: Medium, Category: "permissions", Message: "datasource:* reads every data source of the tenant", Fix: "Name the data source types the extension needs (datasource:<type>)."},
	{ID: "MAN-PERM-SECRET", Severity: Medium, Category: "permissions", Message: "secret:<name> hands a vault secret to the extension's server part", Fix: "Prefer a data source (the host injects credentials) over a raw secret."},
	{ID: "MAN-PERM-PAGE", Severity: Medium, Category: "permissions", Message: "page:capture / page:context lets the extension read what is on screen", Fix: "Ask only when the feature is a screenshot or page snapshot; the dialog tells the person."},
	{ID: "MAN-PERM-MCP", Severity: Medium, Category: "permissions", Message: "mcp:<server> lets the extension call tools of an MCP server", Fix: "Name only the servers the extension needs."},
	{ID: "MAN-PERM-ACCESS", Severity: High, Category: "permissions", Message: "access:admin / access:share / agent:admin / center:admin lets the extension change who holds roles, who can open a document, or the agent provider key and endpoint", Fix: "Only first-party extensions that are the access or sharing page need it; a third-party extension must not ask for it."},
	{ID: "MAN-PERM-AGENT", Severity: Low, Category: "permissions", Message: "agent:invoke can send page data to the model provider", Fix: "Document what is sent."},
	{ID: "MAN-PERM-EVENTS-WILDCARD", Severity: Medium, Category: "permissions", Message: "events permission with a wildcard", Fix: "Name the topics."},
	{ID: "MAN-PERM-MANY", Severity: Low, Category: "permissions", Message: "more than 8 permissions requested", Fix: "Split the extension or drop permissions it does not use."},
	{ID: "MAN-PERM-UNKNOWN", Severity: Medium, Category: "permissions", Message: "permission string the scanner does not know", Fix: "Check the spelling; unknown permissions are ignored by the host and may mean a newer manifest."},
	{ID: "MAN-PERM-NOTIFY", Severity: Medium, Category: "permissions", Message: "notify:provide or notify:send: the extension provides a notification channel type or sends messages through the tenant's channels", Fix: "Declare the egress hosts exactly; the install dialog lists them. Third party channels are off by default (notify.third_party)."},
	{ID: "MAN-PERM-ALERTS", Severity: Medium, Category: "permissions", Message: "alerts:write or alerts:silence: the extension creates alert rules, acknowledges alerts or mutes notifications as the signed-in person", Fix: "Ask for alerts:read only when the extension just shows alerts. Rules still wait for the approval of their group and a silence has a reason and an end."},
	{ID: "MAN-NOTIFY-HOST", Severity: High, Category: "permissions", Message: "a notification channel type names a wildcard, an IP address, a loopback, private or internal host as its egress host", Fix: "Name one exact public host. A channel is a data egress sink; the dialer refuses internal addresses again at send."},
	{ID: "MAN-NOTIFY-WASM", Severity: Medium, Category: "supply-chain", Message: "a channel adapter or a detector is WASM code in the data path (messages or series pass through it); the scanner does not look inside .wasm", Fix: "Prefer a declarative adapter (core does the transport). A WASM detector gets numbers only and runs with fuel and memory limits."},
	{ID: "MAN-NOTIFY-OPEN-HOST", Severity: Info, Category: "permissions", Message: "a channel type names no egress host: the tenant names it in each channel instance and an admin approves it", Fix: "No action; the approval dialog shows the host."},
	{ID: "MAN-CSP-UNSAFE", Severity: High, Category: "csp", Message: "manifest declares a CSP with unsafe-eval, unsafe-inline for scripts, a wildcard or a remote origin", Fix: "An extension may only narrow the shell CSP, never widen it."},
	{ID: "MAN-CSP-MISSING", Severity: Info, Category: "csp", Message: "manifest declares no csp; the extension runs under the shell page's CSP (docs/ISOLATION.md) and cannot narrow it", Fix: "No action today: the manifest schema has no csp field (listed as an architecture gap in docs/SECURITY-SCANNING.md)."},
	{ID: "MAN-URL-REMOTE", Severity: High, Category: "supply-chain", Message: "a path field (entry, styles, wasm, icon, screenshots, preview, bundle) is a remote or data URL", Fix: "Reference files inside the package; the package is what was signed."},
	{ID: "MAN-URL-PLAIN", Severity: Medium, Category: "supply-chain", Message: "manifest contains an http:// (not https) URL", Fix: "Use https."},
	{ID: "MAN-PATH-ESCAPE", Severity: High, Category: "path-traversal", Message: "a manifest path is absolute or contains ..", Fix: "Use package-relative paths without .."},
	{ID: "MAN-HASH-MISSING", Severity: Low, Category: "integrity", Message: "no integrity list: the directory has no .nebulaext/hashes.json and the manifest pins no sha256 of the web entry", Fix: "Run nebula ext pack; installs only accept packages with a hash list. Pin web.integrity once the schema has it."},
	{ID: "MAN-HASH-UNCOVERED", Severity: High, Category: "integrity", Message: "a file in the package is not covered by the hash list", Fix: "Rebuild with nebula ext pack."},
	{ID: "MAN-ISOLATION-SHADOW", Severity: Info, Category: "isolation", Message: "web.isolation is shadow: the web part runs in the shell realm (not a hostile-code boundary)", Fix: "Third-party packs should use isolation iframe once available (docs/ISOLATION.md)."},
	{ID: "MAN-WASM-LIMITS", Severity: Low, Category: "dos", Message: "server part declares no memory or time limit", Fix: "Declare memoryMb and timeoutMs."},
	{ID: "MAN-WASM-LIMITS-HIGH", Severity: Medium, Category: "dos", Message: "server part asks for limits above the default host ceilings (256 MB memory, 30 s per call, 32 concurrent calls, 4096 KB response)", Fix: "Lower memoryMb, timeoutMs, maxConcurrent and maxResponseKb to what the extension needs; the server refuses limits above its ceiling unless the operator raises wasm.max_* (R143-04)."},
	{ID: "MAN-CORE-CLAIM", Severity: Medium, Category: "trust", Message: "coreExtension is set; only first-party extensions of the repository may set it", Fix: "Remove the field for third-party extensions."},
}

var permRe = regexp.MustCompile(`^(datasource:(\*|[a-z0-9-]+)|http:[^\s]+|kv|settings|kv:read:[a-z0-9]+(\.[a-z0-9-]+)+|events:[A-Za-z0-9._-]+|secret:[A-Za-z0-9_-]+|viz:render|notify:provide|notify:send|alerts:read|alerts:write|alerts:silence|access:share|access:admin|agent:admin|center:admin|agent:invoke|agent:contribute|page:capture|page:context|journey:emit|mcp:[a-z0-9-]+)$`)

var privHost = regexp.MustCompile(`(?i)^(localhost|.*\.local|.*\.internal|127\.|10\.|192\.168\.|169\.254\.|172\.(1[6-9]|2\d|3[01])\.|0\.0\.0\.0|\[?::1\]?|\[?fe80|metadata\.google)`)

// scanManifest checks nebula.json. files is the package or directory listing (for the hash and path checks); it may be nil.
func scanManifest(file string, raw []byte, hasHashList bool, isArchive bool) []Finding {
	var out []Finding
	add := func(id string, sev Severity, msg, snippet string) {
		var r Rule
		for _, x := range manifestRules {
			if x.ID == id {
				r = x
			}
		}
		if msg == "" {
			msg = r.Message
		}
		if sev < 0 {
			sev = r.Severity
		}
		out = append(out, Finding{Rule: id, Severity: sev, Category: r.Category, File: file, Message: msg, Fix: r.Fix, Snippet: snippet, Fingerprint: fingerprint(id, file, snippet)})
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		add("MAN-PARSE", -1, "", err.Error())
		return out
	}
	perms, _ := m["permissions"].([]any)
	if len(perms) > 8 {
		add("MAN-PERM-MANY", -1, "", "")
	}
	for _, p := range perms {
		s, _ := p.(string)
		switch {
		case !permRe.MatchString(s):
			add("MAN-PERM-UNKNOWN", -1, "", s)
		case s == "datasource:*":
			add("MAN-PERM-DATASOURCE-ALL", -1, "", s)
		case strings.HasPrefix(s, "secret:"):
			add("MAN-PERM-SECRET", -1, "", s)
		case s == "page:capture" || s == "page:context":
			add("MAN-PERM-PAGE", -1, "", s)
		case strings.HasPrefix(s, "mcp:"):
			add("MAN-PERM-MCP", -1, "", s)
		case s == "access:admin" || s == "access:share" || s == "agent:admin" || s == "center:admin":
			add("MAN-PERM-ACCESS", -1, "", s)
		case s == "notify:provide" || s == "notify:send":
			add("MAN-PERM-NOTIFY", -1, "", s)
		case s == "alerts:write" || s == "alerts:silence":
			add("MAN-PERM-ALERTS", -1, "", s)
		case s == "agent:invoke":
			add("MAN-PERM-AGENT", -1, "", s)
		case strings.HasPrefix(s, "events:") && strings.Contains(s, "*"):
			add("MAN-PERM-EVENTS-WILDCARD", -1, "", s)
		case strings.HasPrefix(s, "http:"):
			h := strings.TrimPrefix(s, "http:")
			hostPart := strings.TrimPrefix(strings.TrimPrefix(h, "https://"), "http://")
			hostPart = strings.SplitN(hostPart, "/", 2)[0]
			switch {
			case h == "*" || strings.HasPrefix(hostPart, "*") || hostPart == "" || strings.HasPrefix(hostPart, "*."), h == "https://*", h == "http://*":
				add("MAN-PERM-HTTP-WILDCARD", -1, "", s)
			case privHost.MatchString(strings.Split(hostPart, ":")[0]) || privHost.MatchString(hostPart):
				add("MAN-PERM-HTTP-INTERNAL", -1, "", s)
			case strings.HasPrefix(h, "http://"):
				add("MAN-PERM-HTTP-PLAIN", -1, "", s)
			}
		}
	}
	scanNotifyContributions(m, add)
	if v, ok := m["coreExtension"].(bool); ok && v {
		add("MAN-CORE-CLAIM", -1, "", "coreExtension: true")
	}
	// CSP: the schema has no such field today; a manifest that declares one must only narrow.
	for _, key := range []string{"csp", "contentSecurityPolicy"} {
		if v, ok := m[key]; ok {
			checkCSP(add, key, v)
		}
	}
	web, _ := m["web"].(map[string]any)
	if web != nil {
		if v, ok := web["csp"]; ok {
			checkCSP(add, "web.csp", v)
		}
	}
	if web != nil {
		if _, ok := m["csp"]; !ok && web["csp"] == nil {
			add("MAN-CSP-MISSING", -1, "", "")
		}
		if iso, _ := web["isolation"].(string); iso == "" || iso == "shadow" {
			add("MAN-ISOLATION-SHADOW", -1, "", "")
		}
		if _, pinned := web["integrity"]; !pinned && !hasHashList {
			add("MAN-HASH-MISSING", -1, "", "")
		}
	}
	if srv, ok := m["server"].(map[string]any); ok {
		lim, _ := srv["limits"].(map[string]any)
		mem, _ := lim["memoryMb"].(float64)
		to, _ := lim["timeoutMs"].(float64)
		conc, _ := lim["maxConcurrent"].(float64)
		resp, _ := lim["maxResponseKb"].(float64)
		if lim == nil || mem == 0 || to == 0 {
			add("MAN-WASM-LIMITS", -1, "", "")
		}
		if mem > 256 || to > 30000 || conc > 32 || resp > 4096 {
			add("MAN-WASM-LIMITS-HIGH", -1, "", "")
		}
	}
	// Paths and URLs.
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch t := v.(type) {
		case string:
			isPath := pathKeys[key]
			low := strings.ToLower(t)
			switch {
			case isPath && (regexp.MustCompile(`^[a-z][a-z0-9+.-]*:`).MatchString(low) || strings.HasPrefix(low, "//")):
				add("MAN-URL-REMOTE", -1, "", key+": "+clip(t))
			case isPath && (path.IsAbs(t) || strings.HasPrefix(t, "\\") || hasDotDot(t)):
				add("MAN-PATH-ESCAPE", -1, "", key+": "+clip(t))
			case strings.HasPrefix(low, "http://") && !strings.Contains(low, "localhost"):
				add("MAN-URL-PLAIN", -1, "", key+": "+clip(t))
			}
		case []any:
			for _, e := range t {
				walk(key, e)
			}
		case map[string]any:
			for k, e := range t {
				if k == "schema" || k == "optionsSchema" || k == "editorSchema" || k == "configSchema" || k == "credentialSchema" || k == "querySchema" {
					continue // JSON Schemas carry $id/$ref URLs that are not fetched
				}
				walk(k, e)
			}
		}
	}
	walk("", m)
	return out
}

var pathKeys = map[string]bool{"entry": true, "bundledEntry": true, "styles": true, "wasm": true, "icon": true, "screenshots": true, "preview": true, "bundle": true}

func hasDotDot(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func clip(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

var cspBad = regexp.MustCompile(`(?i)'unsafe-eval'|'unsafe-inline'|'unsafe-hashes'|\*|https?:|wss?:|data:|blob:`)

func checkCSP(add func(string, Severity, string, string), key string, v any) {
	s, ok := v.(string)
	if !ok {
		b, _ := json.Marshal(v)
		s = string(b)
	}
	if cspBad.MatchString(s) {
		add("MAN-CSP-UNSAFE", -1, "", key+": "+clip(s))
	}
}

// scanNotifyContributions checks the channel types and detectors an extension contributes (X34.2a, ADR 0010).
func scanNotifyContributions(m map[string]any, add func(string, Severity, string, string)) {
	contrib, _ := m["contributes"].(map[string]any)
	notes, _ := contrib["notifications"].([]any)
	for _, n := range notes {
		nm, _ := n.(map[string]any)
		id, _ := nm["id"].(string)
		if ad, _ := nm["adapter"].(map[string]any); ad != nil {
			if k, _ := ad["kind"].(string); k == "wasm" {
				add("MAN-NOTIFY-WASM", -1, "", "notifications: "+clip(id))
			}
		}
		eg, _ := nm["egress"].(map[string]any)
		hosts, has := eg["hosts"].([]any)
		if eg != nil && has && len(hosts) == 0 {
			add("MAN-NOTIFY-OPEN-HOST", -1, "", "notifications: "+clip(id))
		}
		for _, h := range hosts {
			hs, _ := h.(string)
			if strings.ContainsAny(hs, "*[]:/") || privHost.MatchString(hs) || net.ParseIP(hs) != nil || strings.HasSuffix(hs, ".localhost") || regexp.MustCompile(`^[0-9.x]+$`).MatchString(hs) {
				add("MAN-NOTIFY-HOST", -1, "", "egress host: "+clip(hs))
			}
		}
	}
	dets, _ := contrib["detectors"].([]any)
	for _, d := range dets {
		dm, _ := d.(map[string]any)
		id, _ := dm["id"].(string)
		if rt, _ := dm["runtime"].(map[string]any); rt != nil {
			if k, _ := rt["kind"].(string); k == "wasm" {
				add("MAN-NOTIFY-WASM", -1, "", "detectors: "+clip(id))
			}
		}
	}
}
