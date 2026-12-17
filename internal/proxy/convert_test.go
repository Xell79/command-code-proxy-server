package proxy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestConvertMessagesNeverEmitsNullContent(t *testing.T) {
	msgs := []api.OpenAIMessage{
		{Role: "assistant", Content: ""},
		{Role: "assistant", Content: nil},
		{Role: "user", Content: ""},
		{Role: "assistant", ToolCalls: []api.ToolCall{{
			ID:       "call_1",
			Type:     "function",
			Function: api.FunctionCall{Name: "f", Arguments: "{}"},
		}}},
	}

	cc := ConvertMessages(msgs)
	body := api.CCRequestBody{
		Params: api.CCChatParams{Model: "m", Messages: cc},
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	s := string(data)
	if strings.Contains(s, `"content":null`) {
		t.Fatalf("serialized body contains \"content\":null:\n%s", s)
	}
	for i, m := range cc {
		if len(m.Content) == 0 {
			t.Fatalf("message %d (%s) has empty content parts", i, m.Role)
		}
	}
}

func TestExtractSystemDeveloperRole(t *testing.T) {
	msgs := []api.OpenAIMessage{
		{Role: "system", Content: "You are an assistant."},
		{Role: "developer", Content: "Follow developer rules."},
		{Role: "user", Content: "Hello world"},
	}

	sys, rest := ExtractSystem(msgs)
	if !strings.Contains(sys, "You are an assistant.") {
		t.Fatalf("expected system prompt to contain system message, got %q", sys)
	}
	if !strings.Contains(sys, "Follow developer rules.") {
		t.Fatalf("expected system prompt to contain developer message, got %q", sys)
	}
	if len(rest) != 1 || rest[0].Role != "user" {
		t.Fatalf("expected rest to have only 1 user message, got %v", rest)
	}
}

func TestConvertMessagesVisionAndReasoning(t *testing.T) {
	reasoning := "Thinking about the image..."
	msgs := []api.OpenAIMessage{
		{
			Role: "user",
			Content: []any{
				map[string]any{"type": "text", "text": "Describe this:"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUg=="}},
			},
		},
		{
			Role:             "assistant",
			Content:          "It is a transparent square.",
			ReasoningContent: &reasoning,
		},
	}

	cc := ConvertMessages(msgs)
	if len(cc) != 2 {
		t.Fatalf("expected 2 cc messages, got %d", len(cc))
	}

	// User message checks
	userParts := cc[0].Content
	if len(userParts) != 2 {
		t.Fatalf("expected 2 user parts, got %d", len(userParts))
	}
	if userParts[0].Type != "text" || userParts[0].Text == nil || *userParts[0].Text != "Describe this:" {
		t.Fatalf("unexpected text part: %#v", userParts[0])
	}
	if userParts[1].Type != "image" || userParts[1].Image == nil || *userParts[1].Image != "iVBORw0KGgoAAAANSUhEUg==" {
		t.Fatalf("unexpected image part: %#v", userParts[1])
	}
	if userParts[1].MediaType == nil || *userParts[1].MediaType != "image/png" {
		t.Fatalf("unexpected mediaType: %#v", userParts[1])
	}

	// Assistant message checks (reasoning part prepended)
	asstParts := cc[1].Content
	if len(asstParts) < 2 {
		t.Fatalf("expected at least 2 assistant parts (reasoning + text), got %d", len(asstParts))
	}
	if asstParts[0].Type != "reasoning" || asstParts[0].Text == nil || *asstParts[0].Text != reasoning {
		t.Fatalf("expected reasoning part, got %#v", asstParts[0])
	}
	if asstParts[1].Type != "text" || asstParts[1].Text == nil || *asstParts[1].Text != "It is a transparent square." {
		t.Fatalf("expected text part, got %#v", asstParts[1])
	}
}
