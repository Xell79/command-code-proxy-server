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

func TestHandleChatCompletionsRateLimitError(t *testing.T) {
	// Upstream responds with a rate-limit error body (often with a 500/502/429 status)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`Rate limit exceeded for model deepseek-v4-flash. Retry after 12s.`))
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleChatCompletions(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status 429, got %d", w.Code)
	}
	if retryAfter := w.Header().Get("Retry-After"); retryAfter != "12" {
		t.Fatalf("expected Retry-After: 12, got %q", retryAfter)
	}
	var errResp api.OpenAIErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}
	if errResp.Error.Type != "rate_limit_error" {
		t.Fatalf("expected error.type = rate_limit_error, got %q", errResp.Error.Type)
	}
}

func TestHandleChatCompletionsInsufficientQuota(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`You have exceeded your current quota. Please check your plan and billing details.`))
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleChatCompletions(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status 429, got %d", w.Code)
	}
	if retryAfter := w.Header().Get("Retry-After"); retryAfter != "" {
		t.Fatalf("quota errors should not set Retry-After, got %q", retryAfter)
	}
	var errResp api.OpenAIErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}
	if errResp.Error.Type != "insufficient_quota" {
		t.Fatalf("expected error.type = insufficient_quota, got %q", errResp.Error.Type)
	}
}

func TestStreamResponseRateLimitErrorEvent(t *testing.T) {
	body := `{"type":"error","error":{"message":"Rate limit exceeded. Retry after 30s."}}` + "\n"
	p := NewProxy("k")
	p.readIdle = -1
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	p.StreamResponse(w, req, resp, "chatcmpl-test", "m", 1)

	out := w.Body.String()
	if !strings.Contains(out, `"type":"rate_limit_error"`) {
		t.Fatalf("expected stream error frame to carry rate_limit_error: %s", out)
	}
	if !strings.Contains(out, "data: [DONE]") {
		t.Fatalf("expected [DONE] even after stream error: %s", out)
	}
	if strings.Contains(out, `"finish_reason":"stop"`) {
		t.Fatalf("stream error must not be followed by a successful stop: %s", out)
	}
}

func TestNonStreamResponseRateLimitErrorEvent(t *testing.T) {
	body := `{"type":"error","error":{"message":"Rate limit exceeded. Retry after 45s."}}` + "\n"
	p := NewProxy("k")
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	p.NonStreamResponse(w, req, resp, "chatcmpl-test", "m", 1)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status 429, got %d", w.Code)
	}
	if retryAfter := w.Header().Get("Retry-After"); retryAfter != "45" {
		t.Fatalf("expected Retry-After: 45, got %q", retryAfter)
	}
	var errResp api.OpenAIErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if errResp.Error.Type != "rate_limit_error" {
		t.Fatalf("expected rate_limit_error, got %q", errResp.Error.Type)
	}
}

func TestNonStreamResponseUnrelatedErrorKeeps502(t *testing.T) {
	body := `{"type":"error","error":{"message":"internal gateway crash"}}` + "\n"
	p := NewProxy("k")
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	p.NonStreamResponse(w, req, resp, "chatcmpl-test", "m", 1)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected status 502, got %d", w.Code)
	}
	var errResp api.OpenAIErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if errResp.Error.Type != "api_error" {
		t.Fatalf("expected api_error, got %q", errResp.Error.Type)
	}
}
