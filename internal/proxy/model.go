package proxy

import (
	"strings"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

// MapModel maps a client model name or short alias to the CommandCode model ID.
// Resolution order:
// 1. Prefix stripping ("command-code/", "commandcode/")
// 2. Dynamic model catalog (exact ID, short name, or normalized ID)
// 3. Static alias table
// 4. Passthrough unchanged
func MapModel(name string) string {
	lower := strings.ToLower(name)
	for _, prefix := range []string{"command-code/", "commandcode/"} {
		if strings.HasPrefix(lower, prefix) {
			name = name[len(prefix):]
			lower = strings.ToLower(name)
			break
		}
	}
	if id := defaultCatalog.resolve(name); id != "" {
		return id
	}
	switch lower {
	// DeepSeek
	case "deepseek-v4-pro", "deepseek-v4", "deepseek-pro":
		return "deepseek/deepseek-v4-pro"
	case "deepseek-v4-flash", "deepseek-flash":
		return "deepseek/deepseek-v4-flash"
	case "deepseek-v4.1-flash", "deepseek-v4.1":
		return "deepseek/deepseek-v4.1-flash"
	case "deepseek-v4-flash-fast":
		return "deepseek/deepseek-v4-flash-fast"
	case "deepseek-v4-flash-vision-exp":
		return "deepseek/deepseek-v4-flash-vision-exp"

	// MoonshotAI Kimi
	case "kimi-k3", "kimi3":
		return "moonshotai/kimi-k3"
	case "kimi-k2.7-code", "kimi2.7-code":
		return "moonshotai/kimi-k2.7-code"
	case "kimi-k2.7-code-highspeed", "kimi2.7-code-highspeed":
		return "moonshotai/kimi-k2.7-code-highspeed"
	case "kimi-k2.6", "kimi2.6":
		return "moonshotai/kimi-k2.6"
	case "kimi-k2.5", "kimi2.5":
		return "moonshotai/kimi-k2.5"

	// Zhipu / GLM
	case "glm-5.3-flash":
		return "z-ai/glm-5.3-flash"
	case "glm-5.3":
		return "zai-org/glm-5.3"
	case "glm-5.2":
		return "zai-org/glm-5.2"
	case "glm-5.2-fast":
		return "zai-org/glm-5.2-fast"
	case "glm-5.1":
		return "zai-org/glm-5.1"
	case "glm-5":
		return "zai-org/glm-5"

	// MiniMaxAI
	case "minimax-m3", "minimax3":
		return "minimaxai/minimax-m3"
	case "minimax-m2.7", "minimax2.7":
		return "minimaxai/minimax-m2.7"
	case "minimax-m2.5", "minimax2.5", "minimax":
		return "minimaxai/minimax-m2.5"

	// Xiaomi MiMo
	case "mimo-v2.5-pro", "mimo-pro":
		return "xiaomi/mimo-v2.5-pro"
	case "mimo-v2.5", "mimo":
		return "xiaomi/mimo-v2.5"

	// Qwen
	case "qwen-3.8-max-0902":
		return "qwen/qwen3.8-max-0902"
	case "qwen-3.8-max", "qwen3.8-max":
		return "qwen/qwen3.8-max"
	case "qwen-3.8-27b", "qwen3.8-27b":
		return "qwen/qwen3.8-27b"
	case "qwen-3.8-flash", "qwen3.8-flash":
		return "qwen/qwen3.8-flash"
	case "qwen-3.7-max", "qwen3.7-max":
		return "qwen/qwen3.7-max"
	case "qwen-3.7-plus", "qwen3.7-plus":
		return "qwen/qwen3.7-plus"
	case "qwen-3.7-flash", "qwen3.7-flash":
		return "qwen/qwen3.7-flash"
	case "qwen-3.6-max-preview", "qwen3.6-max":
		return "qwen/qwen3.6-max-preview"
	case "qwen-3.6-plus", "qwen3.6-plus", "qwen3.6":
		return "qwen/qwen3.6-plus"

	// StepFun
	case "step-3.7-flash", "step3.7":
		return "stepfun/step-3.7-flash"
	case "step-3.5-flash", "step3.5":
		return "stepfun/step-3.5-flash"

	// Active Free models
	case "longcat-2.0:free", "longcat:free", "longcat":
		return "meituan/longcat-2.0:free"
	case "laguna-s-2.1-free", "laguna:free", "laguna":
		return "poolside/laguna-s-2.1-free"
	case "ling-3.0-flash-sante:free", "ling-sante:free", "ling:free", "ling":
		return "inclusionai/ling-3.0-flash-sante:free"

	// Google Gemini
	case "gemini-3.8-flash", "gemini3.8-flash":
		return "google/gemini-3.8-flash"
	case "gemini-3.7-flash", "gemini3.7-flash":
		return "google/gemini-3.7-flash"
	case "gemini-3.6-flash", "gemini3.6-flash":
		return "google/gemini-3.6-flash"
	case "gemini-3.5-flash", "gemini-flash":
		return "google/gemini-3.5-flash"
	case "gemini-3.5-flash-lite", "gemini-flash-lite":
		return "google/gemini-3.5-flash-lite"
	case "gemini-3.1-flash-lite":
		return "google/gemini-3.1-flash-lite"

	// Nvidia
	case "nemotron-3-ultra", "nemotron":
		return "nvidia/nemotron-3-ultra-550b-a55b"

	default:
		return name // pass through as-is
	}
}

// modelContextLengths maps lowercase canonical model IDs to their context window token limits.
var modelContextLengths = map[string]int{
	// DeepSeek
	"deepseek/deepseek-v4-pro":              1000000,
	"deepseek/deepseek-v4-flash":            1000000,
	"deepseek/deepseek-v4.1-flash":          1000000,
	"deepseek/deepseek-v4-flash-fast":       1000000,
	"deepseek/deepseek-v4-flash-vision-exp": 1000000,

	// MoonshotAI
	"moonshotai/kimi-k3":                  1000000,
	"moonshotai/kimi-k2.7-code":           262144,
	"moonshotai/kimi-k2.7-code-highspeed": 262144,
	"moonshotai/kimi-k2.6":                262144,
	"moonshotai/kimi-k2.5":                262144,

	// ZhipuAI
	"z-ai/glm-5.3-flash":   1048576,
	"zai-org/glm-5.3":      1048576,
	"zai-org/glm-5.2":      1048576,
	"zai-org/glm-5.2-fast": 1048576,
	"zai-org/glm-5.1":      202752,
	"zai-org/glm-5":        202752,

	// MiniMaxAI
	"minimaxai/minimax-m3":   1000000,
	"minimaxai/minimax-m2.7": 204800,
	"minimaxai/minimax-m2.5": 204800,

	// Xiaomi MiMo
	"xiaomi/mimo-v2.5-pro": 1048576,
	"xiaomi/mimo-v2.5":     1048576,

	// Qwen
	"qwen/qwen3.8-max-0902":    1048576,
	"qwen/qwen3.8-max":         1048576,
	"qwen/qwen3.8-27b":         1048576,
	"qwen/qwen3.8-flash":       1048576,
	"qwen/qwen3.7-max":         1048576,
	"qwen/qwen3.7-plus":        1048576,
	"qwen/qwen3.7-flash":       1048576,
	"qwen/qwen3.6-max-preview": 1048576,
	"qwen/qwen3.6-plus":        1048576,

	// StepFun
	"stepfun/step-3.7-flash": 262144,
	"stepfun/step-3.5-flash": 262144,

	// Google
	"google/gemini-3.8-flash":      1048576,
	"google/gemini-3.7-flash":      1048576,
	"google/gemini-3.6-flash":      1048576,
	"google/gemini-3.5-flash":      1048576,
	"google/gemini-3.5-flash-lite": 1048576,
	"google/gemini-3.1-flash-lite": 1048576,

	// Anthropic
	"claude-sonnet-5":   1000000,
	"claude-sonnet-4-6": 1000000,
	"claude-fable-5-1":  1000000,
	"claude-fable-5":    1000000,
	"claude-opus-5":     1000000,
	"claude-opus-4-8":   1000000,
	"claude-opus-4-7":   1000000,
	"claude-opus-4-6":   200000,
	"claude-haiku-4-5":  200000,

	// OpenAI
	"gpt-6-astra":   1050000,
	"gpt-5.6-sol":   1050000,
	"gpt-5.6-terra": 1050000,
	"gpt-5.6-luna":  1050000,
	"gpt-5.5":       1050000,
	"gpt-5.4":       1050000,
	"gpt-5.3-codex": 400000,
	"gpt-5.4-mini":  400000,

	// Sakana & Nvidia & xAI
	"sakana/fugu-ultra":                 1000000,
	"nvidia/nemotron-3-ultra-550b-a55b": 131072,
	"xai/grok-4.6":                      1000000,
	"xai/grok-4.5":                      1000000,
}

// LookupContextLength returns the known context window for model id, or 0 if unknown.
func LookupContextLength(id string) int {
	return modelContextLengths[strings.ToLower(strings.TrimSpace(id))]
}

// staticModels returns the built-in static list of models.
func staticModels() []api.OpenAIModel {
	return []api.OpenAIModel{
		// DeepSeek
		{ID: "deepseek/deepseek-v4-pro", Object: "model", Created: 0, OwnedBy: "deepseek"},
		{ID: "deepseek/deepseek-v4-flash", Object: "model", Created: 0, OwnedBy: "deepseek"},
		{ID: "deepseek/deepseek-v4.1-flash", Object: "model", Created: 0, OwnedBy: "deepseek"},
		{ID: "deepseek/deepseek-v4-flash-fast", Object: "model", Created: 0, OwnedBy: "deepseek"},
		{ID: "deepseek/deepseek-v4-flash-vision-exp", Object: "model", Created: 0, OwnedBy: "deepseek"},
		// MoonshotAI
		{ID: "moonshotai/kimi-k3", Object: "model", Created: 0, OwnedBy: "moonshotai"},
		{ID: "moonshotai/kimi-k2.7-code", Object: "model", Created: 0, OwnedBy: "moonshotai"},
		{ID: "moonshotai/kimi-k2.7-code-highspeed", Object: "model", Created: 0, OwnedBy: "moonshotai"},
		{ID: "moonshotai/kimi-k2.6", Object: "model", Created: 0, OwnedBy: "moonshotai"},
		{ID: "moonshotai/kimi-k2.5", Object: "model", Created: 0, OwnedBy: "moonshotai"},
		// ZhipuAI
		{ID: "z-ai/glm-5.3-flash", Object: "model", Created: 0, OwnedBy: "zhipuai"},
		{ID: "zai-org/glm-5.3", Object: "model", Created: 0, OwnedBy: "zhipuai"},
		{ID: "zai-org/glm-5.2", Object: "model", Created: 0, OwnedBy: "zhipuai"},
		{ID: "zai-org/glm-5.2-fast", Object: "model", Created: 0, OwnedBy: "zhipuai"},
		{ID: "zai-org/glm-5.1", Object: "model", Created: 0, OwnedBy: "zhipuai"},
		{ID: "zai-org/glm-5", Object: "model", Created: 0, OwnedBy: "zhipuai"},
		// MiniMaxAI
		{ID: "minimaxai/minimax-m3", Object: "model", Created: 0, OwnedBy: "minimaxai"},
		{ID: "minimaxai/minimax-m2.7", Object: "model", Created: 0, OwnedBy: "minimaxai"},
		{ID: "minimaxai/minimax-m2.5", Object: "model", Created: 0, OwnedBy: "minimaxai"},
		// Xiaomi MiMo
		{ID: "xiaomi/mimo-v2.5-pro", Object: "model", Created: 0, OwnedBy: "xiaomi"},
		{ID: "xiaomi/mimo-v2.5", Object: "model", Created: 0, OwnedBy: "xiaomi"},
		// Qwen
		{ID: "qwen/qwen3.8-max-0902", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.8-max", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.8-27b", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.8-flash", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.7-max", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.7-plus", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.7-flash", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.6-max-preview", Object: "model", Created: 0, OwnedBy: "qwen"},
		{ID: "qwen/qwen3.6-plus", Object: "model", Created: 0, OwnedBy: "qwen"},
		// StepFun
		{ID: "stepfun/step-3.7-flash", Object: "model", Created: 0, OwnedBy: "stepfun"},
		{ID: "stepfun/step-3.5-flash", Object: "model", Created: 0, OwnedBy: "stepfun"},
		// Free models
		{ID: "meituan/longcat-2.0:free", Object: "model", Created: 0, OwnedBy: "meituan"},
		{ID: "poolside/laguna-s-2.1-free", Object: "model", Created: 0, OwnedBy: "poolside"},
		{ID: "inclusionai/ling-3.0-flash-sante:free", Object: "model", Created: 0, OwnedBy: "inclusionai"},
		// Google
		{ID: "google/gemini-3.8-flash", Object: "model", Created: 0, OwnedBy: "google"},
		{ID: "google/gemini-3.7-flash", Object: "model", Created: 0, OwnedBy: "google"},
		{ID: "google/gemini-3.6-flash", Object: "model", Created: 0, OwnedBy: "google"},
		{ID: "google/gemini-3.5-flash", Object: "model", Created: 0, OwnedBy: "google"},
		{ID: "google/gemini-3.5-flash-lite", Object: "model", Created: 0, OwnedBy: "google"},
		{ID: "google/gemini-3.1-flash-lite", Object: "model", Created: 0, OwnedBy: "google"},
		// Anthropic
		{ID: "claude-sonnet-5", Object: "model", Created: 0, OwnedBy: "anthropic"},
		{ID: "claude-sonnet-4-6", Object: "model", Created: 0, OwnedBy: "anthropic"},
		{ID: "claude-fable-5-1", Object: "model", Created: 0, OwnedBy: "anthropic"},
		{ID: "claude-fable-5", Object: "model", Created: 0, OwnedBy: "anthropic"},
		{ID: "claude-opus-5", Object: "model", Created: 0, OwnedBy: "anthropic"},
		{ID: "claude-opus-4-8", Object: "model", Created: 0, OwnedBy: "anthropic"},
		{ID: "claude-opus-4-7", Object: "model", Created: 0, OwnedBy: "anthropic"},
		{ID: "claude-haiku-4-5", Object: "model", Created: 0, OwnedBy: "anthropic"},
		// OpenAI
		{ID: "gpt-6-astra", Object: "model", Created: 0, OwnedBy: "openai"},
		{ID: "gpt-5.6-sol", Object: "model", Created: 0, OwnedBy: "openai"},
		{ID: "gpt-5.6-terra", Object: "model", Created: 0, OwnedBy: "openai"},
		{ID: "gpt-5.6-luna", Object: "model", Created: 0, OwnedBy: "openai"},
		{ID: "gpt-5.5", Object: "model", Created: 0, OwnedBy: "openai"},
		{ID: "gpt-5.4", Object: "model", Created: 0, OwnedBy: "openai"},
		{ID: "gpt-5.3-codex", Object: "model", Created: 0, OwnedBy: "openai"},
		{ID: "gpt-5.4-mini", Object: "model", Created: 0, OwnedBy: "openai"},
		// Sakana & Nvidia & xAI
		{ID: "sakana/fugu-ultra", Object: "model", Created: 0, OwnedBy: "sakana"},
		{ID: "nvidia/nemotron-3-ultra-550b-a55b", Object: "model", Created: 0, OwnedBy: "nvidia"},
		{ID: "xai/grok-4.6", Object: "model", Created: 0, OwnedBy: "xai"},
		{ID: "xai/grok-4.5", Object: "model", Created: 0, OwnedBy: "xai"},
	}
}

// getCombinedModels returns static models with context lengths populated, plus any new
// models from the catalog deduplicated by normalized ID.
func getCombinedModels(cat *modelCatalog) []api.OpenAIModel {
	base := staticModels()
	for i := range base {
		if base[i].ContextLength == 0 {
			base[i].ContextLength = LookupContextLength(base[i].ID)
		}
	}
	if cat == nil || !cat.isLoaded() {
		return base
	}
	seen := make(map[string]bool, len(base))
	for _, m := range base {
		seen[normalizeModelID(m.ID)] = true
	}
	combined := append([]api.OpenAIModel(nil), base...)
	for _, catModel := range cat.openAIModels() {
		norm := normalizeModelID(catModel.ID)
		if !seen[norm] {
			seen[norm] = true
			combined = append(combined, catModel)
		}
	}
	return combined
}
