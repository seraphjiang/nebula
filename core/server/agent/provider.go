// Package agent is the Nebula agent gateway: sessions, message history, SSE event streaming, a model Provider
// interface with Anthropic and OpenAI-compatible adapters, tool use over Nebula's own MCP tools (and admin-allowlisted
// external MCP servers) with a human approval flow, and guardrails (steps, tokens, budget, cancellation).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Role of a chat message.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// ToolCall is a model request to run a tool.
type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// Msg is one provider-neutral chat message. Tool results are Role tool with ToolCallID set.
type Msg struct {
	Role       string     `json:"role"`
	Text       string     `json:"text,omitempty"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
	ToolName   string     `json:"toolName,omitempty"`
	IsError    bool       `json:"isError,omitempty"`
}

// ToolDef is a tool offered to the model.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ChatRequest is what a Provider receives for one model call.
type ChatRequest struct {
	System    string
	Messages  []Msg
	Tools     []ToolDef
	MaxTokens int
}

// Usage counts tokens of one model call.
type Usage struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
}

func (u Usage) Total() int { return u.InputTokens + u.OutputTokens }

// Turn is the assembled result of one streamed model call.
type Turn struct {
	Text       string
	ToolCalls  []ToolCall
	Usage      Usage
	StopReason string
}

// Provider is a streaming chat model with tool calls. Chat calls onDelta for every text chunk as it arrives and
// returns the complete turn. It must stop promptly when ctx is cancelled. Implementations must never log or return
// credentials in errors.
type Provider interface {
	Name() string
	Chat(ctx context.Context, req ChatRequest, onDelta func(text string)) (*Turn, error)
}

// ProviderError is a sanitized upstream failure.
type ProviderError struct {
	Provider   string
	Status     int // HTTP status, 0 for transport errors
	Message    string
	Retryable  bool
	RetryAfter time.Duration // server hint (Retry-After), 0 when absent
}

func (e *ProviderError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s: HTTP %d: %s", e.Provider, e.Status, e.Message)
	}
	return e.Provider + ": " + e.Message
}

// redact removes secrets from text before it is put in an error.
func redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if len(sec) >= 8 {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// ---- scripted fake provider (tests and dev) ----

// Step is one scripted model turn.
type Step struct {
	Text  string
	Calls []ToolCall
	Usage Usage
	Err   error
	// Wait, when set, is called before the turn streams; tests use it to block until cancelled.
	Wait func(ctx context.Context) error
}

// Scripted is a deterministic Provider: it replays Steps in order and records every request it saw.
// After the script is exhausted it answers "(script finished)".
type Scripted struct {
	Steps []Step

	mu       sync.Mutex
	requests []ChatRequest
	n        int
}

// Seen returns the requests the provider received so far.
func (s *Scripted) Seen() []ChatRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ChatRequest(nil), s.requests...)
}

func (s *Scripted) Name() string { return "scripted" }

func (s *Scripted) Chat(ctx context.Context, req ChatRequest, onDelta func(string)) (*Turn, error) {
	cp := req
	cp.Messages = append([]Msg(nil), req.Messages...)
	s.mu.Lock()
	s.requests = append(s.requests, cp)
	var st Step
	if s.n < len(s.Steps) {
		st = s.Steps[s.n]
	} else {
		st = Step{Text: "(script finished)", Usage: Usage{InputTokens: 1, OutputTokens: 1}}
	}
	s.n++
	s.mu.Unlock()
	if st.Wait != nil {
		if err := st.Wait(ctx); err != nil {
			return nil, err
		}
	}
	if st.Err != nil {
		return nil, st.Err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, w := range strings.SplitAfter(st.Text, " ") {
		if w != "" {
			onDelta(w)
		}
	}
	stop := "end_turn"
	if len(st.Calls) > 0 {
		stop = "tool_use"
	}
	return &Turn{Text: st.Text, ToolCalls: st.Calls, Usage: st.Usage, StopReason: stop}, nil
}

// DevProvider is a tiny deterministic provider for local development and frontend work, selected with
// --agent-provider fake. "/tool <name> <json>" makes it call that tool; anything else is echoed.
type DevProvider struct{}

func (DevProvider) Name() string { return "dev-echo" }

func (DevProvider) Chat(ctx context.Context, req ChatRequest, onDelta func(string)) (*Turn, error) {
	last := req.Messages[len(req.Messages)-1]
	var t Turn
	switch {
	case last.Role == RoleTool:
		t.Text = "Tool " + last.ToolName + " finished."
	case strings.HasPrefix(last.Text, "/tool "):
		f := strings.SplitN(strings.TrimPrefix(last.Text, "/tool "), " ", 2)
		in := json.RawMessage("{}")
		if len(f) == 2 && json.Valid([]byte(f[1])) {
			in = json.RawMessage(f[1])
		}
		t.ToolCalls = []ToolCall{{ID: "dev_" + fmt.Sprint(len(req.Messages)), Name: f[0], Input: in}}
		t.Text = "Calling " + f[0] + ". "
		t.StopReason = "tool_use"
	default:
		t.Text = "You said: " + last.Text
	}
	onDelta(t.Text)
	t.Usage = Usage{InputTokens: len(last.Text)/4 + 1, OutputTokens: len(t.Text)/4 + 1}
	return &t, nil
}
