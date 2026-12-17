package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandleChatCompletionsRetries5xxThenSucceeds(t *testing.T) {
	var attempts int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&attempts, 1)
		if n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"temporary backend glitch"}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"type":"text-delta","text":"hello"}` + "\n" + `{"type":"finish","finishReason":"stop"}` + "\n"))
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}],"stream":false}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200 after retry, got %d (body: %s)", w.Code, w.Body.String())
	}
	if got := atomic.LoadInt32(&attempts); got != 3 {
		t.Fatalf("expected exactly 3 upstream attempts, got %d", got)
	}
}

func TestHandleChatCompletionsGivesUpAfterMax5xxRetries(t *testing.T) {
	var attempts int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"permanent 502"}`))
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleChatCompletions(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected status 502, got %d", w.Code)
	}
	if got := atomic.LoadInt32(&attempts); got != 3 {
		t.Fatalf("expected exactly 3 upstream attempts before giving up, got %d", got)
	}
}

func TestHandleChatCompletionsDoesNotRetry4xx(t *testing.T) {
	var attempts int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad request"}`))
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	reqBody := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", w.Code)
	}
	if got := atomic.LoadInt32(&attempts); got != 1 {
		t.Fatalf("4xx must not be retried; got %d attempts, want 1", got)
	}
}

func TestHandleChatCompletionsCancelsRetryOnClientContextDone(t *testing.T) {
	var attempts int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`server error`))
	}))
	defer upstream.Close()

	p := NewProxy("test-key")
	p.BaseURL = upstream.URL

	ctx, cancel := context.WithCancel(context.Background())
	// Cancel after the first attempt triggers backoff
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()

	reqBody := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()

	p.HandleChatCompletions(w, req)

	// Since context cancelled during 1st retry sleep (linear 1s), attempts should be 1
	if got := atomic.LoadInt32(&attempts); got != 1 {
		t.Fatalf("expected context cancellation to abort retry loop, got %d attempts", got)
	}
}
