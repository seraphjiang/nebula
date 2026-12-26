package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const anthropicTextAndTool = `event: message_start
data: {"type":"message_start","message":{"id":"msg_01","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":25,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: ping
data: {"type":"ping"}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me "}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"check."}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_01A","name":"listExtensions","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"limit\": 5,"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":" \"cursor\":\"x\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":42}}

event: message_stop
data: {"type":"message_stop"}

`

func TestAnthropicStreamingAndRequestShape(t *testing.T) {
	const key = "sk-ant-test-0123456789"
	var gotBody map[string]any
	var gotHdr http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHdr = r.Header.Clone()
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, anthropicTextAndTool)
	}))
	defer srv.Close()
	a := NewAnthropic(srv.URL, "claude-test", key)
	var deltas []string
	req := ChatRequest{System: "sys", MaxTokens: 77,
		Tools: []ToolDef{{Name: "listExtensions", Description: "d", InputSchema: map[string]any{"type": "object"}}},
		Messages: []Msg{
			{Role: RoleUser, Text: "hello"},
			{Role: RoleAssistant, Text: "calling", ToolCalls: []ToolCall{{ID: "t1", Name: "a", Input: json.RawMessage(`{"x":1}`)}, {ID: "t2", Name: "b", Input: json.RawMessage(`{}`)}}},
			{Role: RoleTool, ToolCallID: "t1", Text: "r1"},
			{Role: RoleTool, ToolCallID: "t2", Text: "r2", IsError: true},
			{Role: RoleUser, Text: "next"},
		}}
	turn, err := a.Chat(context.Background(), req, func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(deltas, []string{"Let me ", "check."}) || turn.Text != "Let me check." {
		t.Errorf("deltas %v text %q", deltas, turn.Text)
	}
	if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].ID != "toolu_01A" || string(turn.ToolCalls[0].Input) != `{"limit": 5, "cursor":"x"}` {
		t.Errorf("tool calls %+v", turn.ToolCalls)
	}
	if turn.Usage != (Usage{25, 42}) || turn.StopReason != "tool_use" {
		t.Errorf("usage %+v stop %s", turn.Usage, turn.StopReason)
	}
	if gotHdr.Get("x-api-key") != key || gotHdr.Get("anthropic-version") != "2023-06-01" || gotHdr.Get("Authorization") != "" {
		t.Errorf("headers %v", gotHdr)
	}
	if gotBody["stream"] != true || gotBody["system"] != "sys" || gotBody["max_tokens"].(float64) != 77 || gotBody["model"] != "claude-test" {
		t.Errorf("body %v", gotBody)
	}
	msgs := gotBody["messages"].([]any)
	if len(msgs) != 4 { // user, assistant(tool_use x2), user(tool_result x2 grouped), user
		t.Fatalf("messages not grouped as the API requires: %d %v", len(msgs), msgs)
	}
	results := msgs[2].(map[string]any)["content"].([]any)
	if len(results) != 2 || results[0].(map[string]any)["type"] != "tool_result" || results[1].(map[string]any)["is_error"] != true {
		t.Errorf("tool results %v", results)
	}
	if tl := gotBody["tools"].([]any)[0].(map[string]any); tl["input_schema"] == nil || tl["name"] != "listExtensions" {
		t.Errorf("tools %v", tl)
	}
}

func TestAnthropicErrorsNeverLeakTheKey(t *testing.T) {
	const key = "sk-ant-test-0123456789"
	cases := []struct {
		name   string
		handle func(w http.ResponseWriter)
		status int
		retry  bool
	}{
		{"http error echoing key", func(w http.ResponseWriter) {
			w.WriteHeader(401)
			fmt.Fprintf(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key %s"}}`, key)
		}, 401, false},
		{"rate limit", func(w http.ResponseWriter) {
			w.WriteHeader(429)
			io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
		}, 429, true},
		{"mid-stream error", func(w http.ResponseWriter) {
			io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded "+key+"\"}}\n\n")
		}, 0, true},
		{"truncated stream", func(w http.ResponseWriter) {
			io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\n")
		}, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { c.handle(w) }))
			defer srv.Close()
			_, err := NewAnthropic(srv.URL, "m", key).Chat(context.Background(), ChatRequest{Messages: []Msg{{Role: RoleUser, Text: "x"}}, MaxTokens: 1}, func(string) {})
			pe, ok := err.(*ProviderError)
			if !ok {
				t.Fatalf("want ProviderError, got %v", err)
			}
			if strings.Contains(pe.Error(), key) {
				t.Errorf("key leaked: %s", pe)
			}
			if pe.Status != c.status || pe.Retryable != c.retry {
				t.Errorf("%+v", pe)
			}
		})
	}
}

func TestAnthropicNoKeyAndCancel(t *testing.T) {
	if _, err := NewAnthropic("http://127.0.0.1:1", "m", "").Chat(context.Background(), ChatRequest{}, nil); err == nil {
		t.Error("missing key accepted")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{}}}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := NewAnthropic(srv.URL, "m", "k-0123456789").Chat(ctx, ChatRequest{MaxTokens: 1}, func(string) {})
	if err != context.DeadlineExceeded || time.Since(start) > 2*time.Second {
		t.Errorf("cancel not honoured: %v after %v", err, time.Since(start))
	}
}

const openaiTextAndTools = `data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"content":"Checking "},"finish_reason":null}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"content":"now."},"finish_reason":null}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_abc","type":"function","function":{"name":"listExtensions","arguments":""}}]},"finish_reason":null}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"lim"}}]},"finish_reason":null}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"it\":3}"}},{"index":1,"id":"call_def","type":"function","function":{"name":"getBoot","arguments":"{}"}}]},"finish_reason":null}]}

data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: {"id":"c1","choices":[],"usage":{"prompt_tokens":31,"completion_tokens":17,"total_tokens":48}}

data: [DONE]

`

func TestOpenAICompatStreamingAndRequestShape(t *testing.T) {
	const key = "sk-oai-test-0123456789"
	var gotBody map[string]any
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, openaiTextAndTools)
	}))
	defer srv.Close()
	o := NewOpenAICompat(srv.URL+"/v1", "gpt-test", key)
	var text string
	turn, err := o.Chat(context.Background(), ChatRequest{System: "sys", MaxTokens: 9,
		Tools: []ToolDef{{Name: "listExtensions", InputSchema: map[string]any{"type": "object"}}},
		Messages: []Msg{{Role: RoleUser, Text: "hi"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c0", Name: "x", Input: json.RawMessage(`{"a":1}`)}}},
			{Role: RoleTool, ToolCallID: "c0", Text: "res"}}}, func(s string) { text += s })
	if err != nil {
		t.Fatal(err)
	}
	if text != "Checking now." || turn.Text != text {
		t.Errorf("text %q", text)
	}
	if len(turn.ToolCalls) != 2 || turn.ToolCalls[0].ID != "call_abc" || string(turn.ToolCalls[0].Input) != `{"limit":3}` || turn.ToolCalls[1].Name != "getBoot" {
		t.Errorf("calls %+v", turn.ToolCalls)
	}
	if turn.Usage != (Usage{31, 17}) || turn.StopReason != "tool_calls" {
		t.Errorf("usage %+v %s", turn.Usage, turn.StopReason)
	}
	if gotAuth != "Bearer "+key || gotBody["stream"] != true || gotBody["model"] != "gpt-test" {
		t.Errorf("auth %q body %v", gotAuth, gotBody)
	}
	msgs := gotBody["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" || msgs[2].(map[string]any)["tool_calls"] == nil || msgs[3].(map[string]any)["tool_call_id"] != "c0" {
		t.Errorf("messages %v", msgs)
	}
	fn := msgs[2].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
	if fn["arguments"] != `{"a":1}` {
		t.Errorf("arguments must be a JSON string: %v", fn)
	}
	if gotBody["tools"].([]any)[0].(map[string]any)["type"] != "function" {
		t.Errorf("tools %v", gotBody["tools"])
	}
}

func TestOpenAICompatErrorsAndLocalServerWithoutKey(t *testing.T) {
	const key = "sk-oai-test-0123456789"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprintf(w, `{"error":{"message":"Incorrect API key provided: %s","type":"invalid_request_error"}}`, key)
	}))
	defer srv.Close()
	_, err := NewOpenAICompat(srv.URL, "m", key).Chat(context.Background(), ChatRequest{MaxTokens: 1}, func(string) {})
	pe, ok := err.(*ProviderError)
	if !ok || pe.Status != 401 || strings.Contains(pe.Error(), key) || pe.Retryable {
		t.Fatalf("%v", err)
	}
	var auth string
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer local.Close()
	turn, err := NewOpenAICompat(local.URL, "m", "").Chat(context.Background(), ChatRequest{MaxTokens: 1}, func(string) {})
	if err != nil || turn.Text != "ok" || auth != "" {
		t.Errorf("%v %+v auth=%q", err, turn, auth)
	}
	trunc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"par\"}}]}\n\n")
	}))
	defer trunc.Close()
	if _, err := NewOpenAICompat(trunc.URL, "m", "").Chat(context.Background(), ChatRequest{}, func(string) {}); err == nil {
		t.Error("truncated stream accepted")
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"a\",\"function\":{\"name\":\"x\",\"arguments\":\"{oops\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer bad.Close()
	if _, err := NewOpenAICompat(bad.URL, "m", "").Chat(context.Background(), ChatRequest{}, func(string) {}); err == nil {
		t.Error("invalid tool arguments accepted")
	}
}

// The adapters plug into the gateway end to end: Anthropic fixture -> tool call -> tool result -> final answer.
func TestGatewayWithAnthropicAdapter(t *testing.T) {
	calls := 0
	var second map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		if calls == 1 {
			io.WriteString(w, anthropicTextAndTool)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&second)
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3}}}\n\n"+
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"All good.\"}}\n\n"+
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"+
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()
	e := newEnv(t, nil)
	e.svc.SetProvider(NewAnthropic(srv.URL, "m", "sk-ant-test-0123456789"))
	sid := e.newSession("user-a")
	evs := e.send("user-a", sid, "list").all()
	if len(find(evs, "tool_result")) != 1 || find(evs, "done")[0]["stopReason"] != "end_turn" {
		t.Fatalf("%v", evs)
	}
	msgs := second["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)["content"].([]any)[0].(map[string]any)
	if last["type"] != "tool_result" || last["tool_use_id"] != "toolu_01A" || !strings.Contains(last["content"].(string), "untrusted-data") {
		t.Errorf("tool result sent to the model: %v", last)
	}
}
