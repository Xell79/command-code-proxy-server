package proxy

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestResponsesStreamingEventOrder(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"type":"text-delta","text":"Hello"}`+"\n"+
			`{"type":"text-delta","text":" world"}`+"\n"+
			`{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":15,"outputTokens":5}}`+"\n")
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","input":"hi","stream":true}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleResponses(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d (body: %s)", w.Code, w.Body.String())
	}

	body := w.Body.String()
	lines := strings.Split(body, "\n")
	var eventTypes []string
	for _, line := range lines {
		if strings.HasPrefix(line, "event: ") {
			eventTypes = append(eventTypes, strings.TrimPrefix(line, "event: "))
		}
	}

	expectedPrefix := []string{
		"response.created",
		"response.in_progress",
		"response.output_item.added",
		"response.content_part.added",
		"response.output_text.delta",
		"response.output_text.delta",
		"response.output_text.done",
		"response.content_part.done",
		"response.output_item.done",
		"response.completed",
	}

	if len(eventTypes) != len(expectedPrefix) {
		t.Fatalf("expected %d events %v, got %d %v", len(expectedPrefix), expectedPrefix, len(eventTypes), eventTypes)
	}

	for i, expected := range expectedPrefix {
		if eventTypes[i] != expected {
			t.Errorf("event[%d] = %q, want %q", i, eventTypes[i], expected)
		}
	}
}

func TestResponsesStreamingFunctionCall(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"type":"tool-use","toolCallId":"call_123","toolName":"get_weather"}`+"\n"+
			`{"type":"tool-delta","text":"{\"location\":\"Paris\"}"}`+"\n"+
			`{"type":"finish","finishReason":"tool_calls","totalUsage":{"inputTokens":20,"outputTokens":10}}`+"\n")
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","input":"weather in paris","stream":true}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleResponses(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	body := w.Body.String()
	if !strings.Contains(body, "response.output_item.added") {
		t.Fatal("missing response.output_item.added")
	}
	if !strings.Contains(body, "response.function_call_arguments.delta") {
		t.Fatal("missing response.function_call_arguments.delta")
	}
	if !strings.Contains(body, "response.function_call_arguments.done") {
		t.Fatal("missing response.function_call_arguments.done")
	}
	if !strings.Contains(body, "response.completed") {
		t.Fatal("missing response.completed")
	}
	if !strings.Contains(body, "get_weather") {
		t.Fatal("missing function name get_weather")
	}
}

func TestResponsesNonStreamingResponseShape(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"type":"text-delta","text":"Non-streamed answer"}`+"\n"+
			`{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":12,"outputTokens":4}}`+"\n")
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","input":"question","stream":false}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleResponses(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var resp api.ResponsesBody
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	if resp.Object != "response" {
		t.Errorf("object = %q, want response", resp.Object)
	}
	if resp.Status != "completed" {
		t.Errorf("status = %q, want completed", resp.Status)
	}
	if len(resp.Output) != 1 {
		t.Fatalf("expected 1 output item, got %d", len(resp.Output))
	}
	if resp.Usage == nil || resp.Usage.InputTokens != 12 || resp.Usage.OutputTokens != 4 || resp.Usage.TotalTokens != 16 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
}

func TestResponsesSessionContinuity(t *testing.T) {
	var capturedMessages [][]api.CCMessage

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.CCRequestBody
		_ = json.NewDecoder(r.Body).Decode(&req)
		capturedMessages = append(capturedMessages, req.Params.Messages)

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"type":"text-delta","text":"Response turn"}`+"\n"+
			`{"type":"finish","finishReason":"stop"}`+"\n")
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	// First request
	req1 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"deepseek-v4-flash","input":"turn 1"}`))
	req1.Header.Set("Authorization", "Bearer test-key")
	w1 := httptest.NewRecorder()
	p.HandleResponses(w1, req1)

	var resp1 api.ResponsesBody
	_ = json.Unmarshal(w1.Body.Bytes(), &resp1)
	if resp1.ID == "" {
		t.Fatal("empty response ID on turn 1")
	}

	// Second request referencing previous_response_id
	req2Body := fmt.Sprintf(`{"model":"deepseek-v4-flash","input":"turn 2","previous_response_id":%q}`, resp1.ID)
	req2 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(req2Body))
	req2.Header.Set("Authorization", "Bearer test-key")
	w2 := httptest.NewRecorder()
	p.HandleResponses(w2, req2)

	if len(capturedMessages) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(capturedMessages))
	}
	// Call 1 has 1 message (user turn 1)
	if len(capturedMessages[0]) != 1 {
		t.Errorf("call 1 message count = %d, want 1", len(capturedMessages[0]))
	}
	// Call 2 has turn 1 user + turn 1 assistant + turn 2 user = 3 messages
	if len(capturedMessages[1]) != 3 {
		t.Errorf("call 2 message count = %d, want 3 (history prepended)", len(capturedMessages[1]))
	}
}

func TestResponsesInputItemsParsing(t *testing.T) {
	rawItems := []any{
		map[string]any{
			"type":      "function_call",
			"call_id":   "call_abc",
			"name":      "search",
			"arguments": `{"q":"golang"}`,
		},
		map[string]any{
			"type":    "function_call_output",
			"call_id": "call_abc",
			"output":  "search results for golang",
		},
		map[string]any{
			"type":    "message",
			"role":    "user",
			"content": "thanks!",
		},
	}

	msgs := responseItemsToMessages(rawItems)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 converted messages, got %d", len(msgs))
	}

	// 1. function_call -> assistant message with tool calls
	if msgs[0].Role != "assistant" || len(msgs[0].ToolCalls) != 1 {
		t.Errorf("expected assistant message with tool call, got %+v", msgs[0])
	}
	if msgs[0].ToolCalls[0].ID != "call_abc" || msgs[0].ToolCalls[0].Function.Name != "search" {
		t.Errorf("unexpected tool call contents: %+v", msgs[0].ToolCalls[0])
	}

	// 2. function_call_output -> tool role message
	if msgs[1].Role != "tool" || msgs[1].ToolCallID != "call_abc" {
		t.Errorf("expected tool message with tool_call_id, got %+v", msgs[1])
	}
	if msgs[1].Content != "search results for golang" {
		t.Errorf("tool content = %v, want 'search results for golang'", msgs[1].Content)
	}

	// 3. message -> user message
	if msgs[2].Role != "user" || msgs[2].Content != "thanks!" {
		t.Errorf("user message = %+v", msgs[2])
	}
}

func TestResponsesStreamUpstreamErrorClassification(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"type":"error","error":{"message":"Rate limit exceeded for model. Retry after 25s."}}`+"\n")
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"deepseek-v4-flash","input":"hi","stream":true}`))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleResponses(w, req)

	body := w.Body.String()
	if !strings.Contains(body, "rate_limit_error") {
		t.Fatalf("expected error frame to contain rate_limit_error: %s", body)
	}
	if !strings.Contains(body, "event: response.incomplete") {
		t.Fatalf("expected response.incomplete terminal, got: %s", body)
	}
	if strings.Contains(body, "event: response.completed") {
		t.Fatalf("upstream error must not emit response.completed: %s", body)
	}
}
