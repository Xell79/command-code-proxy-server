package proxy

import (
	"testing"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestBuildRequest_MaxTokensClamp(t *testing.T) {
	p := NewProxy("test-key")

	intPtr := func(i int) *int { return &i }

	tests := []struct {
		name                string
		maxTokens           *int
		maxCompletionTokens *int
		expectedMaxTokens   int
	}{
		{
			name:              "unset max tokens defaults to 64000",
			expectedMaxTokens: 64000,
		},
		{
			name:              "zero max tokens defaults to 64000",
			maxTokens:         intPtr(0),
			expectedMaxTokens: 64000,
		},
		{
			name:              "negative max tokens defaults to 64000",
			maxTokens:         intPtr(-10),
			expectedMaxTokens: 64000,
		},
		{
			name:              "valid max tokens within ceiling untouched",
			maxTokens:         intPtr(128000),
			expectedMaxTokens: 128000,
		},
		{
			name:              "max tokens at exact 200k ceiling untouched",
			maxTokens:         intPtr(200000),
			expectedMaxTokens: 200000,
		},
		{
			name:              "max tokens above 200k ceiling clamped",
			maxTokens:         intPtr(500000),
			expectedMaxTokens: 200000,
		},
		{
			name:                "max completion tokens overrides max tokens and clamped",
			maxTokens:           intPtr(1000),
			maxCompletionTokens: intPtr(300000),
			expectedMaxTokens:   200000,
		},
		{
			name:                "negative max completion tokens defaults to 64000",
			maxTokens:           intPtr(100000),
			maxCompletionTokens: intPtr(-5),
			expectedMaxTokens:   64000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := api.OpenAIChatRequest{
				Model: "gpt-5.4",
				Messages: []api.OpenAIMessage{
					{Role: "user", Content: "hello"},
				},
				MaxTokens:           tt.maxTokens,
				MaxCompletionTokens: tt.maxCompletionTokens,
			}

			body, err := p.BuildRequest(req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if body.Params.MaxTokens != tt.expectedMaxTokens {
				t.Errorf("got MaxTokens = %d, want %d", body.Params.MaxTokens, tt.expectedMaxTokens)
			}
		})
	}
}
