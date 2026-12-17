package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
	"github.com/google/uuid"
)

func intPtr(i int) *int {
	return &i
}

// NonStreamResponsesResponse builds and returns a native OpenAI Responses API object.
func (p *Proxy) NonStreamResponsesResponse(w http.ResponseWriter, r *http.Request, ccResp *http.Response, responseID, model string, createdAt int64) {
	reader := bufio.NewReader(ccResp.Body)

	var content strings.Builder
	var captured tokenUsage
	toolCallByID := map[string]int{}
	toolInputBuffers := map[string]*strings.Builder{}
	var outputItems []any
	var upstreamErrMsg string
	var st streamState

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
		case "tool-use":
			toolCallByID[event.ToolCallID] = len(outputItems)
			outputItems = append(outputItems, api.ResponsesOutputFunctionCall{
				Type:      "function_call",
				ID:        "fc_" + event.ToolCallID[:min(20, len(event.ToolCallID))],
				CallID:    event.ToolCallID,
				Status:    "completed",
				Name:      event.ToolName,
				Arguments: "",
			})
		case "tool-delta":
			if len(outputItems) > 0 {
				if fc, ok := outputItems[len(outputItems)-1].(api.ResponsesOutputFunctionCall); ok {
					fc.Arguments += event.Text
					outputItems[len(outputItems)-1] = fc
				}
			}
		case "tool-input-start":
			toolCallByID[event.ID] = len(outputItems)
			toolInputBuffers[event.ID] = &strings.Builder{}
			outputItems = append(outputItems, api.ResponsesOutputFunctionCall{
				Type:      "function_call",
				ID:        "fc_" + event.ID[:min(20, len(event.ID))],
				CallID:    event.ID,
				Status:    "completed",
				Name:      event.ToolName,
				Arguments: "",
			})
		case "tool-input-delta":
			if b := toolInputBuffers[event.ID]; b != nil {
				b.WriteString(event.Delta)
			}
			if idx, ok := toolCallByID[event.ID]; ok && idx < len(outputItems) {
				if fc, ok := outputItems[idx].(api.ResponsesOutputFunctionCall); ok {
					fc.Arguments += event.Delta
					outputItems[idx] = fc
				}
			}
		case "tool-call":
			args := ""
			if event.Input != nil {
				if data, err := json.Marshal(event.Input); err == nil {
					args = string(data)
				}
			}
			if idx, ok := toolCallByID[event.ToolCallID]; ok {
				if fc, ok := outputItems[idx].(api.ResponsesOutputFunctionCall); ok {
					fc.Name = event.ToolName
					if args != "" {
						fc.Arguments = args
					}
					outputItems[idx] = fc
				}
			} else {
				toolCallByID[event.ToolCallID] = len(outputItems)
				outputItems = append(outputItems, api.ResponsesOutputFunctionCall{
					Type:      "function_call",
					ID:        "fc_" + event.ToolCallID[:min(20, len(event.ToolCallID))],
					CallID:    event.ToolCallID,
					Status:    "completed",
					Name:      event.ToolName,
					Arguments: args,
				})
			}
		case "finish":
			if u, ok := usageFromEvent(event); ok {
				captured = u
			}
		case "error":
			if upstreamErrMsg == "" && event.Error != nil {
				upstreamErrMsg = event.Error.Message
			}
			errType, _ := upstreamThrottleType(upstreamErrMsg)
			log.Printf("[ERROR] Upstream stream error (%s)", errType)
		}
	}

	if p.writeNonStreamFailure(w, &st, upstreamErrMsg) {
		return
	}
	kind := st.classify()

	finalText := content.String()
	if strings.Contains(finalText, "<think>") {
		vis, _ := splitFullText(finalText)
		finalText = vis
	}

	if finalText != "" {
		msgID := "msg_" + uuid.New().String()[:24]
		outputItems = append([]any{api.ResponsesOutputMessage{
			Type:   "message",
			ID:     msgID,
			Status: "completed",
			Role:   "assistant",
			Content: []api.ResponsesOutputText{{
				Type:        "output_text",
				Text:        finalText,
				Annotations: []any{},
				Logprobs:    []any{},
			}},
		}}, outputItems...)
	}

	status := "completed"
	var incomplete *api.ResponsesIncompleteDetails
	if kind == kindLength || kind == kindRefusal {
		status = "incomplete"
		if reason, ok := responsesIncompleteReason(kind); ok {
			incomplete = &api.ResponsesIncompleteDetails{Reason: reason}
		}

	}
	var usage *api.ResponsesUsage
	if st.sawUsage {
		usage = responsesUsageFrom(captured)
	}
	resp := api.ResponsesBody{
		ID:                responseID,
		Object:            "response",
		CreatedAt:         createdAt,
		Model:             model,
		Output:            outputItems,
		Usage:             usage,
		Status:            status,
		IncompleteDetails: incomplete,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)

	// Update session store if session context present
	if sid, ok := r.Context().Value(responsesSessionIDKey{}).(string); ok && sid != "" && p.SessionStore != nil {
		if history, ok := r.Context().Value(responsesHistoryKey{}).([]api.OpenAIMessage); ok {
			owner, _ := r.Context().Value(responsesOwnerKey{}).(string)
			var assistantMsg api.OpenAIMessage
			assistantMsg.Role = "assistant"
			if finalText != "" {
				assistantMsg.Content = finalText
			}
			for _, item := range outputItems {
				if fc, ok := item.(api.ResponsesOutputFunctionCall); ok {
					assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, api.ToolCall{
						ID:   fc.CallID,
						Type: "function",
						Function: api.FunctionCall{
							Name:      fc.Name,
							Arguments: fc.Arguments,
						},
					})
				}
			}
			stored := append(append([]api.OpenAIMessage{}, history...), assistantMsg)
			p.SessionStore.Insert(sid, stored, owner)
		}
	}
}

// StreamResponsesResponse handles streaming responses conforming to the OpenAI Responses API SSE protocol.
func (p *Proxy) StreamResponsesResponse(w http.ResponseWriter, r *http.Request, ccResp *http.Response, responseID, model string, createdAt int64) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		p.writeOpenAIError(w, http.StatusInternalServerError, "Streaming not supported", "server_error")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	msgID := "msg_" + uuid.New().String()[:24]
	var content strings.Builder
	var captured tokenUsage
	var outputItems []any
	toolCallByID := map[string]int{}
	toolInputBuffers := map[string]*strings.Builder{}
	textStarted := false
	textItemIndex := -1
	thinkExt := &thinkExtractor{}
	var st streamState
	var hasError bool

	sendSSE := func(eventType string, data any) {
		jsonData, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, jsonData)
		flusher.Flush()
	}

	// 1. response.created
	respPlaceholder := api.ResponsesBody{
		ID:        responseID,
		Object:    "response",
		CreatedAt: createdAt,
		Model:     model,
		Output:    []any{},
		Status:    "in_progress",
	}
	sendSSE("response.created", api.ResponsesStreamEvent{
		Type:     "response.created",
		Response: &respPlaceholder,
	})

	// 2. response.in_progress
	sendSSE("response.in_progress", api.ResponsesStreamEvent{
		Type:     "response.in_progress",
		Response: &respPlaceholder,
	})

	reader := bufio.NewReader(ccResp.Body)

	for {
		event, err := p.nextCCStreamEvent(r.Context(), reader)
		if err != nil {
			st.readErr = err
			if errors.Is(err, context.Canceled) {
				st.canceled = true
			}
			break
		}
		visPreview := ""
		if event.Type == "text-delta" {
			visPreview, _ = thinkExt.splitStreamChunk(event.Text)
		}
		st.observeLine(event, firstNonEmpty(visPreview, event.Text), eventReasoning(event))

		switch event.Type {
		case "text-delta":
			vis := visPreview
			if vis == "" {
				continue
			}
			if !textStarted {
				textItemIndex = len(outputItems)
				textItem := api.ResponsesOutputMessage{
					Type:    "message",
					ID:      msgID,
					Status:  "in_progress",
					Role:    "assistant",
					Content: []api.ResponsesOutputText{},
				}
				outputItems = append(outputItems, textItem)
				sendSSE("response.output_item.added", api.ResponsesStreamEvent{
					Type:        "response.output_item.added",
					OutputIndex: intPtr(textItemIndex),
					Item:        textItem,
				})
				sendSSE("response.content_part.added", api.ResponsesStreamEvent{
					Type:         "response.content_part.added",
					ItemID:       msgID,
					OutputIndex:  intPtr(textItemIndex),
					ContentIndex: intPtr(0),
					Part: api.ResponsesOutputText{
						Type:        "output_text",
						Text:        "",
						Annotations: []any{},
						Logprobs:    []any{},
					},
				})
				textStarted = true
			}
			content.WriteString(vis)
			sendSSE("response.output_text.delta", api.ResponsesStreamEvent{
				Type:         "response.output_text.delta",
				ItemID:       msgID,
				OutputIndex:  intPtr(textItemIndex),
				ContentIndex: intPtr(0),
				Delta:        vis,
			})

		case "tool-use":
			fcID := "fc_" + event.ToolCallID[:min(20, len(event.ToolCallID))]
			outputIdx := len(outputItems)
			toolCallByID[event.ToolCallID] = outputIdx
			fc := api.ResponsesOutputFunctionCall{
				Type:      "function_call",
				ID:        fcID,
				CallID:    event.ToolCallID,
				Status:    "in_progress",
				Name:      event.ToolName,
				Arguments: "",
			}
			outputItems = append(outputItems, fc)
			sendSSE("response.output_item.added", api.ResponsesStreamEvent{
				Type:        "response.output_item.added",
				OutputIndex: intPtr(outputIdx),
				Item:        fc,
			})

		case "tool-delta":
			if len(outputItems) > 0 {
				lastIdx := len(outputItems) - 1
				if fc, ok := outputItems[lastIdx].(api.ResponsesOutputFunctionCall); ok {
					fc.Arguments += event.Text
					outputItems[lastIdx] = fc
					sendSSE("response.function_call_arguments.delta", api.ResponsesStreamEvent{
						Type:        "response.function_call_arguments.delta",
						ItemID:      fc.ID,
						OutputIndex: intPtr(lastIdx),
						Delta:       event.Text,
						Arguments:   event.Text,
					})
				}
			}

		case "tool-input-start":
			fcID := "fc_" + event.ID[:min(20, len(event.ID))]
			outputIdx := len(outputItems)
			toolCallByID[event.ID] = outputIdx
			toolInputBuffers[event.ID] = &strings.Builder{}
			fc := api.ResponsesOutputFunctionCall{
				Type:      "function_call",
				ID:        fcID,
				CallID:    event.ID,
				Status:    "in_progress",
				Name:      event.ToolName,
				Arguments: "",
			}
			outputItems = append(outputItems, fc)
			sendSSE("response.output_item.added", api.ResponsesStreamEvent{
				Type:        "response.output_item.added",
				OutputIndex: intPtr(outputIdx),
				Item:        fc,
			})

		case "tool-input-delta":
			if b := toolInputBuffers[event.ID]; b != nil {
				b.WriteString(event.Delta)
			}
			if idx, ok := toolCallByID[event.ID]; ok && idx < len(outputItems) {
				if fc, ok := outputItems[idx].(api.ResponsesOutputFunctionCall); ok {
					fc.Arguments += event.Delta
					outputItems[idx] = fc
					sendSSE("response.function_call_arguments.delta", api.ResponsesStreamEvent{
						Type:        "response.function_call_arguments.delta",
						ItemID:      fc.ID,
						OutputIndex: intPtr(idx),
						Delta:       event.Delta,
						Arguments:   event.Delta,
					})
				}
			}

		case "tool-call":
			args := ""
			if event.Input != nil {
				if data, err := json.Marshal(event.Input); err == nil {
					args = string(data)
				}
			}
			if idx, ok := toolCallByID[event.ToolCallID]; ok {
				if fc, ok := outputItems[idx].(api.ResponsesOutputFunctionCall); ok {
					fc.Name = event.ToolName
					if args != "" {
						fc.Arguments = args
					}
					fc.Status = "completed"
					outputItems[idx] = fc
				}
			} else {
				fcID := "fc_" + event.ToolCallID[:min(20, len(event.ToolCallID))]
				newIdx := len(outputItems)
				toolCallByID[event.ToolCallID] = newIdx
				fc := api.ResponsesOutputFunctionCall{
					Type:      "function_call",
					ID:        fcID,
					CallID:    event.ToolCallID,
					Status:    "completed",
					Name:      event.ToolName,
					Arguments: args,
				}
				outputItems = append(outputItems, fc)
				sendSSE("response.output_item.added", api.ResponsesStreamEvent{
					Type:        "response.output_item.added",
					OutputIndex: intPtr(newIdx),
					Item:        fc,
				})
			}

		case "finish":
			if u, ok := usageFromEvent(event); ok {
				captured = u
			}
		case "error":
			hasError = true
			raw := ""
			if event.Error != nil {
				raw = event.Error.Message
			}
			errType, _ := upstreamThrottleType(raw)
			log.Printf("[ERROR] Upstream stream error (%s)", errType)
			sendSSE("error", map[string]any{
				"error": map[string]any{"message": publicThrottleMessage(errType), "type": errType},
			})
		}
	}

	if textStarted {
		textDone := api.ResponsesTextDoneEvent{
			Type:         "response.output_text.done",
			ItemID:       msgID,
			OutputIndex:  textItemIndex,
			ContentIndex: 0,
			Text:         content.String(),
			Logprobs:     []any{},
		}
		sendSSE("response.output_text.done", textDone)

		sendSSE("response.content_part.done", api.ResponsesStreamEvent{
			Type:         "response.content_part.done",
			ItemID:       msgID,
			OutputIndex:  intPtr(textItemIndex),
			ContentIndex: intPtr(0),
			Part: api.ResponsesOutputText{
				Type:        "output_text",
				Text:        content.String(),
				Annotations: []any{},
				Logprobs:    []any{},
			},
		})
		sendSSE("response.output_item.done", api.ResponsesStreamEvent{
			Type:        "response.output_item.done",
			OutputIndex: intPtr(textItemIndex),
			Item: api.ResponsesOutputMessage{
				Type:   "message",
				ID:     msgID,
				Status: "completed",
				Role:   "assistant",
				Content: []api.ResponsesOutputText{{
					Type: "output_text",
					Text: content.String(),
				}},
			},
		})
	}

	kind := st.classify()
	if st.canceled || kind == kindClientCancel {
		return
	}
	success := kind.successfulDelivery()

	// Close any in-progress tool call items. A truncated or failed stream must
	// not relabel a partial tool call as completed.
	for i, item := range outputItems {
		if fc, ok := item.(api.ResponsesOutputFunctionCall); ok {
			if fc.Status == "in_progress" {
				if success && kind != kindRefusal {
					fc.Status = "completed"
				} else {
					fc.Status = "incomplete"
				}
				outputItems[i] = fc
			}
			sendSSE("response.function_call_arguments.done", api.ResponsesStreamEvent{
				Type:        "response.function_call_arguments.done",
				ItemID:      fc.ID,
				OutputIndex: intPtr(i),
				Delta:       fc.Arguments,
				Arguments:   fc.Arguments,
			})
			sendSSE("response.output_item.done", api.ResponsesStreamEvent{
				Type:        "response.output_item.done",
				OutputIndex: intPtr(i),
				Item:        outputItems[i],
			})
		}
	}

	status := "completed"
	eventType := "response.completed"
	var incomplete *api.ResponsesIncompleteDetails
	if !success || hasError || kind == kindLength || kind == kindRefusal {
		status = "incomplete"
		eventType = "response.incomplete"
		if reason, ok := responsesIncompleteReason(kind); ok {
			incomplete = &api.ResponsesIncompleteDetails{Reason: reason}
		}
	}
	var usage *api.ResponsesUsage
	if st.sawUsage {
		usage = responsesUsageFrom(captured)
	}

	finalResp := api.ResponsesBody{
		ID:                responseID,
		Object:            "response",
		CreatedAt:         createdAt,
		Model:             model,
		Output:            outputItems,
		Usage:             usage,
		Status:            status,
		IncompleteDetails: incomplete,
	}
	sendSSE(eventType, api.ResponsesStreamEvent{
		Type:     eventType,
		Response: &finalResp,
	})

	if success {
		if sid, ok := r.Context().Value(responsesSessionIDKey{}).(string); ok && sid != "" && p.SessionStore != nil {
			if history, ok := r.Context().Value(responsesHistoryKey{}).([]api.OpenAIMessage); ok {
				owner, _ := r.Context().Value(responsesOwnerKey{}).(string)
				var assistantMsg api.OpenAIMessage
				assistantMsg.Role = "assistant"
				if content.Len() > 0 {
					assistantMsg.Content = content.String()
				}
				for _, item := range outputItems {
					if fc, ok := item.(api.ResponsesOutputFunctionCall); ok {
						assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, api.ToolCall{
							ID:   fc.CallID,
							Type: "function",
							Function: api.FunctionCall{
								Name:      fc.Name,
								Arguments: fc.Arguments,
							},
						})
					}
				}
				stored := append(append([]api.OpenAIMessage{}, history...), assistantMsg)
				p.SessionStore.Insert(sid, stored, owner)
			}
		}
	}
}
