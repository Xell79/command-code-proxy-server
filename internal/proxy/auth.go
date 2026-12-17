package proxy

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// SetAuthKeys configures the whitelist of client keys allowed to use this proxy.
// An empty list disables client authentication (open proxy).
func (p *Proxy) SetAuthKeys(keys []string) {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k != "" {
			m[k] = true
		}
	}
	p.AuthKeys = m
}

// ParseKeyList splits a comma-separated key list.
func ParseKeyList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// clientCredential is the key the whitelist sees.
// Header.Get is canonical-case, so a second Get("X-Api-Key") is the same lookup.
func clientCredential(h http.Header) string {
	return extractClientKey(h.Get("Authorization"), h.Get("x-api-key"))
}

// requireClientAuth writes the existing 401 when CheckAuth denies the request.
// It does not resolve an upstream key and does not check the method.
func (p *Proxy) requireClientAuth(w http.ResponseWriter, r *http.Request) (string, bool) {
	clientKey := clientCredential(r.Header)
	if msg := p.CheckAuth(clientKey); msg != "" {
		p.writeOpenAIError(w, http.StatusUnauthorized, msg, "authentication_error")
		return "", false
	}
	return clientKey, true
}

// requireGenerationAuth is requireClientAuth plus the empty-upstream-key 401.
// Only the generation handlers call it. /v1/models stays auth-only.
func (p *Proxy) requireGenerationAuth(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	clientKey, ok := p.requireClientAuth(w, r)
	if !ok {
		return "", "", false
	}
	apiKey := p.upstreamKey(clientKey)
	if apiKey == "" {
		p.writeOpenAIError(w, http.StatusUnauthorized, "API key required. Set Authorization header or x-api-key.", "authentication_error")
		return "", "", false
	}
	return clientKey, apiKey, true
}

// extractClientKey retrieves the API key from incoming headers.
// It checks "Authorization: Bearer <key>" first, then falls back to
// "x-api-key" or "X-Api-Key" (commonly sent by Anthropic SDKs and AI plugins).
func extractClientKey(header, xApiKey string) string {
	k := bearerKey(header)
	if k != "" {
		return k
	}
	return strings.TrimSpace(xApiKey)
}

func bearerKey(header string) string {
	h := strings.TrimSpace(header)
	if len(h) >= 6 && strings.EqualFold(h[:6], "bearer") {
		return strings.TrimSpace(h[6:])
	}
	return h
}

// CheckAuth validates the client key against the whitelist.
// Returns an error message when access must be denied, "" otherwise.
func (p *Proxy) CheckAuth(clientKey string) string {
	if len(p.AuthKeys) == 0 {
		return ""
	}
	if clientKey == "" {
		return "API key required. Set Authorization header."
	}
	if !constantTimeKeyMatch(clientKey, p.AuthKeys) {
		return "Invalid API key."
	}
	return ""
}

func constantTimeKeyMatch(candidate string, allowed map[string]bool) bool {
	matched := false
	candidateBytes := []byte(candidate)
	for k := range allowed {
		a := []byte(k)
		equal := len(a) == len(candidateBytes) && subtle.ConstantTimeCompare(a, candidateBytes) == 1
		if equal {
			matched = true
		}
	}
	return matched
}

// upstreamKey decides which key authenticates against the CommandCode API.
// A configured server key always wins. With no server key, the client key is
// forwarded only when the proxy is open. A whitelist credential is a local
// access token, not an upstream secret, and must not be sent upstream by
// accident when the operator forgot -api-key.
func (p *Proxy) upstreamKey(clientKey string) string {
	if p.APIKey != "" {
		return p.APIKey
	}
	if len(p.AuthKeys) > 0 {
		return ""
	}
	return clientKey
}
