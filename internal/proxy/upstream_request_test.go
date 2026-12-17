package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
	"github.com/dev2k6/command-code-proxy-server/internal/version"
)

func TestCreateUpstreamRequestCLIProtocol(t *testing.T) {
	p := NewProxy("")
	p.BaseURL = "https://example.com"
	threadID := uuid.New().String()
	req, err := p.CreateUpstreamRequest(context.Background(), api.CCRequestBody{ThreadID: threadID}, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != http.MethodPost || req.URL.String() != "https://example.com/v1/generate" {
		t.Fatalf("unexpected upstream request: %s %s", req.Method, req.URL)
	}
	for name, want := range map[string]string{
		"Content-Type":           "application/json",
		"Authorization":          "Bearer test-key",
		"Accept":                 "text/event-stream",
		"User-Agent":             "cli",
		"x-command-code-version": version.GetCommandCodeVersion(),
		"x-cli-environment":      "production",
		"x-cli-surface":          "cli",
		"x-project-slug":         "command-code-proxy",
		"x-taste-learning":       "false",
		"x-session-id":           threadID,
	} {
		if got := req.Header.Get(name); got != want {
			t.Errorf("header %s = %q, want %q", name, got, want)
		}
	}
	var body api.CCRequestBody
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.ThreadID != threadID {
		t.Errorf("body threadId = %q, want %q", body.ThreadID, threadID)
	}
}
