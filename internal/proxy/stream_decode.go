package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

// nextCCStreamEvent reads, filters, and decodes one upstream NDJSON event.
// Blank lines and malformed JSON are skipped. A non-nil error means the caller
// must stop; it does not mean the line was malformed.
//
// The helper does not observe stream state and does not split think tags.
// Callers keep their own preview and observeLine calls.
func (p *Proxy) nextCCStreamEvent(ctx context.Context, reader *bufio.Reader) (api.CCStreamEvent, error) {
	for {
		if err := ctx.Err(); err != nil {
			return api.CCStreamEvent{}, err
		}

		raw, err := nextStreamLine(reader)
		if err != nil {
			// Transport failures can embed the upstream URL. They are not
			// logged. Callers classify the error without its text.
			return api.CCStreamEvent{}, err
		}
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}

		var event api.CCStreamEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		return event, nil
	}
}
