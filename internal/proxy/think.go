package proxy

import "strings"

type thinkState int

const (
	thinkStateNone thinkState = iota
	thinkStateInThink
	thinkStateDone
)

type thinkExtractor struct {
	state thinkState
}

// splitStreamChunk parses streaming text and separates inline <think>...</think> content.
// It returns (visibleText, reasoningText).
func (te *thinkExtractor) splitStreamChunk(rawText string) (string, string) {
	if rawText == "" {
		return "", ""
	}

	var visible strings.Builder
	var reasoning strings.Builder

	cur := rawText
	for len(cur) > 0 {
		switch te.state {
		case thinkStateNone:
			startIdx := strings.Index(cur, "<think>")
			if startIdx == -1 {
				visible.WriteString(cur)
				cur = ""
			} else {
				visible.WriteString(cur[:startIdx])
				cur = cur[startIdx+len("<think>"):]
				te.state = thinkStateInThink
			}

		case thinkStateInThink:
			endIdx := strings.Index(cur, "</think>")
			if endIdx == -1 {
				reasoning.WriteString(cur)
				cur = ""
			} else {
				reasoning.WriteString(cur[:endIdx])
				cur = cur[endIdx+len("</think>"):]
				te.state = thinkStateDone
			}

		case thinkStateDone:
			// If model opens another <think> block later
			startIdx := strings.Index(cur, "<think>")
			if startIdx == -1 {
				visible.WriteString(cur)
				cur = ""
			} else {
				visible.WriteString(cur[:startIdx])
				cur = cur[startIdx+len("<think>"):]
				te.state = thinkStateInThink
			}
		}
	}

	return visible.String(), reasoning.String()
}

// splitFullText parses a completed non-streaming string and extracts <think> blocks.
func splitFullText(text string) (string, string) {
	if !strings.Contains(text, "<think>") {
		return text, ""
	}

	var visible strings.Builder
	var reasoning strings.Builder

	cur := text
	for {
		startIdx := strings.Index(cur, "<think>")
		if startIdx == -1 {
			visible.WriteString(cur)
			break
		}

		visible.WriteString(cur[:startIdx])
		remainder := cur[startIdx+len("<think>"):]

		endIdx := strings.Index(remainder, "</think>")
		if endIdx == -1 {
			reasoning.WriteString(remainder)
			break
		}

		reasoning.WriteString(remainder[:endIdx])
		cur = remainder[endIdx+len("</think>"):]
	}

	return strings.TrimSpace(visible.String()), strings.TrimSpace(reasoning.String())
}
