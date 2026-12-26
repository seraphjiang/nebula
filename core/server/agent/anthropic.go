package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// Anthropic talks to the Messages API (streaming) over net/http. The key is held privately and never logged.
type Anthropic struct {
	BaseURL string // default https://api.anthropic.com
	Model   string
	apiKey  string
	HTTP    *http.Client
}

func NewAnthropic(baseURL, model, apiKey string) *Anthropic {
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	return &Anthropic{BaseURL: strings.TrimRight(baseURL, "/"), Model: model, apiKey: apiKey, HTTP: &http.Client{Timeout: 5 * time.Minute}}
}

func (a *Anthropic) Name() string { return "anthropic" }

func (a *Anthropic) body(req ChatRequest) ([]byte, error) {
	var msgs []map[string]any
	var pendingResults []any
	flush := func() {
		if len(pendingResults) > 0 {
			msgs = append(msgs, map[string]any{"role": "user", "content": pendingResults})
			pendingResults = nil
		}
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleTool:
			pendingResults = append(pendingResults, map[string]any{"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Text, "is_error": m.IsError})
			continue
		case RoleUser:
			flush()
			msgs = append(msgs, map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": m.Text}}})
		case RoleAssistant:
			flush()
			var blocks []any
			if m.Text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Text})
			}
			for _, c := range m.ToolCalls {
				in := c.Input
				if len(in) == 0 {
					in = json.RawMessage("{}")
				}
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": c.ID, "name": c.Name, "input": in})
			}
			if len(blocks) == 0 {
				continue
			}
			msgs = append(msgs, map[string]any{"role": "assistant", "content": blocks})
		}
	}
	flush()
	body := map[string]any{"model": a.Model, "max_tokens": req.MaxTokens, "stream": true, "messages": msgs}
	if req.System != "" {
		body["system"] = req.System
	}
	if len(req.Tools) > 0 {
		var ts []any
		for _, t := range req.Tools {
			ts = append(ts, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.InputSchema})
		}
		body["tools"] = ts
	}
	return json.Marshal(body)
}

func (a *Anthropic) Chat(ctx context.Context, req ChatRequest, onDelta func(string)) (*Turn, error) {
	if a.apiKey == "" {
		return nil, &ProviderError{Provider: "anthropic", Message: "no API key configured"}
	}
	b, err := a.body(req)
	if err != nil {
		return nil, err
	}
	hr, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.BaseURL+"/v1/messages", bytes.NewReader(b))
	hr.Header.Set("content-type", "application/json")
	hr.Header.Set("accept", "text/event-stream")
	hr.Header.Set("x-api-key", a.apiKey)
	hr.Header.Set("anthropic-version", "2023-06-01")
	resp, err := a.HTTP.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ProviderError{Provider: "anthropic", Message: redact(err.Error(), a.apiKey), Retryable: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &ProviderError{Provider: "anthropic", Status: resp.StatusCode, Message: redact(errText(raw), a.apiKey), Retryable: resp.StatusCode == 429 || resp.StatusCode >= 500, RetryAfter: retryAfter(resp.Header)}
	}

	type block struct {
		kind, id, name string
		text, args     strings.Builder
	}
	var blocks = map[int]*block{}
	var order []int
	turn := &Turn{}
	sr := newSSEReader(resp.Body)
	done := false
	for {
		ev, data, ok := sr.next()
		if !ok {
			break
		}
		switch ev {
		case "message_start":
			var m struct {
				Message struct {
					Usage struct {
						In int `json:"input_tokens"`
						Cr int `json:"cache_read_input_tokens"`
						Cc int `json:"cache_creation_input_tokens"`
					} `json:"usage"`
				} `json:"message"`
			}
			_ = json.Unmarshal([]byte(data), &m)
			turn.Usage.InputTokens = m.Message.Usage.In + m.Message.Usage.Cr + m.Message.Usage.Cc
		case "content_block_start":
			var m struct {
				Index int `json:"index"`
				CB    struct {
					Type string `json:"type"`
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"content_block"`
			}
			_ = json.Unmarshal([]byte(data), &m)
			blocks[m.Index] = &block{kind: m.CB.Type, id: m.CB.ID, name: m.CB.Name}
			order = append(order, m.Index)
		case "content_block_delta":
			var m struct {
				Index int `json:"index"`
				Delta struct {
					Type string `json:"type"`
					Text string `json:"text"`
					JSON string `json:"partial_json"`
				} `json:"delta"`
			}
			_ = json.Unmarshal([]byte(data), &m)
			bl := blocks[m.Index]
			if bl == nil {
				continue
			}
			switch m.Delta.Type {
			case "text_delta":
				bl.text.WriteString(m.Delta.Text)
				if m.Delta.Text != "" {
					onDelta(m.Delta.Text)
				}
			case "input_json_delta":
				bl.args.WriteString(m.Delta.JSON)
			}
		case "message_delta":
			var m struct {
				Delta struct {
					Stop string `json:"stop_reason"`
				} `json:"delta"`
				Usage struct {
					Out int `json:"output_tokens"`
				} `json:"usage"`
			}
			_ = json.Unmarshal([]byte(data), &m)
			if m.Delta.Stop != "" {
				turn.StopReason = m.Delta.Stop
			}
			turn.Usage.OutputTokens = m.Usage.Out
		case "message_stop":
			done = true
		case "error":
			var m struct {
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			_ = json.Unmarshal([]byte(data), &m)
			return nil, &ProviderError{Provider: "anthropic", Message: redact(m.Error.Type+": "+m.Error.Message, a.apiKey), Retryable: m.Error.Type == "overloaded_error"}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := sr.err(); err != nil {
		return nil, &ProviderError{Provider: "anthropic", Message: "stream read failed: " + redact(err.Error(), a.apiKey), Retryable: true}
	}
	if !done {
		return nil, &ProviderError{Provider: "anthropic", Message: "stream ended before message_stop", Retryable: true}
	}
	for _, i := range order {
		bl := blocks[i]
		switch bl.kind {
		case "text":
			turn.Text += bl.text.String()
		case "tool_use":
			in := strings.TrimSpace(bl.args.String())
			if in == "" {
				in = "{}"
			}
			if !json.Valid([]byte(in)) {
				return nil, &ProviderError{Provider: "anthropic", Message: "model produced invalid tool input JSON"}
			}
			turn.ToolCalls = append(turn.ToolCalls, ToolCall{ID: bl.id, Name: bl.name, Input: json.RawMessage(in)})
		}
	}
	return turn, nil
}

// errText extracts a human message from a provider JSON error body, falling back to the raw text.
func errText(raw []byte) string {
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && len(e.Error) > 0 {
		var o struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &o) == nil && o.Message != "" {
			return strings.TrimSpace(o.Type + " " + o.Message)
		}
		var s string
		if json.Unmarshal(e.Error, &s) == nil {
			return s
		}
	}
	return strings.TrimSpace(string(raw))
}
