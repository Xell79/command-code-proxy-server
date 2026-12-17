package proxy

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

// paramError is a client-facing 400 for a generation control the upstream
// wire schema does not honor. Defaults that match "unset" are not errors.
type paramError struct {
	Name    string
	Message string
}

func (e *paramError) Error() string {
	return e.Message
}

func unsupported(name string) *paramError {
	return &paramError{
		Name:    name,
		Message: fmt.Sprintf("unsupported parameter: %s is not forwarded to CommandCode", name),
	}
}

// includeUsage reports whether the client asked to suppress the usage chunk.
// Omitted and include_usage=true keep the existing behavior (emit usage when
// upstream reported it). include_usage=false is honored. Other stream_options
// keys are ignored; they do not change generation.
func includeUsage(streamOptions any) bool {
	if streamOptions == nil {
		return true
	}
	raw, err := json.Marshal(streamOptions)
	if err != nil {
		return true
	}
	var opts struct {
		IncludeUsage *bool `json:"include_usage"`
	}
	if err := json.Unmarshal(raw, &opts); err != nil || opts.IncludeUsage == nil {
		return true
	}
	return *opts.IncludeUsage
}

func validateChatParams(req api.OpenAIChatRequest) error {
	if err := rejectN(req.N); err != nil {
		return err
	}
	if err := rejectToolChoice(req.ToolChoice); err != nil {
		return err
	}
	if err := rejectParallel(req.ParallelToolCalls); err != nil {
		return err
	}
	if err := rejectResponseFormat(req.ResponseFormat); err != nil {
		return err
	}
	if err := rejectStop(req.Stop); err != nil {
		return err
	}
	if err := rejectTopP(req.TopP); err != nil {
		return err
	}
	if err := rejectPenalty("presence_penalty", req.PresencePenalty); err != nil {
		return err
	}
	if err := rejectPenalty("frequency_penalty", req.FrequencyPenalty); err != nil {
		return err
	}
	if err := rejectLogprobs(req.Logprobs, req.TopLogprobs); err != nil {
		return err
	}
	return nil
}

func validateResponsesParams(req api.OpenAIResponsesRequest) error {
	chat := api.OpenAIChatRequest{
		N:                 req.N,
		ToolChoice:        req.ToolChoice,
		ParallelToolCalls: req.ParallelToolCalls,
		ResponseFormat:    req.ResponseFormat,
		Stop:              req.Stop,
		TopP:              req.TopP,
		PresencePenalty:   req.PresencePenalty,
		FrequencyPenalty:  req.FrequencyPenalty,
		Logprobs:          req.Logprobs,
		TopLogprobs:       req.TopLogprobs,
	}
	if err := validateChatParams(chat); err != nil {
		return err
	}
	if req.Truncation != nil {
		v := strings.ToLower(strings.TrimSpace(*req.Truncation))
		if v != "" && v != "disabled" {
			return unsupported("truncation")
		}
	}
	if err := rejectResponsesText(req.Text); err != nil {
		return err
	}
	return nil
}

func rejectN(n *int) error {
	if n != nil && *n != 1 {
		return unsupported("n")
	}
	return nil
}

func rejectParallel(v *bool) error {
	if v != nil && !*v {
		return unsupported("parallel_tool_calls")
	}
	return nil
}

func rejectTopP(v *float64) error {
	if v != nil && *v != 1 {
		return unsupported("top_p")
	}
	return nil
}

func rejectPenalty(name string, v *float64) error {
	if v != nil && *v != 0 {
		return unsupported(name)
	}
	return nil
}

func rejectLogprobs(enabled *bool, top *int) error {
	if enabled != nil && *enabled {
		return unsupported("logprobs")
	}
	if top != nil && *top != 0 {
		return unsupported("top_logprobs")
	}
	return nil
}

func rejectToolChoice(v any) error {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "", "auto":
			return nil
		default:
			return unsupported("tool_choice")
		}
	default:
		return unsupported("tool_choice")
	}
}

func rejectStop(v any) error {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return unsupported("stop")
	case []any:
		if len(t) == 0 {
			return nil
		}
		return unsupported("stop")
	default:
		return unsupported("stop")
	}
}

func rejectResponseFormat(v any) error {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return unsupported("response_format")
	}
	var parsed struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return unsupported("response_format")
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Type)) {
	case "", "text":
		return nil
	default:
		return unsupported("response_format")
	}
}

func rejectResponsesText(v any) error {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return unsupported("text")
	}
	var parsed struct {
		Format struct {
			Type string `json:"type"`
		} `json:"format"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return unsupported("text")
	}
	kind := strings.ToLower(strings.TrimSpace(parsed.Format.Type))
	if kind == "" || kind == "text" {
		return nil
	}
	return unsupported("text.format")
}
