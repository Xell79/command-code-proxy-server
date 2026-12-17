package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestClassifyMetadataOnlyRequiresNormalFinish(t *testing.T) {
	var st streamState
	st.noteFinish(api.CCStreamEvent{Type: "finish", FinishReason: "stop"})
	if got := st.classify(); got != kindMetadataOnly {
		t.Fatalf("explicit stop with no output = %v, want metadata-only", got)
	}

	var unknown streamState
	unknown.noteFinish(api.CCStreamEvent{Type: "finish", FinishReason: "pause_turn"})
	if got := unknown.classify(); got != kindTruncated {
		t.Fatalf("unrecognized finish = %v, want truncated", got)
	}

	var missing streamState
	if got := missing.classify(); got != kindEmpty {
		t.Fatalf("no events = %v, want empty", got)
	}
}

func TestClassifyRefusalAndLength(t *testing.T) {
	var refusal streamState
	refusal.noteText("no")
	refusal.noteFinish(api.CCStreamEvent{Type: "finish", FinishReason: "content_filter"})
	if got := refusal.classify(); got != kindRefusal {
		t.Fatalf("content_filter = %v, want refusal", got)
	}

	var length streamState
	length.noteText("partial")
	length.noteFinish(api.CCStreamEvent{Type: "finish", RawFinishReason: "max_tokens"})
	if got := length.classify(); got != kindLength {
		t.Fatalf("max_tokens = %v, want length", got)
	}
}

func TestNonStreamMetadataOnlyKeepsUsage(t *testing.T) {
	body := `{"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":9,"outputTokens":0}}` + "\n"
	p := NewProxy("k")
	p.readIdle = -1
	rr := httptest.NewRecorder()
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.NonStreamResponse(rr, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), resp, "chatcmpl-empty", "m", 1)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	out := rr.Body.String()
	if !strings.Contains(out, `"finish_reason":"stop"`) {
		t.Fatalf("missing stop: %s", out)
	}
	if !strings.Contains(out, `"prompt_tokens":9`) {
		t.Fatalf("usage not preserved: %s", out)
	}
}

func TestNonStreamTruncationIs502WithoutUsage(t *testing.T) {
	body := `{"type":"text-delta","text":"partial"}` + "\n"
	p := NewProxy("k")
	p.readIdle = -1
	rr := httptest.NewRecorder()
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.NonStreamResponse(rr, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), resp, "chatcmpl-cut", "m", 1)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), `"prompt_tokens"`) {
		t.Fatalf("truncated response invented usage: %s", rr.Body.String())
	}
}

func TestStreamToolDropDoesNotClaimToolCalls(t *testing.T) {
	body := `{"type":"tool-input-start","id":"call_1","toolName":"read"}` + "\n" +
		`{"type":"tool-input-delta","id":"call_1","delta":"{\"path\":"}` + "\n"
	p := NewProxy("k")
	p.readIdle = -1
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	p.StreamResponse(rr, req, resp, "chatcmpl-tool", "m", 1)
	out := rr.Body.String()
	if strings.Contains(out, `"finish_reason":"tool_calls"`) || strings.Contains(out, `"finish_reason":"stop"`) {
		t.Fatalf("partial tool stream claimed success: %s", out)
	}
	if !strings.Contains(out, "data: [DONE]") || !strings.Contains(out, "server_error") {
		t.Fatalf("missing error delimiter: %s", out)
	}
}

func TestStreamClientCancelWritesNothingFurther(t *testing.T) {
	pr, pw := io.Pipe()
	p := NewProxy("k")
	p.readIdle = -1
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	resp := &http.Response{Body: pr}
	done := make(chan struct{})
	go func() {
		p.StreamResponse(rr, req, resp, "chatcmpl-cancel", "m", 1)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled stream did not return")
	}
	_ = pw.Close()
	if strings.Contains(rr.Body.String(), `"finish_reason":"stop"`) {
		t.Fatalf("cancel synthesized stop: %s", rr.Body.String())
	}
}

func TestIdleReaderTimesOut(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ir := newIdleReader(pr, 30*time.Millisecond)
	defer ir.Close()
	buf := make([]byte, 8)
	_, err := ir.Read(buf)
	if !errors.Is(err, errReadIdle) {
		t.Fatalf("err = %v, want errReadIdle", err)
	}
}

func TestUpstreamClientHasNoOverallTimeout(t *testing.T) {
	p := NewProxy("k")
	if p.Client.Timeout != 0 {
		t.Fatalf("client timeout = %s, want 0", p.Client.Timeout)
	}
	tr, ok := p.Client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("transport is not *http.Transport")
	}
	if tr.ResponseHeaderTimeout != upstreamHeaderTimeout {
		t.Fatalf("header timeout = %s", tr.ResponseHeaderTimeout)
	}
	if tr.TLSHandshakeTimeout != upstreamTLSHandshake {
		t.Fatalf("tls timeout = %s", tr.TLSHandshakeTimeout)
	}
}
