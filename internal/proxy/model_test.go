package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

func TestMapModel(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		// DeepSeek
		{"deepseek-v4-pro", "deepseek/deepseek-v4-pro"},
		{"deepseek-v4", "deepseek/deepseek-v4-pro"},
		{"DEEPSEEK-PRO", "deepseek/deepseek-v4-pro"},
		{"deepseek-v4-flash", "deepseek/deepseek-v4-flash"},
		{"deepseek-flash", "deepseek/deepseek-v4-flash"},
		{"deepseek-v4.1-flash", "deepseek/deepseek-v4.1-flash"},
		{"deepseek-v4.1", "deepseek/deepseek-v4.1-flash"},
		{"deepseek-v4-flash-fast", "deepseek/deepseek-v4-flash-fast"},

		// MoonshotAI Kimi
		{"kimi-k3", "moonshotai/kimi-k3"},
		{"kimi3", "moonshotai/kimi-k3"},
		{"kimi-k2.7-code", "moonshotai/kimi-k2.7-code"},
		{"kimi-k2.7-code-highspeed", "moonshotai/kimi-k2.7-code-highspeed"},
		{"kimi-k2.6", "moonshotai/kimi-k2.6"},
		{"kimi-k2.5", "moonshotai/kimi-k2.5"},

		// Zhipu / GLM
		{"glm-5.3-flash", "z-ai/glm-5.3-flash"},
		{"glm-5.3", "zai-org/glm-5.3"},
		{"glm-5.2", "zai-org/glm-5.2"},
		{"glm-5.2-fast", "zai-org/glm-5.2-fast"},
		{"glm-5.1", "zai-org/glm-5.1"},
		{"glm-5", "zai-org/glm-5"},

		// MiniMax
		{"minimax-m3", "minimaxai/minimax-m3"},
		{"minimax3", "minimaxai/minimax-m3"},
		{"minimax-m2.7", "minimaxai/minimax-m2.7"},
		{"minimax-m2.5", "minimaxai/minimax-m2.5"},
		{"minimax", "minimaxai/minimax-m2.5"},

		// Xiaomi MiMo
		{"mimo-v2.5-pro", "xiaomi/mimo-v2.5-pro"},
		{"mimo-pro", "xiaomi/mimo-v2.5-pro"},
		{"mimo-v2.5", "xiaomi/mimo-v2.5"},
		{"mimo", "xiaomi/mimo-v2.5"},

		// Qwen
		{"qwen-3.8-max-0902", "qwen/qwen3.8-max-0902"},
		{"qwen-3.8-max", "qwen/qwen3.8-max"},
		{"qwen-3.8-27b", "qwen/qwen3.8-27b"},
		{"qwen-3.8-flash", "qwen/qwen3.8-flash"},
		{"qwen-3.7-max", "qwen/qwen3.7-max"},
		{"qwen-3.7-plus", "qwen/qwen3.7-plus"},
		{"qwen-3.7-flash", "qwen/qwen3.7-flash"},
		{"qwen-3.6-max-preview", "qwen/qwen3.6-max-preview"},
		{"qwen-3.6-plus", "qwen/qwen3.6-plus"},
		{"qwen3.6", "qwen/qwen3.6-plus"},

		// StepFun
		{"step-3.7-flash", "stepfun/step-3.7-flash"},
		{"step3.7", "stepfun/step-3.7-flash"},
		{"step-3.5-flash", "stepfun/step-3.5-flash"},
		{"step3.5", "stepfun/step-3.5-flash"},

		// Free models
		{"longcat-2.0:free", "meituan/longcat-2.0:free"},
		{"longcat", "meituan/longcat-2.0:free"},
		{"laguna-s-2.1-free", "poolside/laguna-s-2.1-free"},
		{"laguna", "poolside/laguna-s-2.1-free"},
		{"ling-3.0-flash-sante:free", "inclusionai/ling-3.0-flash-sante:free"},
		{"ling", "inclusionai/ling-3.0-flash-sante:free"},

		// Google Gemini
		{"gemini-3.8-flash", "google/gemini-3.8-flash"},
		{"gemini-3.7-flash", "google/gemini-3.7-flash"},
		{"gemini-3.6-flash", "google/gemini-3.6-flash"},
		{"gemini-3.5-flash", "google/gemini-3.5-flash"},
		{"gemini-flash", "google/gemini-3.5-flash"},
		{"gemini-3.5-flash-lite", "google/gemini-3.5-flash-lite"},
		{"gemini-3.1-flash-lite", "google/gemini-3.1-flash-lite"},

		// Nvidia
		{"nemotron-3-ultra", "nvidia/nemotron-3-ultra-550b-a55b"},
		{"nemotron", "nvidia/nemotron-3-ultra-550b-a55b"},

		// Full IDs pass through
		{"qwen/qwen3.8-max", "qwen/qwen3.8-max"},
		{"stepfun/step-3.7-flash", "stepfun/step-3.7-flash"},
		{"claude-sonnet-5", "claude-sonnet-5"},
		{"gpt-6-astra", "gpt-6-astra"},
		{"sakana/fugu-ultra", "sakana/fugu-ultra"},

		// Provider prefix stripping
		{"command-code/deepseek/deepseek-v4-flash", "deepseek/deepseek-v4-flash"},
		{"command-code/mimo", "xiaomi/mimo-v2.5"},
		{"commandcode/deepseek-v4-flash", "deepseek/deepseek-v4-flash"},
		{"COMMAND-CODE/mimo", "xiaomi/mimo-v2.5"},

		// Unknown or expired free model names pass through as-is
		{"deepseek-v4-flash-free", "deepseek-v4-flash-free"},
		{"qwen-3.7-max-free", "qwen-3.7-max-free"},
		{"some/unknown-model", "some/unknown-model"},
		{"", ""},
	}
	for _, c := range cases {
		got := MapModel(c.in)
		if got != c.want {
			t.Errorf("MapModel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestModelContextLengthsMapSanity(t *testing.T) {
	if len(modelContextLengths) == 0 {
		t.Fatal("expected modelContextLengths map to be populated")
	}
	for id, cl := range modelContextLengths {
		if strings.ToLower(id) != id {
			t.Errorf("modelContextLengths key %q must be lowercase", id)
		}
		if cl <= 0 {
			t.Errorf("modelContextLengths[%q] = %d; want positive value", id, cl)
		}
	}
}

func TestLookupContextLength(t *testing.T) {
	tests := []struct {
		id   string
		want int
	}{
		{"deepseek/deepseek-v4-pro", 1000000},
		{"DeepSeek/DeepSeek-V4-Pro", 1000000},
		{"claude-sonnet-4-6", 1000000},
		{"gpt-5.4", 1050000},
		{"unknown-model-xyz", 0},
	}
	for _, tt := range tests {
		got := LookupContextLength(tt.id)
		if got != tt.want {
			t.Errorf("LookupContextLength(%q) = %d, want %d", tt.id, got, tt.want)
		}
	}
}

func TestHandleModelsIncludesContextLength(t *testing.T) {
	p := NewProxy("test-key")
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r.Header.Set("Authorization", "Bearer test-key")

	p.HandleModels(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var list api.OpenAIModelList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("failed to unmarshal model list: %v", err)
	}

	foundDeepSeek := false
	for _, m := range list.Data {
		if m.ID == "deepseek/deepseek-v4-pro" {
			foundDeepSeek = true
			if m.ContextLength != 1000000 {
				t.Errorf("deepseek context_length = %d, want 1000000", m.ContextLength)
			}
		}
	}
	if !foundDeepSeek {
		t.Error("deepseek/deepseek-v4-pro not found in models list")
	}
}

func TestMapModelWithCatalog(t *testing.T) {
	// Populate defaultCatalog with test entries
	defaultCatalog.update([]string{
		"custom-org/future-model-1",
		"deepseek/deepseek-v4-pro",
	})
	defer func() {
		// Reset defaultCatalog
		defaultCatalog.mu.Lock()
		defaultCatalog.ids = nil
		defaultCatalog.byID = nil
		defaultCatalog.byShort = nil
		defaultCatalog.byNorm = nil
		defaultCatalog.loaded = false
		defaultCatalog.mu.Unlock()
	}()

	// 1. Catalog hit on exact ID
	if got := MapModel("custom-org/future-model-1"); got != "custom-org/future-model-1" {
		t.Errorf("got %q, want custom-org/future-model-1", got)
	}

	// 2. Catalog hit with prefix stripping
	if got := MapModel("command-code/future-model-1"); got != "custom-org/future-model-1" {
		t.Errorf("got %q, want custom-org/future-model-1 after prefix stripping", got)
	}

	// 3. Catalog miss falls back to static alias
	if got := MapModel("kimi-k3"); got != "moonshotai/kimi-k3" {
		t.Errorf("got %q, want moonshotai/kimi-k3 from static alias", got)
	}
}

func TestGetCombinedModels(t *testing.T) {
	// 1. Unloaded catalog returns static models
	unloaded := &modelCatalog{}
	modelsUnloaded := getCombinedModels(unloaded)
	if len(modelsUnloaded) != len(staticModels()) {
		t.Errorf("got %d models, want %d", len(modelsUnloaded), len(staticModels()))
	}

	// 2. Loaded catalog merges new models and dedups
	loaded := &modelCatalog{}
	loaded.update([]string{
		"deepseek/deepseek-v4-pro", // duplicate of static
		"newvendor/new-model-2026", // brand new model
	})
	modelsLoaded := getCombinedModels(loaded)
	if len(modelsLoaded) != len(staticModels())+1 {
		t.Errorf("got %d models, want %d (static + 1 new)", len(modelsLoaded), len(staticModels())+1)
	}

	foundNew := false
	for _, m := range modelsLoaded {
		if m.ID == "newvendor/new-model-2026" {
			foundNew = true
			if m.OwnedBy != "newvendor" {
				t.Errorf("got owned_by %q, want newvendor", m.OwnedBy)
			}
		}
	}
	if !foundNew {
		t.Error("newvendor/new-model-2026 not found in combined models")
	}
}
