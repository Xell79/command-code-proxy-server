package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

// streamKind is the terminal classification of one upstream NDJSON body.
// It is computed after the read loop and is the only success/failure signal
// the Chat and Responses writers use. A kind is never inferred from "the
// loop ended", and a request is never replayed from one of these kinds.
type streamKind int

const (
	// kindEmpty is zero recognized events. It is a transport failure, not a
	// successful empty assistant turn.
	kindEmpty streamKind = iota
	// kindMetadataOnly is an explicit normal finish with no text, reasoning,
	// or tool call. Usage may be present. This is the only intentional empty
	// success, and only because upstream sent a completion terminal.
	kindMetadataOnly
	kindCompleted
	kindLength
	kindRefusal
	kindToolCalls
	kindUpstreamError
	kindTruncated
	kindClientCancel
)

// streamState accumulates one upstream generate stream.
// Content booleans record semantic output, not protocol framing.
type streamState struct {
	sawText      bool
	sawReasoning bool
	sawTool      bool
	sawFinish    bool
	finishReason string
	rawReason    string
	sawError     bool
	errMsg       string
	sawAbort     bool
	sawUsage     bool
	readErr      error
	canceled     bool
}

func (s *streamState) noteText(v string) {
	if v != "" {
		s.sawText = true
	}
}

func (s *streamState) noteReasoning(v string) {
	if v != "" {
		s.sawReasoning = true
	}
}

func (s *streamState) noteTool() {
	s.sawTool = true
}

func (s *streamState) noteFinish(event api.CCStreamEvent) {
	s.sawFinish = true
	s.finishReason = strings.ToLower(strings.TrimSpace(event.FinishReason))
	s.rawReason = strings.ToLower(strings.TrimSpace(event.RawFinishReason))
	if event.TotalUsage != nil {
		s.sawUsage = true
	}
}

func (s *streamState) noteError(event api.CCStreamEvent) {
	if s.sawError {
		return
	}
	s.sawError = true
	s.errMsg = "upstream stream error"
	if event.Error != nil && event.Error.Message != "" {
		s.errMsg = event.Error.Message
	}
}

func (s *streamState) noteAbort() {
	s.sawAbort = true
}

// observeLine updates state from one decoded upstream event.
// Unknown event types are ignored and do not count as output.
func (s *streamState) observeLine(event api.CCStreamEvent, text, reasoning string) {
	switch event.Type {
	case "text-delta":
		s.noteText(text)
	case "reasoning-delta", "thinking-delta", "reasoning-start":
		s.noteReasoning(reasoning)
	case "tool-use", "tool-delta", "tool-input-start", "tool-input-delta", "tool-call":
		s.noteTool()
	case "finish":
		s.noteFinish(event)
	case "error":
		s.noteError(event)
	case "abort":
		s.noteAbort()
	}
}

func (s *streamState) usableOutput() bool {
	return s.sawText || s.sawReasoning || s.sawTool
}

// normalCompletionReason is the narrow set of finish reasons that may
// authorize an empty assistant success. Anything else, including a missing
// reason when no finish event arrived, is not metadata-only success.
func normalCompletionReason(reason string) bool {
	switch reason {
	case "", "stop", "end_turn", "end-turn":
		return true
	default:
		return false
	}
}

func isToolFinishReason(reason string) bool {
	switch reason {
	case "tool_calls", "tool-calls", "tool_use":
		return true
	default:
		return false
	}
}

func isRefusalReason(reason string) bool {
	switch reason {
	case "refusal", "content_filter", "content-filter":
		return true
	default:
		return false
	}
}

func isLengthReason(reason string) bool {
	switch reason {
	case "length", "max_tokens":
		return true
	default:
		return false
	}
}

// classify returns the single terminal kind for this stream.
// Order is deliberate: cancel and upstream error outrank a late finish,
// and metadata-only is never the fallback for a missing terminal.
func (s streamState) classify() streamKind {
	if s.canceled || errors.Is(s.readErr, context.Canceled) {
		return kindClientCancel
	}
	if s.sawError {
		return kindUpstreamError
	}
	if s.sawAbort && !s.sawFinish {
		return kindTruncated
	}
	if !s.sawFinish {
		if s.readErr != nil && !errors.Is(s.readErr, io.EOF) {
			return kindTruncated
		}
		if !s.usableOutput() {
			return kindEmpty
		}
		return kindTruncated
	}

	reason := s.finishReason
	if isRefusalReason(s.rawReason) {
		reason = s.rawReason
	}
	switch {
	case isRefusalReason(reason) || isRefusalReason(s.rawReason):
		return kindRefusal
	case isLengthReason(reason) || isLengthReason(s.rawReason):
		return kindLength
	case isToolFinishReason(reason) || isToolFinishReason(s.rawReason):
		return kindToolCalls
	case s.sawTool && normalCompletionReason(reason):
		return kindToolCalls
	case !s.usableOutput() && normalCompletionReason(reason):
		return kindMetadataOnly
	case normalCompletionReason(reason) && s.sawTool:
		return kindToolCalls
	case normalCompletionReason(reason):
		return kindCompleted
	case s.sawTool:
		// A finish arrived, but its reason is not a known completion.
		// Do not promote that to a successful tool_calls terminal.
		return kindTruncated
	default:
		// Explicit finish whose reason is neither completion, length, nor
		// refusal. Treated as interrupted so an unknown reason cannot pass
		// for an empty success.
		return kindTruncated
	}
}

// chatFinishReason is the OpenAI finish_reason for a successful terminal.
// Truncation, upstream error, and cancel have no finish_reason; callers emit
// an error frame instead of inventing "stop".
func chatFinishReason(kind streamKind) (string, bool) {
	switch kind {
	case kindCompleted, kindMetadataOnly:
		return "stop", true
	case kindLength:
		return "length", true
	case kindRefusal:
		return "content_filter", true
	case kindToolCalls:
		return "tool_calls", true
	default:
		return "", false
	}
}

// responsesIncompleteReason is set only when the reason is known.
// Unknown interruptions omit the reason rather than inventing one.
func responsesIncompleteReason(kind streamKind) (string, bool) {
	switch kind {
	case kindLength:
		return "max_output_tokens", true
	case kindRefusal:
		return "content_filter", true
	default:
		return "", false
	}
}

func (k streamKind) successfulDelivery() bool {
	switch k {
	case kindCompleted, kindMetadataOnly, kindLength, kindRefusal, kindToolCalls:
		return true
	default:
		return false
	}
}

// errReadIdle is returned by idleReader when the upstream sends no bytes
// within the read-idle budget. It is a truncation, not a client cancel.
var errReadIdle = errors.New("upstream read idle timeout")

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func eventReasoning(event api.CCStreamEvent) string {
	if event.Text != "" {
		return event.Text
	}
	return event.Delta
}

// tokenUsage is the upstream totalUsage projection.
// Present distinguishes a missing object from explicit zeros.
// CacheKnown is false when InputTokenDetails is nil; Chat must then omit
// prompt_tokens_details rather than emit zeros.
type tokenUsage struct {
	InputTokens      int
	OutputTokens     int
	CachedTokens     int
	CacheWriteTokens int
	CacheKnown       bool
	Present          bool
}

func usageFromEvent(event api.CCStreamEvent) (tokenUsage, bool) {
	if event.TotalUsage == nil {
		return tokenUsage{}, false
	}
	u := tokenUsage{
		InputTokens:  event.TotalUsage.InputTokens,
		OutputTokens: event.TotalUsage.OutputTokens,
		Present:      true,
	}
	if d := event.TotalUsage.InputTokenDetails; d != nil {
		u.CachedTokens = d.CacheReadTokens
		u.CacheWriteTokens = d.CacheWriteTokens
		u.CacheKnown = true
	}
	return u, true
}

func openAIUsageFrom(u tokenUsage) *api.OpenAIUsage {
	var details *api.OpenAIUsageDetails
	if u.CacheKnown {
		details = &api.OpenAIUsageDetails{
			CachedTokens:     u.CachedTokens,
			CacheWriteTokens: u.CacheWriteTokens,
		}
	}
	return &api.OpenAIUsage{
		PromptTokens:        u.InputTokens,
		CompletionTokens:    u.OutputTokens,
		TotalTokens:         u.InputTokens + u.OutputTokens,
		PromptTokensDetails: details,
	}
}

func responsesUsageFrom(u tokenUsage) *api.ResponsesUsage {
	return &api.ResponsesUsage{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.InputTokens + u.OutputTokens,
	}
}

// writeNonStreamFailure writes the JSON error for a failed non-stream body.
// handled true means the caller returns immediately, including client cancel
// where nothing was written. handled false means the kind is a success
// terminal and the caller builds its own JSON.
func (p *Proxy) writeNonStreamFailure(w http.ResponseWriter, st *streamState, upstreamErrMsg string) bool {
	if st.canceled || errors.Is(st.readErr, context.Canceled) {
		return true
	}
	switch kind := st.classify(); kind {
	case kindUpstreamError:
		status := http.StatusBadGateway
		msg := upstreamErrMsg
		if msg == "" {
			msg = st.errMsg
		}
		errType, retryAfter := upstreamThrottleType(msg)
		clientMsg := publicThrottleMessage(errType)
		if errType != "api_error" {
			status = http.StatusTooManyRequests
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
		}
		p.writeOpenAIError(w, status, clientMsg, errType)
		return true
	case kindEmpty, kindTruncated:
		status := http.StatusBadGateway
		if errors.Is(st.readErr, errReadIdle) {
			status = http.StatusGatewayTimeout
		}
		p.writeOpenAIError(w, status, truncatedStreamMessage(kind), "api_error")
		return true
	}
	return false
}

func truncatedStreamMessage(kind streamKind) string {
	switch kind {
	case kindUpstreamError:
		return "Upstream request failed."
	case kindEmpty:
		return "Upstream returned no usable output and no finish event. The conversation context most likely exceeds the model limit — compact or reduce the message history and retry."
	default:
		return "Upstream stream ended before a finish event. Partial output was not a successful completion."
	}
}
