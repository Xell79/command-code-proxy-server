package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
	"github.com/dev2k6/command-code-proxy-server/internal/version"
	"github.com/google/uuid"
)

const defaultBaseURL = "https://api.commandcode.ai"
const maxBodyBytes int64 = 32 << 20 // 32 MB

// Staged upstream budgets replace the old 300s http.Client.Timeout, which
// aborted a healthy generation at five minutes. There is no overall request
// deadline. A silent upstream is cut by readIdle instead.
const (
	upstreamDialTimeout     = 10 * time.Second
	upstreamTLSHandshake    = 10 * time.Second
	upstreamHeaderTimeout   = 60 * time.Second
	upstreamIdleConnTimeout = 90 * time.Second
	upstreamContinueTimeout = 1 * time.Second
	upstreamReadIdle        = 120 * time.Second
)

// maxUpstreamTokens is the hard ceiling the CommandCode API validates
// params.max_tokens against ("Too big: expected number to be <=200000").
const maxUpstreamTokens = 200000

var retryAfterRe = regexp.MustCompile(`Retry after (\d+)s`)

func upstreamRateLimitRetryAfter(msg string) string {
	if !strings.Contains(msg, "Rate limit exceeded") {
		return ""
	}
	if m := retryAfterRe.FindStringSubmatch(msg); m != nil {
		return m[1]
	}
	return "60"
}

func upstreamQuotaExceeded(msg string) bool {
	return strings.Contains(msg, "exceeded your current quota")
}

// upstreamThrottleType classifies an upstream error message into OpenAI-style
// error semantics; retryAfter is non-empty only for the transient rate limit.
func upstreamThrottleType(msg string) (errType, retryAfter string) {
	switch {
	case upstreamQuotaExceeded(msg):
		return "insufficient_quota", ""
	case upstreamRateLimitRetryAfter(msg) != "":
		return "rate_limit_error", upstreamRateLimitRetryAfter(msg)
	}
	return "api_error", ""
}

// writeUpstreamHTTPFailure consumes a non-200 upstream body and writes the
// OpenAI error envelope. The caller still owns closing the body and still
// decides that the status was not 200.
//
// The raw body is used only to classify throttle versus a generic failure.
// It is not logged and not copied into the client message. The read is
// bounded and still covered by the idle wrapper the caller installed.
func (p *Proxy) writeUpstreamHTTPFailure(w http.ResponseWriter, ccResp *http.Response) {
	raw := readUpstreamErrorBody(ccResp.Body)
	status, errType := http.StatusBadGateway, "api_error"
	var message string
	switch throttleType, retryAfter := upstreamThrottleType(raw); throttleType {
	case "rate_limit_error":
		status, errType = http.StatusTooManyRequests, throttleType
		message = publicThrottleMessage(throttleType)
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
	case "insufficient_quota":
		status, errType = http.StatusTooManyRequests, throttleType
		message = publicThrottleMessage(throttleType)
	default:
		if ccResp.StatusCode >= http.StatusBadRequest && ccResp.StatusCode < http.StatusInternalServerError {
			status = ccResp.StatusCode
		}
		message = publicUpstreamMessage(status)
	}
	log.Printf("[ERROR] Upstream returned %d (%s)", ccResp.StatusCode, errType)
	p.writeOpenAIError(w, status, message, errType)
}

func (p *Proxy) writeOpenAIError(w http.ResponseWriter, status int, message, errType string) {
	p.writeOpenAIErrorParam(w, status, message, errType, nil)
}

func (p *Proxy) writeOpenAIErrorParam(w http.ResponseWriter, status int, message, errType string, param any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.OpenAIErrorResponse{Error: api.OpenAIError{
		Message: message,
		Type:    errType,
		Param:   param,
		Code:    nil,
	}})
}

// Proxy struct
type Proxy struct {
	APIKey       string
	AuthKeys     map[string]bool
	BaseURL      string
	Client       *http.Client
	Debug        bool
	SessionStore *ResponseSessionStore
	// readIdle is the post-header silence budget. Tests set a short value.
	// Zero uses upstreamReadIdle. Negative disables the idle wrapper.
	readIdle time.Duration
}

func newUpstreamClient() *http.Client {
	return &http.Client{
		// Timeout intentionally unset: a long but active generation must not
		// die because the first byte was more than 300s ago.
		Transport: &http.Transport{
			DialContext: (&net.Dialer{
				Timeout: upstreamDialTimeout,
			}).DialContext,
			TLSHandshakeTimeout:   upstreamTLSHandshake,
			ResponseHeaderTimeout: upstreamHeaderTimeout,
			IdleConnTimeout:       upstreamIdleConnTimeout,
			ExpectContinueTimeout: upstreamContinueTimeout,
		},
	}
}

// NewProxy creates a new proxy instance
func NewProxy(apiKey string) *Proxy {
	return &Proxy{
		APIKey:       apiKey,
		BaseURL:      defaultBaseURL,
		Client:       newUpstreamClient(),
		SessionStore: NewResponseSessionStore(),
	}
}

func (p *Proxy) readIdleBudget() time.Duration {
	if p.readIdle < 0 {
		return 0
	}
	if p.readIdle == 0 {
		return upstreamReadIdle
	}
	return p.readIdle
}

// wrapUpstreamBody applies the read-idle budget. A non-positive budget leaves
// the body unchanged (tests that drive a reader directly).
func (p *Proxy) wrapUpstreamBody(body io.ReadCloser) io.ReadCloser {
	idle := p.readIdleBudget()
	if idle <= 0 || body == nil {
		return body
	}
	return newIdleReader(body, idle)
}

// BuildRequest builds the CommandCode request body
func (p *Proxy) BuildRequest(openAIReq api.OpenAIChatRequest) (api.CCRequestBody, error) {
	model := MapModel(openAIReq.Model)
	system, msgs := ExtractSystem(openAIReq.Messages)
	ccMessages := ConvertMessages(msgs)

	var temperature *float64
	maxTokens := 64000
	if openAIReq.Temperature != nil {
		temperature = openAIReq.Temperature
	}
	if openAIReq.MaxTokens != nil {
		maxTokens = *openAIReq.MaxTokens
	}
	if openAIReq.MaxCompletionTokens != nil {
		maxTokens = *openAIReq.MaxCompletionTokens
	}
	if maxTokens < 1 {
		maxTokens = 64000
	}
	if maxTokens > maxUpstreamTokens {
		maxTokens = maxUpstreamTokens
	}

	tools := ConvertTools(openAIReq.Tools)

	ccBody := api.CCRequestBody{
		Config: api.CCConfig{
			WorkingDir:    ".",
			Date:          time.Now().Format("2006-01-02"),
			Environment:   "cli",
			Structure:     []string{},
			IsGitRepo:     false,
			CurrentBranch: "",
			MainBranch:    "main",
			GitStatus:     "",
			RecentCommits: []string{},
		},
		Memory: "",
		Taste:  "",
		Skills: "",
		Params: api.CCChatParams{
			Model:       model,
			Messages:    ccMessages,
			Tools:       tools,
			System:      system,
			MaxTokens:   maxTokens,
			Temperature: temperature,
			Stream:      true,
		},
		ThreadID: uuid.New().String(),
	}

	if openAIReq.ReasoningEffort != nil {
		effort := strings.ToLower(strings.TrimSpace(*openAIReq.ReasoningEffort))
		if effort == "none" || effort == "off" || effort == "disabled" {
			enabled := false
			ccBody.Params.EnableThinking = &enabled
		} else {
			ccBody.Params.ReasoningEffort = &effort
		}
	}
	if openAIReq.Thinking != nil {
		if thinkingMap := *openAIReq.Thinking; thinkingMap != nil {
			if t, ok := thinkingMap["type"].(string); ok {
				switch strings.ToLower(strings.TrimSpace(t)) {
				case "enabled":
					enabled := true
					ccBody.Params.EnableThinking = &enabled
				case "disabled", "none", "off":
					enabled := false
					ccBody.Params.EnableThinking = &enabled
					ccBody.Params.ReasoningEffort = nil
				}
			}
		}
	}

	return ccBody, nil
}

// CreateUpstreamRequest creates a new HTTP request to the CommandCode API
func (p *Proxy) CreateUpstreamRequest(ctx context.Context, ccBody api.CCRequestBody, apiKey string) (*http.Request, error) {
	reqJSON, err := json.Marshal(ccBody)
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %w", err)
	}

	ccReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		p.BaseURL+"/v1/generate", bytes.NewReader(reqJSON))
	if err != nil {
		return nil, fmt.Errorf("failed to create upstream request: %w", err)
	}

	ccReq.Header.Set("Content-Type", "application/json")
	ccReq.Header.Set("Authorization", "Bearer "+apiKey)
	ccReq.Header.Set("x-command-code-version", version.GetCommandCodeVersion())
	ccReq.Header.Set("x-cli-environment", "production")
	ccReq.Header.Set("User-Agent", "cli")
	ccReq.Header.Set("x-cli-surface", "cli")
	ccReq.Header.Set("x-project-slug", "command-code-proxy")
	ccReq.Header.Set("x-taste-learning", "false")
	ccReq.Header.Set("x-session-id", ccBody.ThreadID)
	ccReq.Header.Set("Accept", "text/event-stream")

	return ccReq, nil
}

// CallUpstream makes the request to CommandCode API
func (p *Proxy) CallUpstream(req *http.Request) (*http.Response, error) {
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("upstream error: %w", err)
	}
	return resp, nil
}

// CallUpstreamWithRetry calls the CommandCode API with automatic retries on
// transient 5xx errors (up to 3 attempts). Retries happen only before the
// response body is parsed or forwarded. A truncated stream, a read-idle
// timeout, or any byte already sent to the client must not be replayed:
// a second generation can duplicate a tool call.
func (p *Proxy) CallUpstreamWithRetry(ctx context.Context, ccBody api.CCRequestBody, apiKey string) (*http.Response, error) {
	const maxAttempts = 3
	var ccResp *http.Response
	var callErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		attemptReq, err := p.CreateUpstreamRequest(ctx, ccBody, apiKey)
		if err != nil {
			return nil, fmt.Errorf("failed to create upstream request: %w", err)
		}
		if attempt > 0 {
			select {
			case <-ctx.Done():
				if ccResp != nil {
					_ = ccResp.Body.Close()
				}
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		ccResp, callErr = p.CallUpstream(attemptReq)
		if callErr == nil && ccResp.StatusCode >= 500 && attempt < maxAttempts-1 {
			log.Printf("[WARN] Upstream returned %d, retrying attempt %d/%d", ccResp.StatusCode, attempt+1, maxAttempts)
			_ = ccResp.Body.Close()
			continue
		}
		break
	}
	return ccResp, callErr
}

// HandleChatCompletions handles the /v1/chat/completions endpoint
func (p *Proxy) HandleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		p.writeOpenAIError(w, http.StatusMethodNotAllowed, "Method not allowed", "invalid_request_error")
		return
	}

	_, apiKey, ok := p.requireGenerationAuth(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		p.writeOpenAIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Failed to read body (limit %d MB).", maxBodyBytes>>20), "invalid_request_error")
		return
	}

	var openAIReq api.OpenAIChatRequest
	if err := json.Unmarshal(body, &openAIReq); err != nil {
		p.writeOpenAIError(w, http.StatusBadRequest, "Invalid JSON.", "invalid_request_error")
		return
	}

	if len(openAIReq.Messages) == 0 {
		p.writeOpenAIError(w, http.StatusBadRequest, "messages array is required", "invalid_request_error")
		return
	}
	if err := validateChatParams(openAIReq); err != nil {
		if pe, ok := err.(*paramError); ok {
			p.writeOpenAIErrorParam(w, http.StatusBadRequest, pe.Message, "invalid_request_error", pe.Name)
			return
		}
		p.writeOpenAIError(w, http.StatusBadRequest, clientSafeMessage(err.Error()), "invalid_request_error")
		return
	}

	log.Printf("[REQ] model=%s messages=%d bytes=%d stream=%v", MapModel(openAIReq.Model), len(openAIReq.Messages), len(body), openAIReq.Stream)
	clearRequestReadDeadline(w)

	// Build CommandCode request
	ccBody, err := p.BuildRequest(openAIReq)
	if err != nil {
		p.writeOpenAIError(w, http.StatusInternalServerError, "Failed to build request", "server_error")
		return
	}

	// Call upstream with retries for transient 5xx errors.
	ccResp, err := p.CallUpstreamWithRetry(r.Context(), ccBody, apiKey)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		log.Printf("[ERROR] Upstream request failed")
		p.writeOpenAIError(w, http.StatusBadGateway, publicUpstreamMessage(http.StatusBadGateway), "api_error")
		return
	}
	defer func() { _ = ccResp.Body.Close() }()
	ccResp.Body = p.wrapUpstreamBody(ccResp.Body)

	if ccResp.StatusCode != http.StatusOK {
		p.writeUpstreamHTTPFailure(w, ccResp)
		return
	}

	var firstBuf bytes.Buffer
	if _, perr := io.CopyN(&firstBuf, ccResp.Body, 1); perr != nil || firstBuf.Len() == 0 {
		log.Printf("[ERROR] Upstream returned HTTP %d with an empty body (%d messages)", ccResp.StatusCode, len(openAIReq.Messages))
		p.writeOpenAIError(w, http.StatusBadGateway, "Upstream returned an empty response. The conversation context most likely exceeds the model limit — compact or reduce the message history and retry.", "api_error")
		return
	}
	ccResp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(&firstBuf, ccResp.Body), ccResp.Body}

	requestID := "chatcmpl-" + uuid.New().String()[:29]
	created := time.Now().Unix()
	if sid, ok := r.Context().Value(responsesSessionIDKey{}).(string); ok && sid != "" {
		requestID = sid
	}

	if openAIReq.Stream {
		p.streamResponse(w, r, ccResp, requestID, ccBody.Params.Model, created, openAIReq.StreamOptions)
	} else {
		p.nonStreamResponse(w, r, ccResp, requestID, ccBody.Params.Model, created, openAIReq.StreamOptions)
	}
}

// nextStreamLine reads one upstream NDJSON line without a length cap.
// bufio.Scanner aborts the entire stream with ErrTooLong once a single event
// exceeds its max token size (even at 1MB), and upstream legitimately sends
// such lines — e.g. a tool-call event whose input carries a whole large file.
// A final line lacking its trailing newline is still delivered before EOF.
func nextStreamLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if line != "" {
		return strings.TrimRight(line, "\r\n"), nil
	}
	return "", err
}

// StreamResponse handles streaming response from CommandCode to OpenAI SSE
func (p *Proxy) StreamResponse(w http.ResponseWriter, r *http.Request, ccResp *http.Response, requestID, model string, created int64) {
	p.streamResponse(w, r, ccResp, requestID, model, created, nil)
}

func (p *Proxy) streamResponse(w http.ResponseWriter, r *http.Request, ccResp *http.Response, requestID, model string, created int64, streamInclude any) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		p.writeOpenAIError(w, http.StatusInternalServerError, "Streaming not supported", "server_error")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	reader := bufio.NewReader(ccResp.Body)
	sentRole := false
	finishSent := false
	errorSent := false
	var st streamState
	toolCallIndex := 0
	toolCallIndexes := map[string]int{}
	thinkExt := &thinkExtractor{}

	for {
		event, err := p.nextCCStreamEvent(r.Context(), reader)
		if err != nil {
			st.readErr = err
			if errors.Is(err, context.Canceled) {
				st.canceled = true
			}
			break
		}
		visPreview, rsnPreview := "", ""
		if event.Type == "text-delta" {
			visPreview, rsnPreview = thinkExt.splitStreamChunk(event.Text)
		}
		st.observeLine(event, firstNonEmpty(visPreview, event.Text), firstNonEmpty(rsnPreview, eventReasoning(event)))

		switch event.Type {
		case "text-delta":
			vis, rsn := visPreview, rsnPreview
			if rsn != "" {
				delta := api.OpenAIDelta{ReasoningContent: &rsn}
				if !sentRole {
					delta.Role = "assistant"
					sentRole = true
				}
				p.WriteSSE(w, flusher, api.OpenAIChatResponse{
					ID:      requestID,
					Object:  "chat.completion.chunk",
					Created: created,
					Model:   model,
					Choices: []api.OpenAIChoice{{Index: 0, Delta: &delta}},
				})
			}
			if vis != "" {
				delta := api.OpenAIDelta{Content: vis}
				if !sentRole {
					delta.Role = "assistant"
					sentRole = true
				}
				p.WriteSSE(w, flusher, api.OpenAIChatResponse{
					ID:      requestID,
					Object:  "chat.completion.chunk",
					Created: created,
					Model:   model,
					Choices: []api.OpenAIChoice{{Index: 0, Delta: &delta}},
				})
			}

		case "reasoning-delta", "thinking-delta":
			rc := event.Text
			if rc == "" {
				rc = event.Delta
			}
			if rc != "" {
				delta := api.OpenAIDelta{ReasoningContent: &rc}
				if !sentRole {
					delta.Role = "assistant"
					sentRole = true
				}
				p.WriteSSE(w, flusher, api.OpenAIChatResponse{
					ID:      requestID,
					Object:  "chat.completion.chunk",
					Created: created,
					Model:   model,
					Choices: []api.OpenAIChoice{{Index: 0, Delta: &delta}},
				})
			}

		case "tool-use":
			toolCalls := []api.OpenAIDeltaToolCall{{
				Index:    toolCallIndex,
				ID:       event.ToolCallID,
				Type:     "function",
				Function: &api.OpenAIDeltaFunction{Name: event.ToolName},
			}}
			delta := api.OpenAIDelta{ToolCalls: toolCalls}
			if !sentRole {
				delta.Role = "assistant"
				sentRole = true
			}
			p.WriteSSE(w, flusher, api.OpenAIChatResponse{
				ID:      requestID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []api.OpenAIChoice{{Index: 0, Delta: &delta}},
			})
			if event.ToolCallID != "" {
				toolCallIndexes[event.ToolCallID] = toolCallIndex
			}
			toolCallIndex++

		case "tool-delta":
			toolCalls := []api.OpenAIDeltaToolCall{{
				Index:    toolCallIndex - 1,
				Function: &api.OpenAIDeltaFunction{Arguments: event.Text},
			}}
			p.WriteSSE(w, flusher, api.OpenAIChatResponse{
				ID:      requestID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []api.OpenAIChoice{{Index: 0, Delta: &api.OpenAIDelta{ToolCalls: toolCalls}}},
			})

		case "tool-input-start":
			if _, ok := toolCallIndexes[event.ID]; !ok {
				toolCallIndexes[event.ID] = toolCallIndex
				toolCallIndex++
			}
			delta := api.OpenAIDelta{ToolCalls: []api.OpenAIDeltaToolCall{{
				Index: toolCallIndexes[event.ID],
				ID:    event.ID,
				Type:  "function",
				Function: &api.OpenAIDeltaFunction{
					Name: event.ToolName,
				},
			}}}
			if !sentRole {
				delta.Role = "assistant"
				sentRole = true
			}
			p.WriteSSE(w, flusher, api.OpenAIChatResponse{
				ID:      requestID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []api.OpenAIChoice{{Index: 0, Delta: &delta}},
			})

		case "tool-input-delta":
			idx, ok := toolCallIndexes[event.ID]
			if !ok {
				idx = toolCallIndex
				toolCallIndexes[event.ID] = idx
				toolCallIndex++
			}
			p.WriteSSE(w, flusher, api.OpenAIChatResponse{
				ID:      requestID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []api.OpenAIChoice{{Index: 0, Delta: &api.OpenAIDelta{ToolCalls: []api.OpenAIDeltaToolCall{{
					Index:    idx,
					Function: &api.OpenAIDeltaFunction{Arguments: event.Delta},
				}}}}},
			})

		case "tool-call":
			if event.ToolCallID != "" {
				if _, alreadyStreamed := toolCallIndexes[event.ToolCallID]; alreadyStreamed {
					continue
				}
			}
			idx := toolCallIndex
			toolCallIndexes[event.ToolCallID] = idx
			toolCallIndex++
			args := ""
			if event.Input != nil {
				if data, err := json.Marshal(event.Input); err == nil {
					args = string(data)
				}
			}
			delta := api.OpenAIDelta{ToolCalls: []api.OpenAIDeltaToolCall{{
				Index: idx,
				ID:    event.ToolCallID,
				Type:  "function",
				Function: &api.OpenAIDeltaFunction{
					Name:      event.ToolName,
					Arguments: args,
				},
			}}}
			if !sentRole {
				delta.Role = "assistant"
				sentRole = true
			}
			p.WriteSSE(w, flusher, api.OpenAIChatResponse{
				ID:      requestID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []api.OpenAIChoice{{Index: 0, Delta: &delta}},
			})

		case "finish":
			kind := st.classify()
			reason, ok := chatFinishReason(kind)
			if !ok {
				// Unknown or non-completion finish. Leave finishSent false so
				// the tail emits an explicit error instead of a fake stop.
				continue
			}
			var usage *api.OpenAIUsage
			if u, ok := usageFromEvent(event); ok {
				usage = openAIUsageFrom(u)
			}
			resp := api.OpenAIChatResponse{
				ID:      requestID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []api.OpenAIChoice{{
					Index:        0,
					Delta:        &api.OpenAIDelta{},
					FinishReason: &reason,
				}},
			}
			if includeUsage(streamInclude) {
				resp.Usage = usage
			}
			p.WriteSSE(w, flusher, resp)
			_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			finishSent = true

		case "error":
			raw := ""
			if event.Error != nil {
				raw = event.Error.Message
			}
			errType, _ := upstreamThrottleType(raw)
			log.Printf("[ERROR] Upstream stream error (%s)", errType)
			frame, _ := json.Marshal(map[string]any{
				"error": map[string]any{"message": publicThrottleMessage(errType), "type": errType},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
			flusher.Flush()
			errorSent = true
		}
	}

	if finishSent {
		return
	}
	if st.canceled || errors.Is(st.readErr, context.Canceled) {
		// The client is gone. Do not invent a successful stop, and do not
		// write a terminal the peer will not read.
		return
	}
	kind := st.classify()
	if reason, ok := chatFinishReason(kind); ok && !errorSent {
		p.WriteSSE(w, flusher, api.OpenAIChatResponse{
			ID:      requestID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []api.OpenAIChoice{{
				Index:        0,
				Delta:        &api.OpenAIDelta{},
				FinishReason: &reason,
			}},
		})
	} else if !errorSent {
		msg := truncatedStreamMessage(kind)
		frame, _ := json.Marshal(map[string]any{
			"error": map[string]any{"message": msg, "type": "server_error"},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
		flusher.Flush()
	}
	// [DONE] is the Chat SSE delimiter, including after an explicit error.
	// It does not mean the generation succeeded.
	_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// WriteSSE writes a Server-Sent Event
func (p *Proxy) WriteSSE(w io.Writer, flusher http.Flusher, resp api.OpenAIChatResponse) {
	data, _ := json.Marshal(resp)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

// NonStreamResponse handles non-streaming response
func (p *Proxy) NonStreamResponse(w http.ResponseWriter, r *http.Request, ccResp *http.Response, requestID, model string, created int64) {
	p.nonStreamResponse(w, r, ccResp, requestID, model, created, nil)
}

func (p *Proxy) nonStreamResponse(w http.ResponseWriter, r *http.Request, ccResp *http.Response, requestID, model string, created int64, streamInclude any) {
	reader := bufio.NewReader(ccResp.Body)

	var content strings.Builder
	var reasoningContent strings.Builder
	var captured tokenUsage
	var hasToolCalls bool
	var toolCalls []api.ToolCall
	var upstreamErrMsg string
	var st streamState
	toolCallByID := map[string]int{}
	toolInputBuffers := map[string]*strings.Builder{}

	for {
		event, err := p.nextCCStreamEvent(r.Context(), reader)
		if err != nil {
			st.readErr = err
			if errors.Is(err, context.Canceled) {
				st.canceled = true
			}
			break
		}
		st.observeLine(event, event.Text, eventReasoning(event))

		switch event.Type {
		case "text-delta":
			content.WriteString(event.Text)
		case "reasoning-delta", "thinking-delta":
			rc := event.Text
			if rc == "" {
				rc = event.Delta
			}
			reasoningContent.WriteString(rc)
		case "tool-use":
			hasToolCalls = true
			toolCallByID[event.ToolCallID] = len(toolCalls)
			toolCalls = append(toolCalls, api.ToolCall{
				ID:   event.ToolCallID,
				Type: "function",
				Function: api.FunctionCall{
					Name:      event.ToolName,
					Arguments: "",
				},
			})
		case "tool-delta":
			if len(toolCalls) > 0 {
				toolCalls[len(toolCalls)-1].Function.Arguments += event.Text
			}
		case "tool-input-start":
			hasToolCalls = true
			toolCallByID[event.ID] = len(toolCalls)
			toolInputBuffers[event.ID] = &strings.Builder{}
			toolCalls = append(toolCalls, api.ToolCall{
				ID:   event.ID,
				Type: "function",
				Function: api.FunctionCall{
					Name:      event.ToolName,
					Arguments: "",
				},
			})
		case "tool-input-delta":
			if b := toolInputBuffers[event.ID]; b != nil {
				b.WriteString(event.Delta)
			}
			if idx, ok := toolCallByID[event.ID]; ok {
				toolCalls[idx].Function.Arguments += event.Delta
			}
		case "tool-call":
			hasToolCalls = true
			args := ""
			if event.Input != nil {
				if data, err := json.Marshal(event.Input); err == nil {
					args = string(data)
				}
			}
			if idx, ok := toolCallByID[event.ToolCallID]; ok {
				toolCalls[idx].Function.Name = event.ToolName
				if args != "" {
					toolCalls[idx].Function.Arguments = args
				}
			} else {
				toolCallByID[event.ToolCallID] = len(toolCalls)
				toolCalls = append(toolCalls, api.ToolCall{
					ID:   event.ToolCallID,
					Type: "function",
					Function: api.FunctionCall{
						Name:      event.ToolName,
						Arguments: args,
					},
				})
			}
		case "finish":
			if u, ok := usageFromEvent(event); ok {
				captured = u
			}
		case "error":
			if upstreamErrMsg == "" {
				if event.Error != nil && event.Error.Message != "" {
					upstreamErrMsg = event.Error.Message
				}
			}
			errType, _ := upstreamThrottleType(upstreamErrMsg)
			log.Printf("[ERROR] Upstream stream error (%s)", errType)
		}
	}

	if p.writeNonStreamFailure(w, &st, upstreamErrMsg) {
		return
	}
	kind := st.classify()

	finalContent := content.String()
	finalReasoning := reasoningContent.String()
	if strings.Contains(finalContent, "<think>") {
		vis, rsn := splitFullText(finalContent)
		finalContent = vis
		if finalReasoning != "" && rsn != "" {
			finalReasoning = finalReasoning + "\n" + rsn
		} else if rsn != "" {
			finalReasoning = rsn
		}
	}

	msg := &api.OpenAIMessage{
		Role:    "assistant",
		Content: finalContent,
	}
	if finalReasoning != "" {
		msg.ReasoningContent = &finalReasoning
	}
	finishReason := "stop"
	if reason, ok := chatFinishReason(kind); ok {
		finishReason = reason
	}
	if kind == kindRefusal {
		refusal := finalContent
		if refusal == "" {
			refusal = "refused"
		}
		msg.Refusal = refusal
		if finalContent == "" {
			msg.Content = nil
		}
	}
	if hasToolCalls && kind == kindToolCalls {
		msg.Content = nil
		msg.ToolCalls = toolCalls
	}

	var usage *api.OpenAIUsage
	if st.sawUsage && includeUsage(streamInclude) {
		usage = openAIUsageFrom(captured)
	}

	response := api.OpenAIChatResponse{
		ID:      requestID,
		Object:  "chat.completion",
		Created: created,
		Model:   model,
		Choices: []api.OpenAIChoice{{
			Index:        0,
			Message:      msg,
			FinishReason: &finishReason,
		}},
		Usage: usage,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)

	if sid, ok := r.Context().Value(responsesSessionIDKey{}).(string); ok && sid != "" && p.SessionStore != nil {
		if history, ok := r.Context().Value(responsesHistoryKey{}).([]api.OpenAIMessage); ok {
			owner, _ := r.Context().Value(responsesOwnerKey{}).(string)
			stored := append(append([]api.OpenAIMessage{}, history...), *msg)
			p.SessionStore.Insert(sid, stored, owner)
		}
	}
}

type responsesSessionIDKey struct{}
type responsesHistoryKey struct{}
type responsesOwnerKey struct{}

func (p *Proxy) HandleResponses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		p.writeOpenAIError(w, http.StatusMethodNotAllowed, "Method not allowed", "invalid_request_error")
		return
	}

	clientKey, apiKey, ok := p.requireGenerationAuth(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		p.writeOpenAIError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Failed to read body (limit %d MB).", maxBodyBytes>>20), "invalid_request_error")
		return
	}

	var responsesReq api.OpenAIResponsesRequest
	if err := json.Unmarshal(body, &responsesReq); err != nil {
		p.writeOpenAIError(w, http.StatusBadRequest, "Invalid JSON.", "invalid_request_error")
		return
	}

	chatReq := responsesToChatRequest(responsesReq)
	owner := callerID(clientKey)
	if responsesReq.PreviousResponseID != nil && strings.TrimSpace(*responsesReq.PreviousResponseID) != "" && p.SessionStore != nil {
		prev, found := p.SessionStore.Get(strings.TrimSpace(*responsesReq.PreviousResponseID), owner)
		if !found {
			// Missing and cross-caller lookups look the same. Do not say
			// which one happened. An omitted or blank id is not a lookup.
			p.writeOpenAIError(w, http.StatusBadRequest, "Previous response not found.", "invalid_request_error")
			return
		}
		chatReq.Messages = append(append([]api.OpenAIMessage{}, prev...), chatReq.Messages...)
	}

	if len(chatReq.Messages) == 0 {
		p.writeOpenAIError(w, http.StatusBadRequest, "input or messages is required", "invalid_request_error")
		return
	}
	if err := validateResponsesParams(responsesReq); err != nil {
		if pe, ok := err.(*paramError); ok {
			p.writeOpenAIErrorParam(w, http.StatusBadRequest, pe.Message, "invalid_request_error", pe.Name)
			return
		}
		p.writeOpenAIError(w, http.StatusBadRequest, clientSafeMessage(err.Error()), "invalid_request_error")
		return
	}

	log.Printf("[REQ responses] model=%s messages=%d bytes=%d stream=%v", MapModel(chatReq.Model), len(chatReq.Messages), len(body), chatReq.Stream)
	clearRequestReadDeadline(w)

	// Build CommandCode request
	ccBody, err := p.BuildRequest(chatReq)
	if err != nil {
		p.writeOpenAIError(w, http.StatusInternalServerError, "Failed to build request", "server_error")
		return
	}

	// Call upstream with retries for transient 5xx errors.
	ccResp, err := p.CallUpstreamWithRetry(r.Context(), ccBody, apiKey)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		log.Printf("[ERROR] Upstream request failed")
		p.writeOpenAIError(w, http.StatusBadGateway, publicUpstreamMessage(http.StatusBadGateway), "api_error")
		return
	}
	defer func() { _ = ccResp.Body.Close() }()
	ccResp.Body = p.wrapUpstreamBody(ccResp.Body)

	if ccResp.StatusCode != http.StatusOK {
		p.writeUpstreamHTTPFailure(w, ccResp)
		return
	}

	var firstBuf bytes.Buffer
	if _, perr := io.CopyN(&firstBuf, ccResp.Body, 1); perr != nil || firstBuf.Len() == 0 {
		log.Printf("[ERROR] Upstream returned HTTP %d with an empty body (%d messages)", ccResp.StatusCode, len(chatReq.Messages))
		p.writeOpenAIError(w, http.StatusBadGateway, "Upstream returned an empty response. The conversation context most likely exceeds the model limit — compact or reduce the message history and retry.", "api_error")
		return
	}
	ccResp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(&firstBuf, ccResp.Body), ccResp.Body}

	responseID := "resp-" + uuid.New().String()[:28]
	createdAt := time.Now().Unix()

	ctx := context.WithValue(r.Context(), responsesSessionIDKey{}, responseID)
	ctx = context.WithValue(ctx, responsesHistoryKey{}, chatReq.Messages)
	ctx = context.WithValue(ctx, responsesOwnerKey{}, owner)
	r = r.WithContext(ctx)

	if chatReq.Stream {
		p.StreamResponsesResponse(w, r, ccResp, responseID, ccBody.Params.Model, createdAt)
	} else {
		p.NonStreamResponsesResponse(w, r, ccResp, responseID, ccBody.Params.Model, createdAt)
	}
}

func responsesToChatRequest(req api.OpenAIResponsesRequest) api.OpenAIChatRequest {
	messages := responsesInputToMessages(req.Input)
	if req.Instructions != nil {
		messages = append([]api.OpenAIMessage{{Role: "system", Content: req.Instructions}}, messages...)
	}

	maxTokens := req.MaxCompletionTokens
	if maxTokens == nil {
		maxTokens = req.MaxOutputTokens
	}
	if maxTokens == nil {
		maxTokens = req.MaxTokens
	}

	return api.OpenAIChatRequest{
		Model:               req.Model,
		Messages:            messages,
		Temperature:         req.Temperature,
		MaxTokens:           req.MaxTokens,
		MaxCompletionTokens: maxTokens,
		Stream:              req.Stream,
		Tools:               req.Tools,
		ToolChoice:          req.ToolChoice,
		ParallelToolCalls:   req.ParallelToolCalls,
		ResponseFormat:      req.ResponseFormat,
		Stop:                req.Stop,
		TopP:                req.TopP,
		User:                req.User,
		ReasoningEffort:     req.ReasoningEffort,
		Thinking:            req.Thinking,
	}
}

func responsesInputToMessages(input any) []api.OpenAIMessage {
	switch v := input.(type) {
	case nil:
		return nil
	case string:
		return []api.OpenAIMessage{{Role: "user", Content: v}}
	case []any:
		if messages := responseItemsToMessages(v); len(messages) > 0 {
			return messages
		}
		return []api.OpenAIMessage{{Role: "user", Content: v}}
	default:
		return []api.OpenAIMessage{{Role: "user", Content: v}}
	}
}

func responseItemsToMessages(items []any) []api.OpenAIMessage {
	messages := make([]api.OpenAIMessage, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		itemType, _ := m["type"].(string)

		switch itemType {
		case "function_call":
			callID, _ := m["call_id"].(string)
			name, _ := m["name"].(string)
			arguments, _ := m["arguments"].(string)
			// Merge consecutive function_calls into a single assistant message
			if len(messages) > 0 {
				last := messages[len(messages)-1]
				if last.Role == "assistant" && len(last.ToolCalls) > 0 {
					last.ToolCalls = append(last.ToolCalls, api.ToolCall{
						ID:       callID,
						Type:     "function",
						Function: api.FunctionCall{Name: name, Arguments: arguments},
					})
					messages[len(messages)-1] = last
					continue
				}
			}
			messages = append(messages, api.OpenAIMessage{
				Role: "assistant",
				ToolCalls: []api.ToolCall{{
					ID:       callID,
					Type:     "function",
					Function: api.FunctionCall{Name: name, Arguments: arguments},
				}},
			})

		case "function_call_output":
			callID, _ := m["call_id"].(string)
			output := extractResponsesOutputText(m["output"])
			if output == "" {
				output = contentPartToString(m["output"])
			}
			messages = append(messages, api.OpenAIMessage{
				Role:       "tool",
				ToolCallID: callID,
				Content:    output,
			})

		case "message":
			role, _ := m["role"].(string)
			if role == "" {
				role = "user"
			}
			content := m["content"]
			if content == nil {
				content = m["text"]
			}
			if content == nil {
				content = m["input"]
			}
			messages = append(messages, api.OpenAIMessage{Role: role, Content: content})

		default:
			role, _ := m["role"].(string)
			if role == "" {
				role = "user"
			}
			content := m["content"]
			if content == nil {
				content = m["text"]
			}
			if content == nil {
				content = m["input"]
			}
			if role == "assistant" && content == nil {
				toolCalls := m["tool_calls"]
				if toolCalls != nil {
					messages = append(messages, api.OpenAIMessage{Role: role, Content: toolCalls})
					continue
				}
			}
			messages = append(messages, api.OpenAIMessage{Role: role, Content: content})
		}
	}
	return messages
}

func extractResponsesOutputText(output any) string {
	switch v := output.(type) {
	case string:
		return v
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					return text
				}
			}
		}
	case map[string]any:
		if text, ok := v["text"].(string); ok {
			return text
		}
	}
	return ""
}

// HandleModels handles the /v1/models endpoint
func (p *Proxy) HandleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.requireClientAuth(w, r); !ok {
		return
	}
	models := api.OpenAIModelList{
		Object: "list",
		Data:   getCombinedModels(defaultCatalog),
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(models)
}
