package proxy

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dev2k6/command-code-proxy-server/internal/api"
)

const (
	modelCatalogURL             = "https://commandcode.ai/docs/reference/cli/models"
	modelCatalogRefreshEvery    = 6 * time.Hour
	modelCatalogRetryAfter      = 5 * time.Minute
	modelCatalogMaxResponseSize = 8 << 20 // 8 MB
)

// modelIDRowRegex matches a model-id <code> block inside the models reference page.
// Target links look like https://commandcode.ai/models/<slug> with the canonical ID in <code>.
var modelIDRowRegex = regexp.MustCompile(`<a href="https://commandcode\.ai/models/[^"]+"[^>]*><code>([^<]+)</code></a>`)

var catalogDefaultClient = &http.Client{
	Timeout: 60 * time.Second,
}

// modelCatalog holds the latest model list fetched from CommandCode.
type modelCatalog struct {
	mu      sync.RWMutex
	ids     []string
	byID    map[string]string
	byShort map[string]string
	byNorm  map[string]string
	loaded  bool
}

var defaultCatalog = &modelCatalog{}

// update replaces the catalog contents and rebuilds lookup indexes.
func (c *modelCatalog) update(ids []string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)

	c.ids = sorted
	c.byID = make(map[string]string, len(sorted))
	c.byShort = make(map[string]string, len(sorted))
	c.byNorm = make(map[string]string, len(sorted))

	for _, id := range sorted {
		lower := strings.ToLower(id)
		c.byID[lower] = id

		short := id
		if i := strings.LastIndex(id, "/"); i >= 0 {
			short = id[i+1:]
		}
		ls := strings.ToLower(short)
		if _, ok := c.byShort[ls]; !ok {
			c.byShort[ls] = id
		}
		key := normalizeModelID(short)
		if _, ok := c.byNorm[key]; !ok {
			c.byNorm[key] = id
		}
	}
	c.loaded = true
}

// resolve maps a client model name to a canonical CommandCode model ID using the catalog.
// It supports exact IDs, short names (after "/"), and punctuation-insensitive matches.
// Returns "" if the catalog is not loaded or no match was found.
func (c *modelCatalog) resolve(name string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.loaded {
		return ""
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return ""
	}
	if id, ok := c.byID[key]; ok {
		return id
	}
	if id, ok := c.byShort[key]; ok {
		return id
	}
	if id, ok := c.byNorm[normalizeModelID(key)]; ok {
		return id
	}
	return ""
}

// isLoaded reports whether the catalog has been populated at least once.
func (c *modelCatalog) isLoaded() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.loaded
}

// idList returns a sorted copy of the catalog model IDs.
func (c *modelCatalog) idList() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]string(nil), c.ids...)
}

// openAIModels builds the OpenAI-compatible model list from this catalog instance.
func (c *modelCatalog) openAIModels() []api.OpenAIModel {
	ids := c.idList()
	out := make([]api.OpenAIModel, 0, len(ids))
	for _, id := range ids {
		out = append(out, api.OpenAIModel{
			ID:            id,
			Object:        "model",
			Created:       0,
			OwnedBy:       ownedByFor(id),
			ContextLength: LookupContextLength(id),
		})
	}
	return out
}

// normalizeModelID strips every non-alphanumeric character and lowercases.
func normalizeModelID(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseModelIDs extracts canonical model IDs from the HTML of CommandCode models docs.
func parseModelIDs(html string) []string {
	seen := make(map[string]bool)
	var ids []string
	for _, m := range modelIDRowRegex.FindAllStringSubmatch(html, -1) {
		id := strings.TrimSpace(m[1])
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

// fetchModelIDs fetches the default catalog URL using the default client.
// The context is the refresher's own context, not a request context, so a
// shutdown cancels the GET even when the HTTP client timeout has not fired.
func fetchModelIDs(ctx context.Context) ([]string, error) {
	return fetchModelIDsFrom(ctx, catalogDefaultClient, modelCatalogURL)
}

// fetchModelIDsFrom fetches url with the provided client and parses model IDs.
func fetchModelIDsFrom(ctx context.Context, client *http.Client, url string) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build catalog request: %w", err)
	}
	req.Header.Set("User-Agent", "cli")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch model catalog: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model catalog returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, modelCatalogMaxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("read model catalog: %w", err)
	}

	ids := parseModelIDs(string(body))
	if len(ids) == 0 {
		return nil, fmt.Errorf("no model ids found in catalog")
	}
	return ids, nil
}

// ownedByFor derives an owned_by value from a model ID.
func ownedByFor(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[:i]
	}
	return "commandcode"
}

// StartModelRefresher periodically fetches the CommandCode model catalog in the background.
func (p *Proxy) StartModelRefresher(ctx context.Context) {
	go func() {
		for {
			if ctx.Err() != nil {
				return
			}
			fetchCtx, fetchCancel := context.WithCancel(ctx)
			ids, err := fetchModelIDs(fetchCtx)
			fetchCancel()
			if err != nil {
				log.Printf("[WARN] Model catalog refresh failed")
				select {
				case <-ctx.Done():
					return
				case <-time.After(modelCatalogRetryAfter):
					continue
				}
			} else {
				defaultCatalog.update(ids)
				log.Printf("[INFO] Model catalog updated: %d models", len(ids))
			}

			select {
			case <-ctx.Done():
				return
			case <-time.After(modelCatalogRefreshEvery):
			}
		}
	}()
}
