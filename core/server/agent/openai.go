package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// OpenAICompat talks to any OpenAI-compatible /chat/completions endpoint (streaming, tool calls).
type OpenAICompat struct {
	BaseURL string // e.g. https://api.openai.com/v1 or http://127.0.0.1:8000/v1
	Model   string
	apiKey  string
	HTTP    *http.Client
}

func NewOpenAICompat(baseURL, model, apiKey string) *OpenAICompat {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return &OpenAICompat{BaseURL: strings.TrimRight(baseURL, "/"), Model: model, apiKey: apiKey, HTTP: &http.Client{Timeout: 5 * time.Minute}}
}

func (o *OpenAICompat) Name() string { return "openai-compatible" }

func (o *OpenAICompat) body(req ChatRequest) ([]byte, error) {
	var msgs []map[string]any
	if req.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": req.System})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleUser:
			msgs = append(msgs, map[string]any{"role": "user", "content": m.Text})
		case RoleTool:
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": m.ToolCallID, "content": m.Text})
		case RoleAssistant:
			am := map[string]any{"role": "assistant"}
			if m.Text != "" {
				am["content"] = m.Text
			} else {
				am["content"] = nil
			}
			if len(m.ToolCalls) > 0 {
				var tcs []any
				for _, c := range m.ToolCalls {
					args := string(c.Input)
					if args == "" {
						args = "{}"
					}
					tcs = append(tcs, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": args}})
				}
				am["tool_calls"] = tcs
			}
			msgs = append(msgs, am)
		}
	}
	body := map[string]any{"model": o.Model, "messages": msgs, "stream": true, "max_tokens": req.MaxTokens,
		"stream_options": map[string]any{"include_usage": true}}
	if len(req.Tools) > 0 {
		var ts []any
		for _, t := range req.Tools {
			ts = append(ts, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.InputSchema}})
		}
		body["tools"] = ts
	}
	return json.Marshal(body)
}

func (o *OpenAICompat) Chat(ctx context.Context, req ChatRequest, onDelta func(string)) (*Turn, error) {
	b, err := o.body(req)
	if err != nil {
		return nil, err
	}
	hr, _ := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/chat/completions", bytes.NewReader(b))
	hr.Header.Set("content-type", "application/json")
	hr.Header.Set("accept", "text/event-stream")
	if o.apiKey != "" { // local servers often need no key
		hr.Header.Set("authorization", "Bearer "+o.apiKey)
	}
	resp, err := o.HTTP.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ProviderError{Provider: "openai-compatible", Message: redact(err.Error(), o.apiKey), Retryable: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &ProviderError{Provider: "openai-compatible", Status: resp.StatusCode, Message: redact(errText(raw), o.apiKey), Retryable: resp.StatusCode == 429 || resp.StatusCode >= 500, RetryAfter: retryAfter(resp.Header)}
	}
	type acc struct {
		id, name string
		args     strings.Builder
	}
	calls := map[int]*acc{}
	turn := &Turn{}
	var text strings.Builder
	sr := newSSEReader(resp.Body)
	done := false
	for {
		_, data, ok := sr.next()
		if !ok {
			break
		}
		if strings.TrimSpace(data) == "[DONE]" {
			done = true
			break
		}
		var ch struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name string `json:"name"`
							Args string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				Finish string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				P int `json:"prompt_tokens"`
				C int `json:"completion_tokens"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return nil, &ProviderError{Provider: "openai-compatible", Message: "malformed stream chunk"}
		}
		if ch.Error != nil {
			return nil, &ProviderError{Provider: "openai-compatible", Message: redact(ch.Error.Message, o.apiKey)}
		}
		if ch.Usage != nil {
			turn.Usage = Usage{InputTokens: ch.Usage.P, OutputTokens: ch.Usage.C}
		}
		for _, c := range ch.Choices {
			if c.Delta.Content != "" {
				text.WriteString(c.Delta.Content)
				onDelta(c.Delta.Content)
			}
			for _, tc := range c.Delta.ToolCalls {
				a := calls[tc.Index]
				if a == nil {
					a = &acc{}
					calls[tc.Index] = a
				}
				if tc.ID != "" {
					a.id = tc.ID
				}
				if tc.Function.Name != "" {
					a.name = tc.Function.Name
				}
				a.args.WriteString(tc.Function.Args)
			}
			if c.Finish != "" {
				turn.StopReason = c.Finish
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := sr.err(); err != nil {
		return nil, &ProviderError{Provider: "openai-compatible", Message: "stream read failed: " + redact(err.Error(), o.apiKey), Retryable: true}
	}
	if !done && turn.StopReason == "" {
		return nil, &ProviderError{Provider: "openai-compatible", Message: "stream ended before [DONE]", Retryable: true}
	}
	turn.Text = text.String()
	var idx []int
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		a := calls[i]
		args := strings.TrimSpace(a.args.String())
		if args == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			return nil, &ProviderError{Provider: "openai-compatible", Message: "model produced invalid tool arguments JSON"}
		}
		id := a.id
		if id == "" {
			id = "call_" + string(rune('a'+i))
		}
		turn.ToolCalls = append(turn.ToolCalls, ToolCall{ID: id, Name: a.name, Input: json.RawMessage(args)})
	}
	return turn, nil
}
