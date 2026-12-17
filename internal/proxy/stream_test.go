package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestNonStreamUpstreamErrorReturns502(t *testing.T) {
	body := `{"type":"error","error":{"message":"boom"}}` + "\n"
	p := NewProxy("k")
	rr := httptest.NewRecorder()
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.NonStreamResponse(rr, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), resp, "chatcmpl-test", "m", 1)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestStreamAppendsDoneWhenUpstreamDrops(t *testing.T) {
	body := `{"type":"text-delta","text":"hi"}` + "\n"
	p := NewProxy("k")
	p.readIdle = -1
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.StreamResponse(rr, req, resp, "chatcmpl-test", "m", 1)
	out := rr.Body.String()
	if !strings.Contains(out, "data: [DONE]") {
		t.Fatalf("missing [DONE]: %s", out)
	}
	if strings.Contains(out, `"finish_reason":"stop"`) {
		t.Fatalf("truncated stream must not claim stop: %s", out)
	}
	if !strings.Contains(out, `"type":"server_error"`) {
		t.Fatalf("missing explicit error frame: %s", out)
	}
}

func TestBuildRequestOmitsTemperatureUnlessSet(t *testing.T) {
	p := NewProxy("k")
	body, err := p.BuildRequest(api.OpenAIChatRequest{
		Model:    "deepseek-v4-flash",
		Messages: []api.OpenAIMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(body.Params)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"temperature"`) {
		t.Fatalf("temperature should be omitted: %s", raw)
	}
	temp := 0.2
	body2, err := p.BuildRequest(api.OpenAIChatRequest{
		Model:       "deepseek-v4-flash",
		Messages:    []api.OpenAIMessage{{Role: "user", Content: "hi"}},
		Temperature: &temp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if body2.Params.Temperature == nil || *body2.Params.Temperature != 0.2 {
		t.Fatalf("expected temperature 0.2, got %#v", body2.Params.Temperature)
	}
}

func TestBuildRequestForwardsThinking(t *testing.T) {
	p := NewProxy("k")
	effort := "high"
	thinking := map[string]any{"type": "enabled"}
	body, err := p.BuildRequest(api.OpenAIChatRequest{
		Model:           "deepseek-v4-flash",
		Messages:        []api.OpenAIMessage{{Role: "user", Content: "hi"}},
		ReasoningEffort: &effort,
		Thinking:        &thinking,
	})
	if err != nil {
		t.Fatal(err)
	}
	if body.Params.ReasoningEffort == nil || *body.Params.ReasoningEffort != "high" {
		t.Fatalf("thinking effort: %#v", body.Params.ReasoningEffort)
	}
	if body.Params.EnableThinking == nil || !*body.Params.EnableThinking {
		t.Fatal("expected enable_thinking")
	}
}

func TestBuildRequestDisablesThinking(t *testing.T) {
	p := NewProxy("k")
	thinking := map[string]any{"type": "disabled"}
	body, err := p.BuildRequest(api.OpenAIChatRequest{
		Model:    "xiaomi/mimo-v2.5",
		Messages: []api.OpenAIMessage{{Role: "user", Content: "hi"}},
		Thinking: &thinking,
	})
	if err != nil {
		t.Fatal(err)
	}
	if body.Params.EnableThinking == nil || *body.Params.EnableThinking {
		t.Fatalf("expected enable_thinking=false, got %#v", body.Params.EnableThinking)
	}
	if body.Params.ReasoningEffort != nil {
		t.Fatalf("reasoning_effort should be omitted when disabled, got %#v", body.Params.ReasoningEffort)
	}
}

func TestBuildRequestReasoningEffortNone(t *testing.T) {
	p := NewProxy("k")
	effort := "none"
	body, err := p.BuildRequest(api.OpenAIChatRequest{
		Model:           "xiaomi/mimo-v2.5",
		Messages:        []api.OpenAIMessage{{Role: "user", Content: "hi"}},
		ReasoningEffort: &effort,
	})
	if err != nil {
		t.Fatal(err)
	}
	if body.Params.EnableThinking == nil || *body.Params.EnableThinking {
		t.Fatalf("expected enable_thinking=false, got %#v", body.Params.EnableThinking)
	}
	if body.Params.ReasoningEffort != nil {
		t.Fatalf("reasoning_effort should be nil for none, got %#v", body.Params.ReasoningEffort)
	}
}

func TestNonStreamUsageWithPromptTokensDetails(t *testing.T) {
	body := `{"type":"text-delta","text":"hello"}` + "\n" +
		`{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":120,"outputTokens":30,"inputTokenDetails":{"cacheReadTokens":90,"cacheWriteTokens":10,"noCacheTokens":20}}}` + "\n"
	p := NewProxy("k")
	rr := httptest.NewRecorder()
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.NonStreamResponse(rr, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), resp, "chatcmpl-test", "m", 1)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var chatResp api.OpenAIChatResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &chatResp); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if chatResp.Usage == nil {
		t.Fatal("usage should not be nil")
	}
	if chatResp.Usage.PromptTokens != 120 || chatResp.Usage.CompletionTokens != 30 {
		t.Fatalf("unexpected tokens: %#v", chatResp.Usage)
	}
	if chatResp.Usage.PromptTokensDetails == nil || chatResp.Usage.PromptTokensDetails.CachedTokens != 90 {
		t.Fatalf("expected cached_tokens 90, got %#v", chatResp.Usage.PromptTokensDetails)
	}
}

func TestStreamUsageWithPromptTokensDetails(t *testing.T) {
	body := `{"type":"text-delta","text":"hello"}` + "\n" +
		`{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":120,"outputTokens":30,"inputTokenDetails":{"cacheReadTokens":90,"cacheWriteTokens":10,"noCacheTokens":20}}}` + "\n"
	p := NewProxy("k")
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.StreamResponse(rr, req, resp, "chatcmpl-test", "m", 1)

	out := rr.Body.String()
	if !strings.Contains(out, `"prompt_tokens_details"`) {
		t.Fatalf("missing prompt_tokens_details in stream output: %s", out)
	}
	if !strings.Contains(out, `"cached_tokens":90`) {
		t.Fatalf("missing cached_tokens:90 in stream output: %s", out)
	}
	if !strings.Contains(out, "data: [DONE]") {
		t.Fatalf("missing [DONE] in stream output: %s", out)
	}
}

func TestStreamHandlesLargeNDJSONLine(t *testing.T) {
	// A ~2MB single NDJSON event line (e.g. tool-call with large file payload).
	// Under the old bufio.Scanner (max token 1MB), this aborted with ErrTooLong.
	largeText := strings.Repeat("A", 2*1024*1024)
	eventJSON, err := json.Marshal(api.CCStreamEvent{
		Type: "text-delta",
		Text: largeText,
	})
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	body := string(eventJSON) + "\n" + `{"type":"finish","finishReason":"stop"}` + "\n"

	// 1. Streaming mode
	p := NewProxy("k")
	rrStream := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	respStream := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.StreamResponse(rrStream, req, respStream, "chatcmpl-large", "m", 1)

	streamOut := rrStream.Body.String()
	if !strings.Contains(streamOut, "data: [DONE]") {
		t.Fatalf("stream missing [DONE] on 2MB line: output length %d", len(streamOut))
	}
	if len(streamOut) < 2*1024*1024 {
		t.Fatalf("stream output too short: expected >2MB, got %d", len(streamOut))
	}

	// 2. Non-streaming mode
	rrNonStream := httptest.NewRecorder()
	respNonStream := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.NonStreamResponse(rrNonStream, req, respNonStream, "chatcmpl-large", "m", 1)

	if rrNonStream.Code != http.StatusOK {
		t.Fatalf("non-stream status = %d, want 200", rrNonStream.Code)
	}
	var chatResp api.OpenAIChatResponse
	if err := json.Unmarshal(rrNonStream.Body.Bytes(), &chatResp); err != nil {
		t.Fatalf("failed to unmarshal non-stream response: %v", err)
	}
	if len(chatResp.Choices) == 0 || chatResp.Choices[0].Message == nil {
		t.Fatalf("missing choice/message in non-stream response")
	}
	contentStr, ok := chatResp.Choices[0].Message.Content.(string)
	if !ok || len(contentStr) != 2*1024*1024 {
		t.Fatalf("expected 2MB content string, got len %d (ok=%v)", len(contentStr), ok)
	}
}

func TestStreamFinalChunkWithoutNewline(t *testing.T) {
	// Upstream connection terminated without a trailing newline on the final line
	body := `{"type":"text-delta","text":"final chunk without newline"}`
	p := NewProxy("k")
	p.readIdle = -1
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.StreamResponse(rr, req, resp, "chatcmpl-trailing", "m", 1)

	out := rr.Body.String()
	if !strings.Contains(out, "final chunk without newline") {
		t.Fatalf("expected chunk content delivered even without newline: %s", out)
	}
	if !strings.Contains(out, "data: [DONE]") {
		t.Fatalf("missing [DONE] sentinel: %s", out)
	}
	if strings.Contains(out, `"finish_reason":"stop"`) {
		t.Fatalf("unterminated final chunk must not claim stop: %s", out)
	}
}
