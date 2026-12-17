// Package version reports the CommandCode CLI version this proxy sends
// in x-command-code-version.
//
// Resolve() queries the npm registry once at startup bounded by a strict
// timeout and freezes the version for the process lifetime. If the lookup fails
// (offline, timeout, or invalid response), the pinned Baseline is retained.
package version

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"
)

// Baseline is the fallback command-code CLI version advertised to the upstream API.
const Baseline = "1.96.2"

// npmLatestURL is the registry endpoint for the command-code CLI package.
// Variable so unit tests can point resolution at a test server.
var npmLatestURL = "https://registry.npmjs.org/command-code/latest"

// resolveTimeout bounds the startup lookup so server startup is not blocked indefinitely.
const resolveTimeout = 5 * time.Second

var versionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+[-.\dA-Za-z]*$`)

var (
	versionMu sync.RWMutex
	current   = Baseline
	resolved  bool
)

// GetCommandCodeVersion returns the CommandCode CLI version frozen for this process.
// Concurrency-safe and fast for use on every request.
func GetCommandCodeVersion() string {
	versionMu.RLock()
	defer versionMu.RUnlock()
	return current
}

// Resolve queries npm for the latest published CLI version once and freezes the result.
// Called from main() before serving; subsequent calls are no-ops. On failure, Baseline remains in effect.
func Resolve() {
	versionMu.Lock()
	if resolved {
		versionMu.Unlock()
		return
	}
	versionMu.Unlock()

	v := fetchLatestFrom(npmLatestURL)

	versionMu.Lock()
	resolved = true
	if v != "" {
		current = v
	}
	versionMu.Unlock()
}

func fetchLatestFrom(url string) string {
	client := &http.Client{Timeout: resolveTimeout}
	resp, err := client.Get(url)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return ""
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1MB limit
	if err != nil {
		return ""
	}

	var meta struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return ""
	}

	if versionPattern.MatchString(meta.Version) {
		return meta.Version
	}
	return ""
}

// resetForTesting restores package state for unit tests.
func resetForTesting() {
	versionMu.Lock()
	current = Baseline
	resolved = false
	versionMu.Unlock()
}
