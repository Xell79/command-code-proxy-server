package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestWriteUpstreamHTTPFailureDoesNotReflectBody(t *testing.T) {
	p := NewProxy("k")
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(old) })

	secret := "sk-live-do-not-reflect"
	w := httptest.NewRecorder()
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader("plan denied: " + secret)),
	}
	p.writeUpstreamHTTPFailure(w, resp)

	if strings.Contains(w.Body.String(), secret) || strings.Contains(logs.String(), secret) {
		t.Fatalf("raw upstream body leaked to client or log: body=%s log=%s", w.Body.String(), logs.String())
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d", w.Code)
	}
	var errResp api.OpenAIErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp.Error.Message != publicUpstreamMessage(http.StatusBadRequest) {
		t.Fatalf("message %q", errResp.Error.Message)
	}
}

func TestWriteUpstreamHTTPFailureBoundsBody(t *testing.T) {
	p := NewProxy("k")
	body := "Rate limit exceeded. Retry after 3s." + strings.Repeat("x", upstreamErrorBodyLimit*2)
	w := httptest.NewRecorder()
	resp := &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(body))}
	p.writeUpstreamHTTPFailure(w, resp)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "3" {
		t.Fatalf("status %d retry %q", w.Code, w.Header().Get("Retry-After"))
	}
	if strings.Contains(w.Body.String(), "xxxx") {
		t.Fatalf("bounded body was reflected: %s", w.Body.String())
	}
}

func TestCallerIDIsNotReversible(t *testing.T) {
	raw := "client-secret-key"
	id := callerID(raw)
	if id == raw || strings.Contains(id, raw) || len(id) != 64 {
		t.Fatalf("identifier %q", id)
	}
	if callerID(raw) != id {
		t.Fatal("identifier must be stable for the same credential")
	}
	if callerID(raw+" ") == id {
		t.Fatal("different credentials must not collide")
	}
}

func TestLoopbackHost(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1", "::1", "localhost"} {
		if !LoopbackHost(host) {
			t.Fatalf("%q should be loopback", host)
		}
	}
	for _, host := range []string{"0.0.0.0", "::", "192.0.2.10", "not-a-host"} {
		if LoopbackHost(host) {
			t.Fatalf("%q must not be treated as loopback", host)
		}
	}
}

func TestWhitelistWithoutServerKeyDoesNotCallUpstream(t *testing.T) {
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if h := r.Header.Get("Authorization"); strings.Contains(h, "client-a") {
			t.Errorf("forwarded whitelist credential: %s", h)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	p := NewProxy("")
	p.BaseURL = upstream.URL
	p.SetAuthKeys([]string{"client-a"})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer client-a")
	w := httptest.NewRecorder()
	p.HandleChatCompletions(w, req)
	if called {
		t.Fatal("whitelist credential was used as an upstream key")
	}
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
}

func TestOpenProxyStillForwardsClientKey(t *testing.T) {
	var got string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"type":"text-delta","text":"ok"}` + "\n" + `{"type":"finish","finishReason":"stop"}` + "\n"))
	}))
	defer upstream.Close()

	p := NewProxy("")
	p.BaseURL = upstream.URL
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer client-key")
	w := httptest.NewRecorder()
	p.HandleChatCompletions(w, req)
	if got != "Bearer client-key" {
		t.Fatalf("open proxy authorization %q", got)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
}

func TestResponsesHistoryIsCallerScoped(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"type":"text-delta","text":"ok"}` + "\n" + `{"type":"finish","finishReason":"stop"}` + "\n"))
	}))
	defer upstream.Close()

	p := NewProxy("server-key")
	p.BaseURL = upstream.URL
	p.SetAuthKeys([]string{"client-a", "client-b"})

	first := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"turn 1"}`))
	first.Header.Set("Authorization", "Bearer client-a")
	w1 := httptest.NewRecorder()
	p.HandleResponses(w1, first)
	var resp api.ResponsesBody
	if err := json.Unmarshal(w1.Body.Bytes(), &resp); err != nil || resp.ID == "" {
		t.Fatalf("turn 1: %v body %s", err, w1.Body.String())
	}

	other := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"turn 2","previous_response_id":"`+resp.ID+`"}`))
	other.Header.Set("Authorization", "Bearer client-b")
	wOther := httptest.NewRecorder()
	p.HandleResponses(wOther, other)
	if wOther.Code != http.StatusBadRequest {
		t.Fatalf("cross-caller status %d body %s", wOther.Code, wOther.Body.String())
	}
	if strings.Contains(wOther.Body.String(), "client-a") || strings.Contains(strings.ToLower(wOther.Body.String()), "owner") {
		t.Fatalf("cross-caller response disclosed ownership: %s", wOther.Body.String())
	}
	missing := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"turn 2","previous_response_id":"resp-missing"}`))
	missing.Header.Set("Authorization", "Bearer client-b")
	wMissing := httptest.NewRecorder()
	p.HandleResponses(wMissing, missing)
	if wOther.Body.String() != wMissing.Body.String() {
		t.Fatalf("cross-caller %s differs from missing %s", wOther.Body.String(), wMissing.Body.String())
	}

	same := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"turn 2","previous_response_id":"`+resp.ID+`"}`))
	same.Header.Set("Authorization", "Bearer client-a")
	wSame := httptest.NewRecorder()
	p.HandleResponses(wSame, same)
	if wSame.Code != http.StatusOK {
		t.Fatalf("same caller status %d body %s", wSame.Code, wSame.Body.String())
	}
	if calls != 2 {
		t.Fatalf("upstream calls %d, want 2", calls)
	}
}

func TestTransportErrorIsNotReflected(t *testing.T) {
	p := NewProxy("server-key")
	p.BaseURL = "http://127.0.0.1:1"
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer client")
	w := httptest.NewRecorder()
	p.HandleChatCompletions(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "127.0.0.1") || strings.Contains(w.Body.String(), "dial") {
		t.Fatalf("transport error reflected: %s", w.Body.String())
	}
}
