package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestClientCredentialCanonicalHeader(t *testing.T) {
	h := make(http.Header)
	h.Set("Authorization", "Bearer from-auth")
	h.Set("X-Api-Key", "from-header")
	if got := clientCredential(h); got != "from-auth" {
		t.Fatalf("Authorization must win, got %q", got)
	}

	h = make(http.Header)
	h.Set("X-Api-Key", "from-header")
	if got := clientCredential(h); got != "from-header" {
		t.Fatalf("X-Api-Key alone must resolve, got %q", got)
	}

	h = make(http.Header)
	h.Set("Authorization", "raw-value")
	h.Set("x-api-key", "from-header")
	if got := clientCredential(h); got != "raw-value" {
		t.Fatalf("non-Bearer Authorization must still win, got %q", got)
	}
}

func TestRequireGenerationAuthDoesNotChangeModels(t *testing.T) {
	p := NewProxy("")
	p.SetAuthKeys([]string{"client-a"})

	models := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	models.Header.Set("Authorization", "Bearer client-a")
	mw := httptest.NewRecorder()
	p.HandleModels(mw, models)
	if mw.Code != http.StatusOK {
		t.Fatalf("models with empty upstream key: status %d body %s", mw.Code, mw.Body.String())
	}
	if !strings.Contains(mw.Body.String(), `"object":"list"`) {
		t.Fatalf("models body shape changed: %s", mw.Body.String())
	}

	// An empty server key with a client credential uses that credential upstream.
	// The empty-upstream 401 happens only when both are empty. Models still
	// accepts that request; generation does not, and must not call upstream.
	open := NewProxy("")
	open.BaseURL = "http://127.0.0.1:1"
	modelsOpen := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	mwOpen := httptest.NewRecorder()
	open.HandleModels(mwOpen, modelsOpen)
	if mwOpen.Code != http.StatusOK {
		t.Fatalf("open models: status %d", mwOpen.Code)
	}
	gen := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	gw := httptest.NewRecorder()
	open.HandleChatCompletions(gw, gen)
	if gw.Code != http.StatusUnauthorized {
		t.Fatalf("generation with empty upstream key: status %d body %s", gw.Code, gw.Body.String())
	}
	if !strings.Contains(gw.Body.String(), "API key required. Set Authorization header or x-api-key.") {
		t.Fatalf("upstream-key message changed: %s", gw.Body.String())
	}
}

func TestWriteUpstreamHTTPFailureMatrix(t *testing.T) {
	p := NewProxy("k")
	cases := []struct {
		name       string
		status     int
		body       string
		wantStatus int
		wantType   string
		wantRetry  string
	}{
		{"rate limit", http.StatusInternalServerError, "Rate limit exceeded. Retry after 12s.", http.StatusTooManyRequests, "rate_limit_error", "12"},
		{"quota", http.StatusBadGateway, "You have exceeded your current quota.", http.StatusTooManyRequests, "insufficient_quota", ""},
		{"403 passthrough", http.StatusForbidden, "forbidden by plan", http.StatusForbidden, "api_error", ""},
		{"500 generic", http.StatusInternalServerError, "boom", http.StatusBadGateway, "api_error", ""},
		{"empty body", http.StatusBadRequest, "", http.StatusBadRequest, "api_error", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			resp := &http.Response{
				StatusCode: tc.status,
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}
			p.writeUpstreamHTTPFailure(w, resp)
			if w.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d", w.Code, tc.wantStatus)
			}
			if got := w.Header().Get("Retry-After"); got != tc.wantRetry {
				t.Fatalf("Retry-After %q, want %q", got, tc.wantRetry)
			}
			var errResp api.OpenAIErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if errResp.Error.Type != tc.wantType {
				t.Fatalf("type %q, want %q", errResp.Error.Type, tc.wantType)
			}
			if strings.Contains(errResp.Error.Message, tc.body) && tc.body != "" {
				t.Fatalf("message reflected raw upstream body %q", errResp.Error.Message)
			}
			if errResp.Error.Message == "" {
				t.Fatal("client message must stay generic, not empty")
			}
		})
	}
}

func TestNextCCStreamEventSkipsAndStops(t *testing.T) {
	p := NewProxy("k")
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(old) })

	body := "\n   \nnot-json\n" + `{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":15,"outputTokens":5}}` + "\n"
	reader := bufio.NewReader(strings.NewReader(body))
	event, err := p.nextCCStreamEvent(context.Background(), reader)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if event.Type != "finish" {
		t.Fatalf("type %q", event.Type)
	}
	if _, err := p.nextCCStreamEvent(context.Background(), reader); !errors.Is(err, io.EOF) {
		t.Fatalf("after event: %v", err)
	}

	partial := bufio.NewReader(strings.NewReader(`{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":15,"outputTokens":5}}`))
	event, err = p.nextCCStreamEvent(context.Background(), partial)
	if err != nil {
		t.Fatalf("partial last line: %v", err)
	}
	if event.Type != "finish" {
		t.Fatalf("partial type %q", event.Type)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	_, err = p.nextCCStreamEvent(ctx, bufio.NewReader(pr))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}

	idleReader := bufio.NewReader(errReader{errReadIdle})
	_, err = p.nextCCStreamEvent(context.Background(), idleReader)
	if !errors.Is(err, errReadIdle) {
		t.Fatalf("idle: %v", err)
	}
	if logs.Len() != 0 {
		t.Fatalf("stream decode logged transport or body text: %s", logs.String())
	}
}

type errReader struct{ err error }

func (e errReader) Read(p []byte) (int, error) { return 0, e.err }

func TestWriteNonStreamFailureMatrix(t *testing.T) {
	p := NewProxy("k")

	t.Run("cancel", func(t *testing.T) {
		w := httptest.NewRecorder()
		st := &streamState{canceled: true}
		if !p.writeNonStreamFailure(w, st, "") {
			t.Fatal("cancel must be handled")
		}
		if w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" {
			t.Fatalf("cancel wrote body %q type %q", w.Body.String(), w.Header().Get("Content-Type"))
		}
	})

	t.Run("rate limit", func(t *testing.T) {
		w := httptest.NewRecorder()
		st := &streamState{sawError: true, errMsg: "ignored"}
		if !p.writeNonStreamFailure(w, st, "Rate limit exceeded. Retry after 45s.") {
			t.Fatal("expected handled")
		}
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("status %d", w.Code)
		}
		if w.Header().Get("Retry-After") != "45" {
			t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
		}
	})

	t.Run("quota", func(t *testing.T) {
		w := httptest.NewRecorder()
		st := &streamState{sawError: true}
		if !p.writeNonStreamFailure(w, st, "exceeded your current quota") {
			t.Fatal("expected handled")
		}
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("status %d", w.Code)
		}
		if w.Header().Get("Retry-After") != "" {
			t.Fatalf("quota set Retry-After %q", w.Header().Get("Retry-After"))
		}
	})

	t.Run("empty", func(t *testing.T) {
		w := httptest.NewRecorder()
		st := &streamState{}
		if !p.writeNonStreamFailure(w, st, "") {
			t.Fatal("expected handled")
		}
		if w.Code != http.StatusBadGateway {
			t.Fatalf("status %d", w.Code)
		}
		if !strings.Contains(w.Body.String(), "Upstream returned no usable output") {
			t.Fatalf("body %s", w.Body.String())
		}
	})

	t.Run("idle", func(t *testing.T) {
		w := httptest.NewRecorder()
		st := &streamState{sawText: true, readErr: errReadIdle}
		if !p.writeNonStreamFailure(w, st, "") {
			t.Fatal("expected handled")
		}
		if w.Code != http.StatusGatewayTimeout {
			t.Fatalf("status %d", w.Code)
		}
	})

	t.Run("metadata only", func(t *testing.T) {
		w := httptest.NewRecorder()
		st := &streamState{sawFinish: true, finishReason: "stop"}
		if p.writeNonStreamFailure(w, st, "") {
			t.Fatal("metadata-only must not be handled as failure")
		}
		if w.Body.Len() != 0 {
			t.Fatalf("wrote %s", w.Body.String())
		}
	})
}

func TestUsageFromEvent(t *testing.T) {
	if u, ok := usageFromEvent(api.CCStreamEvent{}); ok || u.Present {
		t.Fatalf("nil usage present: %+v %v", u, ok)
	}

	zero := mustEvent(t, `{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":0,"outputTokens":0}}`)
	u, ok := usageFromEvent(zero)
	if !ok || !u.Present || u.InputTokens != 0 || u.OutputTokens != 0 {
		t.Fatalf("explicit zero: %+v %v", u, ok)
	}
	chat := openAIUsageFrom(u)
	if chat.TotalTokens != 0 || chat.PromptTokens != 0 || chat.CompletionTokens != 0 {
		t.Fatalf("explicit zero chat: %+v", chat)
	}
	if chat.PromptTokensDetails != nil {
		t.Fatal("nil cache details must stay omitted")
	}
	resp := responsesUsageFrom(u)
	if resp.TotalTokens != 0 || resp.InputTokens != 0 || resp.OutputTokens != 0 {
		t.Fatalf("explicit zero responses: %+v", resp)
	}

	withCache := mustEvent(t, `{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":15,"outputTokens":5,"inputTokenDetails":{"cacheReadTokens":3,"cacheWriteTokens":1,"noCacheTokens":11}}}`)
	u, ok = usageFromEvent(withCache)
	if !ok || !u.CacheKnown || u.CachedTokens != 3 || u.CacheWriteTokens != 1 || u.InputTokens == 0 || u.OutputTokens == 0 {
		t.Fatalf("cache: %+v", u)
	}
	chat = openAIUsageFrom(u)
	if chat.PromptTokensDetails == nil || chat.PromptTokensDetails.CachedTokens != 3 || chat.PromptTokensDetails.CacheWriteTokens != 1 {
		t.Fatalf("chat details %+v", chat.PromptTokensDetails)
	}
	if chat.PromptTokens != u.InputTokens || chat.CompletionTokens != u.OutputTokens || chat.TotalTokens != u.InputTokens+u.OutputTokens {
		t.Fatalf("chat sum mismatch: %+v usage %+v", chat, u)
	}
	resp = responsesUsageFrom(u)
	if resp.InputTokens != u.InputTokens || resp.OutputTokens != u.OutputTokens || resp.TotalTokens != u.InputTokens+u.OutputTokens {
		t.Fatalf("responses adapter mismatch: %+v vs %+v", resp, u)
	}
}

func mustEvent(t *testing.T, line string) api.CCStreamEvent {
	t.Helper()
	var event api.CCStreamEvent
	if err := json.Unmarshal([]byte(line), &event); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return event
}

func TestResponsesHTTPRateLimitAndQuota(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantRetry string
		wantType  string
	}{
		{"rate limit", "Rate limit exceeded. Retry after 9s.", "9", "rate_limit_error"},
		{"quota", "exceeded your current quota", "", "insufficient_quota"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			p := NewProxy("test-key")
			p.BaseURL = upstream.URL
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"hi"}`))
			req.Header.Set("Authorization", "Bearer test-key")
			w := httptest.NewRecorder()
			p.HandleResponses(w, req)
			if w.Code != http.StatusTooManyRequests {
				t.Fatalf("status %d body %s", w.Code, w.Body.String())
			}
			if w.Header().Get("Retry-After") != tc.wantRetry {
				t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
			}
			var errResp api.OpenAIErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if errResp.Error.Type != tc.wantType {
				t.Fatalf("type %q", errResp.Error.Type)
			}
		})
	}
}

func TestResponsesNonStreamErrorEvent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"type":"error","error":{"message":"Rate limit exceeded. Retry after 7s."}}` + "\n"))
	}))
	defer upstream.Close()
	p := NewProxy("test-key")
	p.BaseURL = upstream.URL
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"hi"}`))
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()
	p.HandleResponses(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Retry-After") != "7" {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if strings.Contains(w.Body.String(), "response.completed") {
		t.Fatalf("error became a completed response: %s", w.Body.String())
	}
}

func TestResponsesNonStreamIdleTimeout(t *testing.T) {
	p := NewProxy("k")
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	resp := &http.Response{Body: io.NopCloser(errReader{errReadIdle})}
	p.NonStreamResponsesResponse(w, req, resp, "resp-test", "m", 1)
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
}
