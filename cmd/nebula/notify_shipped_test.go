package main

import (
	"context"
	"encoding/json"
	"nebula.dev/nebula/core/server/center"
	"os"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/manifest"
)

// X34.4a: the webhook channel extension that ships in extensions/notify-webhook passes the manifest rules of the core and becomes the same
// channel type that core/server/notify/shipped_test.go runs its security tests against (testdata/webhook-type.json is the shared golden).
func TestShippedWebhookManifestBecomesTheTestedChannelType(t *testing.T) {
	b, err := os.ReadFile("../../extensions/notify-webhook/nebula.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		t.Fatalf("the shipped manifest is refused by the core: %v", err)
	}
	if len(m.Contributes.Notifications) != 1 {
		t.Fatal("one channel type")
	}
	got, _ := json.MarshalIndent(toChannelType(m.ID, m.Contributes.Notifications[0]), "", "  ")
	want, err := os.ReadFile("../../core/server/notify/testdata/webhook-type.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != strings.TrimSpace(string(want)) {
		t.Fatalf("toChannelType no longer produces the type the notify security tests run against:\n%s", got)
	}
}

// X34.4b: the same for the email channel extension (golden core/server/notify/testdata/email-type.json).
func TestShippedEmailManifestBecomesTheTestedChannelType(t *testing.T) {
	b, err := os.ReadFile("../../extensions/notify-email/nebula.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		t.Fatalf("the shipped manifest is refused by the core: %v", err)
	}
	if len(m.Contributes.Notifications) != 1 {
		t.Fatal("one channel type")
	}
	got, _ := json.MarshalIndent(toChannelType(m.ID, m.Contributes.Notifications[0]), "", "  ")
	want, err := os.ReadFile("../../core/server/notify/testdata/email-type.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != strings.TrimSpace(string(want)) {
		t.Fatalf("toChannelType no longer produces the type the notify security tests run against:\n%s", got)
	}
}

// X34.4c: the same for the Slack channel extension (golden core/server/notify/testdata/slack-type.json).
func TestShippedSlackManifestBecomesTheTestedChannelType(t *testing.T) {
	b, err := os.ReadFile("../../extensions/notify-slack/nebula.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		t.Fatalf("the shipped manifest is refused by the core: %v", err)
	}
	if len(m.Contributes.Notifications) != 1 {
		t.Fatal("one channel type")
	}
	got, _ := json.MarshalIndent(toChannelType(m.ID, m.Contributes.Notifications[0]), "", "  ")
	want, err := os.ReadFile("../../core/server/notify/testdata/slack-type.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != strings.TrimSpace(string(want)) {
		t.Fatalf("toChannelType no longer produces the type the notify security tests run against:\n%s", got)
	}
}

// X34.4d: a server without the notify module (the center profile) drops center notices without a panic.
func TestCenterNoticesAreDroppedWithoutTheNotifyModule(t *testing.T) {
	saved := currentNotify
	currentNotify = nil
	defer func() { currentNotify = saved }()
	lateCenterNotifier{}.Notice(context.Background(), "T", center.Notice{Key: "k", Template: "center.key_revoked", Vars: map[string]any{"link": "/center"}})
}
