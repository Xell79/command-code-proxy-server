package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRejectUnsupportedChatParams(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("upstream was called for an unsupported parameter")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	cases := []struct {
		name  string
		body  string
		param string
	}{
		{"named tool choice", `{"model":"m","messages":[{"role":"user","content":"hi"}],"tool_choice":{"type":"function","function":{"name":"read"}}}`, "tool_choice"},
		{"json format", `{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object"}}`, "response_format"},
		{"stop", `{"model":"m","messages":[{"role":"user","content":"hi"}],"stop":["END"]}`, "stop"},
		{"n", `{"model":"m","messages":[{"role":"user","content":"hi"}],"n":2}`, "n"},
		{"top_p", `{"model":"m","messages":[{"role":"user","content":"hi"}],"top_p":0.2}`, "top_p"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProxy("k")
			p.BaseURL = upstream.URL
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer k")
			rr := httptest.NewRecorder()
			p.HandleChatCompletions(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
			}
			if !strings.Contains(rr.Body.String(), tc.param) {
				t.Fatalf("param %s missing from %s", tc.param, rr.Body.String())
			}
		})
	}
}

func TestAcceptSDKDefaultsAndMetadata(t *testing.T) {
	var sawUpstream bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawUpstream = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"type\":\"finish\",\"finishReason\":\"stop\"}\n"))
	}))
	defer upstream.Close()

	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"tool_choice":"auto","top_p":1,"stop":[],"n":1,"user":"client-1","stream_options":{"include_usage":true},"response_format":{"type":"text"}}`
	p := NewProxy("k")
	p.BaseURL = upstream.URL
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer k")
	rr := httptest.NewRecorder()
	p.HandleChatCompletions(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !sawUpstream {
		t.Fatal("defaults should still reach upstream")
	}
}

func TestIncludeUsageFalseOmitsUsage(t *testing.T) {
	body := `{"type":"text-delta","text":"hi"}` + "\n" +
		`{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":4,"outputTokens":1}}` + "\n"
	p := NewProxy("k")
	p.readIdle = -1
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.streamResponse(rr, req, resp, "chatcmpl-usage", "m", 1, map[string]any{"include_usage": false})
	out := rr.Body.String()
	if strings.Contains(out, `"prompt_tokens"`) {
		t.Fatalf("include_usage=false still emitted usage: %s", out)
	}
	if !strings.Contains(out, `"finish_reason":"stop"`) {
		t.Fatalf("missing stop: %s", out)
	}
}
