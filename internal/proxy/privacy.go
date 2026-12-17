package proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// upstreamErrorBodyLimit is how much of a non-200 upstream body is
	// inspected for throttle classification. The remainder is discarded.
	// The read still sits behind the existing idle wrapper.
	upstreamErrorBodyLimit = 64 << 10

	// sessionByteBudget is a conservative ceiling for retained Responses
	// history, counting text, image payloads, and tool arguments. It is
	// intentionally far below the 32 MB request cap so one caller cannot
	// pin a request-sized conversation in memory for the session TTL.
	sessionByteBudget = 1 << 20

	// maxSessionBytes is the process-wide ceiling across every retained
	// Responses entry. Oldest entries are dropped first.
	maxSessionBytes = 8 << 20

	// clientMessageLimit bounds text copied into an error returned to the
	// caller. Transport and upstream errors never use this path.
	clientMessageLimit = 256
)

// callerID is a non-reversible identifier for the credential the whitelist
// saw. The raw key is not stored. An empty credential (open proxy, no
// client key) shares one bucket so continuation still works for that mode.
func callerID(credential string) string {
	sum := sha256.Sum256([]byte("ccp-caller-v1\x00" + credential))
	return hex.EncodeToString(sum[:])
}

// LoopbackHost reports whether host is a loopback bind. An empty host is
// treated as loopback because the server default is 127.0.0.1. Unparsable
// hosts are not loopback: a public bind must not slip through a typo.
func LoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return true
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// readUpstreamErrorBody reads at most upstreamErrorBodyLimit bytes for
// classification. A bounded body cannot pin memory if the upstream ignores
// the idle budget's close and keeps writing. The idle wrapper still owns
// the silence timeout; this function does not add another.
func readUpstreamErrorBody(body io.Reader) string {
	if body == nil {
		return ""
	}
	limited := io.LimitReader(body, upstreamErrorBodyLimit)
	buf, err := io.ReadAll(limited)
	if err != nil && len(buf) == 0 {
		return ""
	}
	_, _ = io.Copy(io.Discard, body)
	return string(buf)
}

// clientSafeMessage keeps a locally produced validation message and drops
// anything that looks like a transport or internal error. Callers that
// already have a fixed sentence should not use this.
func clientSafeMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" || strings.Contains(msg, "\n") || strings.Contains(msg, "\r") {
		return "Invalid request."
	}
	if utf8.RuneCountInString(msg) > clientMessageLimit {
		return "Invalid request."
	}
	return msg
}

// publicUpstreamMessage is the only upstream failure text a client sees
// when the failure is not a classified throttle. Status and Retry-After
// carry the actionable part.
func publicUpstreamMessage(status int) string {
	switch status {
	case http.StatusTooManyRequests:
		return "Upstream rate limit exceeded."
	case http.StatusGatewayTimeout:
		return "Upstream timed out before producing a response."
	default:
		return "Upstream request failed."
	}
}

// publicThrottleMessage is the client-facing text for a classified
// throttle. It does not include the upstream sentence.
// clearRequestReadDeadline drops the server ReadTimeout once the handler
// has buffered the body. A streaming generation can then outlive that
// budget. The call is a no-op when the writer is not a server response,
// which is the case for httptest.ResponseRecorder.
func clearRequestReadDeadline(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
}

func publicThrottleMessage(errType string) string {
	switch errType {
	case "rate_limit_error":
		return "Upstream rate limit exceeded."
	case "insufficient_quota":
		return "Upstream quota exceeded."
	default:
		return "Upstream request failed."
	}
}
