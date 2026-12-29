package manifest

import (
	"strconv"
	"strings"
	"testing"
)

// contributes.notifications and contributes.detectors (X34.2a, ADR 0010, NOTIFICATIONS 3, ALERTING 8.1).

const goodChannel = `{"id":"acme.notify.webhook","title":"Webhook","engines":{"notify":"^1.0.0"},
 "adapter":{"kind":"declarative","protocol":"http-post","request":{"method":"POST","contentType":"application/json","bodyMap":{"text":"{{summary}}","title":"{{title}}","link":"{{link}}"}},"credential":{"slot":"target","inject":"url"}},
 "egress":{"hosts":[]},"configSchema":{"type":"object","properties":{"host":{"type":"string"}},"required":["host"]},
 "credentialSlots":[{"slot":"target","label":"Target URL","kind":"url"}],"format":"json","limits":{"maxBodyBytes":16384,"maxPerMinute":60,"timeoutMs":5000},"recipients":{"kind":"none"}}`

const goodMail = `{"id":"acme.notify.mail","title":"Email","engines":{"notify":"^1.0.0"},
 "adapter":{"kind":"declarative","protocol":"smtp","credential":{"slot":"login","inject":"smtp-auth"}},
 "egress":{"hosts":["smtp.example.com"]},"credentialSlots":[{"slot":"login","label":"SMTP login","kind":"basic"}],"format":"html-email","limits":{"maxBodyBytes":65536,"maxPerMinute":30,"timeoutMs":10000},"recipients":{"kind":"address"}}`

func mkNotify(ch string, perms ...string) []byte {
	p := ""
	if len(perms) > 0 {
		p = `"permissions":["` + strings.Join(perms, `","`) + `"],`
	}
	return []byte(`{"id":"acme.channels","version":"1.0.0","engines":{"nebula":"^0.1.0"},` + p + `"contributes":{"notifications":[` + ch + `]}}`)
}

func TestNotificationChannelContribution(t *testing.T) {
	for _, ch := range []string{goodChannel, goodMail, goodChannel + "," + goodMail} {
		m, err := Parse(mkNotify(ch, "notify:provide"))
		if err != nil {
			t.Fatalf("good channel refused: %v", err)
		}
		if len(m.Contributes.Notifications) == 0 || m.Contributes.Notifications[0].Adapter.Protocol == "" {
			t.Fatalf("not decoded: %+v", m.Contributes.Notifications)
		}
	}
	if m, _ := Parse(mkNotify(goodMail, "notify:provide")); m.Contributes.Notifications[0].Egress.Hosts[0] != "smtp.example.com" {
		t.Error("hosts not decoded")
	}
}

func TestNotificationChannelMustRequestProvide(t *testing.T) {
	if _, err := Parse(mkNotify(goodChannel)); err == nil || !strings.Contains(err.Error(), "notify:provide") {
		t.Fatalf("a channel without notify:provide was accepted: %v", err)
	}
}

func TestNotificationChannelRefusals(t *testing.T) {
	rep := func(old, new string) string { return strings.Replace(goodChannel, old, new, 1) }
	repMail := func(old, new string) string { return strings.Replace(goodMail, old, new, 1) }
	for name, ch := range map[string]string{
		"wasm adapter":             rep(`"kind":"declarative","protocol":"http-post"`, `"kind":"wasm","protocol":"http-post"`),
		"unknown protocol":         rep(`"protocol":"http-post"`, `"protocol":"ftp"`),
		"get method":               rep(`"method":"POST"`, `"method":"GET"`),
		"body variable unknown":    rep(`{{summary}}`, `{{secretToken}}`),
		"body logic":               rep(`{{summary}}`, `{{#if x}}y{{/if}}`),
		"body function":            rep(`{{summary}}`, `{{upper summary}}`),
		"body unclosed":            rep(`{{summary}}`, `{{summary`),
		"too many body fields":     rep(`"link":"{{link}}"`, manyFields()),
		"host wildcard":            rep(`"hosts":[]`, `"hosts":["*.example.com"]`),
		"host ip":                  rep(`"hosts":[]`, `"hosts":["169.254.169.254"]`),
		"host loopback":            rep(`"hosts":[]`, `"hosts":["localhost"]`),
		"host internal":            rep(`"hosts":[]`, `"hosts":["db.internal"]`),
		"host with port":           rep(`"hosts":[]`, `"hosts":["example.com:8080"]`),
		"too many hosts":           rep(`"hosts":[]`, `"hosts":["a.example.com","b.example.com","c.example.com","d.example.com","e.example.com","f.example.com","g.example.com","h.example.com","i.example.com"]`),
		"credential slot missing":  rep(`"slot":"target","inject"`, `"slot":"other","inject"`),
		"url inject on bearer":     rep(`"kind":"url"`, `"kind":"bearer"`),
		"slot name":                rep(`"slot":"target","label"`, `"slot":"Target URL","label"`),
		"unknown format":           rep(`"format":"json"`, `"format":"html"`),
		"html email over http":     rep(`"format":"json"`, `"format":"html-email"`),
		"body bytes huge":          rep(`"maxBodyBytes":16384`, `"maxBodyBytes":10000000`),
		"rate huge":                rep(`"maxPerMinute":60`, `"maxPerMinute":100000`),
		"timeout huge":             rep(`"timeoutMs":5000`, `"timeoutMs":600000`),
		"recipients unknown":       rep(`"kind":"none"`, `"kind":"everyone"`),
		"config schema not schema": rep(`"configSchema":{"type":"object"`, `"configSchema":{"type":"nonsense"`),
		"config schema huge":       rep(`"configSchema":{"type":"object"`, `"configSchema":{"description":"`+strings.Repeat("a", 17*1024)+`","type":"object"`),
		"unknown field":            rep(`"title":"Webhook"`, `"title":"Webhook","code":"x"`),
		"long title":               rep(`"title":"Webhook"`, `"title":"`+strings.Repeat("t", 81)+`"`),
		"bad id":                   rep(`acme.notify.webhook`, `Acme`),
		"bad engines":              rep(`"notify":"^1.0.0"`, `"notify":"^^"`),
		"duplicate id":             goodChannel + "," + goodChannel,
		"smtp with request":        repMail(`"credential":{"slot":"login"`, `"request":{"method":"POST","contentType":"text/plain","bodyMap":{}},"credential":{"slot":"login"`),
		"smtp not address":         repMail(`"kind":"address"`, `"kind":"none"`),
		"smtp json":                repMail(`"html-email"`, `"json"`),
	} {
		if _, err := Parse(mkNotify(ch, "notify:provide")); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

const goodDetector = `{"id":"acme.detect.mad","title":"Robust deviation","engines":{"detector":"^1.0.0"},"runtime":{"kind":"wasm","module":"server/detector.wasm"},
 "params":[{"key":"sensitivity","type":"enum","values":["low","medium","high"],"default":"medium"}],"minHistory":"14d","step":"1m..1h","limits":{"maxPoints":50000,"maxMillis":2000}}`

func mkDetect(d string) []byte {
	return []byte(`{"id":"acme.detectors","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"detectors":[` + d + `]}}`)
}

func TestDetectorContribution(t *testing.T) {
	m, err := Parse(mkDetect(goodDetector))
	if err != nil || len(m.Contributes.Detectors) != 1 || m.Contributes.Detectors[0].Runtime.Module != "server/detector.wasm" {
		t.Fatalf("%+v %v", m, err)
	}
	// a detector needs no permission: it is pure compute and gets numbers only
	builtin := `{"id":"nebula.anomaly.seasonal","title":"Seasonal baseline","engines":{"detector":"^1.0.0"},"runtime":{"kind":"builtin"},"minHistory":"14d"}`
	if _, err := Parse(mkDetect(builtin)); err != nil {
		t.Fatalf("builtin detector refused: %v", err)
	}
	rep := func(old, new string) string { return strings.Replace(goodDetector, old, new, 1) }
	for name, d := range map[string]string{
		"builtin from a third party": strings.Replace(builtin, "nebula.anomaly.seasonal", "acme.anomaly.x", 1),
		"wasm without module":        rep(`,"module":"server/detector.wasm"`, ``),
		"module dot dot":             rep(`server/detector.wasm`, `../detector.wasm`),
		"module absolute":            rep(`server/detector.wasm`, `/etc/x.wasm`),
		"module scheme":              rep(`server/detector.wasm`, `https://x/d.wasm`),
		"module not wasm":            rep(`server/detector.wasm`, `server/detector.js`),
		"unknown runtime":            rep(`"kind":"wasm"`, `"kind":"native"`),
		"too many params":            rep(`"params":[`, `"params":[`+strings.TrimSuffix(strings.Repeat(`{"key":"k","type":"integer"},`, 17), ",")+`,`),
		"param type":                 rep(`"type":"enum"`, `"type":"code"`),
		"min history":                rep(`"14d"`, `"two weeks"`),
		"points huge":                rep(`"maxPoints":50000`, `"maxPoints":50000000`),
		"millis huge":                rep(`"maxMillis":2000`, `"maxMillis":600000`),
		"unknown field":              rep(`"title":"Robust deviation"`, `"title":"Robust deviation","network":true`),
		"bad engines":                rep(`"detector":"^1.0.0"`, `"detector":"^^"`),
		"duplicate":                  goodDetector + "," + goodDetector,
		"bad id":                     rep(`acme.detect.mad`, `MAD`),
	} {
		if _, err := Parse(mkDetect(d)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// An extension that contributes a channel or a detector is not a visualization only pack: it never runs in the sandbox frame (R49-01).
func TestChannelAndDetectorExtensionsAreNotVizOnly(t *testing.T) {
	if VizOnlyJSON(mkNotify(goodChannel, "notify:provide")) || VizOnlyJSON(mkDetect(goodDetector)) {
		t.Fatal("a channel or detector extension counted as viz only")
	}
}

func TestPermissionsNotifyAreKnown(t *testing.T) {
	for _, p := range []string{"notify:provide", "notify:send"} {
		raw := `{"id":"acme.x","version":"1.0.0","engines":{"nebula":"^0.1.0"},"permissions":["` + p + `"]}`
		if _, err := Parse([]byte(raw)); err != nil {
			t.Errorf("%s refused: %v", p, err)
		}
	}
	if _, err := Parse([]byte(`{"id":"acme.x","version":"1.0.0","engines":{"nebula":"^0.1.0"},"permissions":["notify:admin"]}`)); err == nil {
		t.Error("an unknown notify permission was accepted")
	}
}

func manyFields() string {
	var f []string
	for i := 0; i < 17; i++ {
		f = append(f, `"k`+strconv.Itoa(i)+`":"{{link}}"`)
	}
	return strings.Join(f, ",")
}

// An smtp channel may leave the relay to the instance admin (egress.hosts empty); the core still applies the operator allowlist (X34.4b).
func TestSMTPRelayMayBeNamedByTheInstance(t *testing.T) {
	ch := strings.Replace(goodMail, `"hosts":["smtp.example.com"]`, `"hosts":[]`, 1)
	if _, err := Parse(mkNotify(ch, "notify:provide")); err != nil {
		t.Fatal(err)
	}
}
