package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Live provider smoke tests. They run only when the matching environment variables are set and are never required:
//
//	NEBULA_LIVE_ANTHROPIC_KEY, NEBULA_LIVE_ANTHROPIC_MODEL
//	NEBULA_LIVE_OPENAI_BASE_URL (e.g. http://127.0.0.1:11434/v1), NEBULA_LIVE_OPENAI_MODEL, optional NEBULA_LIVE_OPENAI_KEY
//
// The key is read from the environment inside the test and never printed.
func liveChat(t *testing.T, p Provider) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var got strings.Builder
	turn, err := p.Chat(ctx, ChatRequest{System: "Answer in one short sentence.", MaxTokens: 64,
		Messages: []Msg{{Role: RoleUser, Text: "Say hello."}}}, func(s string) { got.WriteString(s) })
	if err != nil {
		t.Fatalf("live call failed: %v", err)
	}
	if strings.TrimSpace(turn.Text) == "" || got.String() != turn.Text {
		t.Errorf("streamed %q, turn %q", got.String(), turn.Text)
	}
	if turn.Usage.Total() == 0 {
		t.Error("no usage reported")
	}
}

func TestLiveAnthropic(t *testing.T) {
	key, model := os.Getenv("NEBULA_LIVE_ANTHROPIC_KEY"), os.Getenv("NEBULA_LIVE_ANTHROPIC_MODEL")
	if key == "" || model == "" {
		t.Skip("NEBULA_LIVE_ANTHROPIC_KEY and NEBULA_LIVE_ANTHROPIC_MODEL not set")
	}
	liveChat(t, NewAnthropic("", model, key))
}

func TestLiveOpenAICompatible(t *testing.T) {
	base, model := os.Getenv("NEBULA_LIVE_OPENAI_BASE_URL"), os.Getenv("NEBULA_LIVE_OPENAI_MODEL")
	if model == "" {
		t.Skip("NEBULA_LIVE_OPENAI_MODEL not set")
	}
	liveChat(t, NewOpenAICompat(base, model, os.Getenv("NEBULA_LIVE_OPENAI_KEY")))
}
