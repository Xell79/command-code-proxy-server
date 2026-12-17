package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

const sampleCatalogHTML = `
<!DOCTYPE html>
<html>
<body>
<table>
  <tr>
    <td><a href="https://commandcode.ai/models/deepseek-v4-flash"><code>deepseek/deepseek-v4-flash</code></a></td>
  </tr>
  <tr>
    <td><a href="https://commandcode.ai/models/kimi-k3"><code>moonshotai/kimi-k3</code></a></td>
  </tr>
  <tr>
    <td><a href="https://commandcode.ai/models/qwen-3-7-max"><code>Qwen/Qwen3.7-Max</code></a></td>
  </tr>
  <tr>
    <!-- Duplicate to test dedup -->
    <td><a href="https://commandcode.ai/models/kimi-k3"><code>moonshotai/kimi-k3</code></a></td>
  </tr>
</table>
</body>
</html>
`

func TestParseModelIDs(t *testing.T) {
	ids := parseModelIDs(sampleCatalogHTML)
	expected := []string{
		"deepseek/deepseek-v4-flash",
		"moonshotai/kimi-k3",
		"Qwen/Qwen3.7-Max",
	}
	if len(ids) != len(expected) {
		t.Fatalf("got %d IDs, want %d", len(ids), len(expected))
	}
	for i, want := range expected {
		if ids[i] != want {
			t.Errorf("ids[%d] = %q, want %q", i, ids[i], want)
		}
	}
}

func TestModelCatalogResolvePrecedence(t *testing.T) {
	cat := &modelCatalog{}
	if cat.isLoaded() {
		t.Fatal("new catalog should not be loaded")
	}
	if cat.resolve("deepseek-v4-flash") != "" {
		t.Fatal("unloaded catalog must return empty string")
	}

	cat.update([]string{
		"deepseek/deepseek-v4-flash",
		"moonshotai/kimi-k3",
		"Qwen/Qwen3.7-Max",
	})

	if !cat.isLoaded() {
		t.Fatal("catalog should be loaded after update")
	}

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"exact match canonical", "deepseek/deepseek-v4-flash", "deepseek/deepseek-v4-flash"},
		{"exact match case insensitive", "DEEPSEEK/DEEPSEEK-V4-FLASH", "deepseek/deepseek-v4-flash"},
		{"short name after slash", "kimi-k3", "moonshotai/kimi-k3"},
		{"short name case insensitive", "KIMI-K3", "moonshotai/kimi-k3"},
		{"normalized punctuation insensitive", "qwen3.7-max", "Qwen/Qwen3.7-Max"},
		{"normalized punctuation and case", "QWEN-3.7-MAX", "Qwen/Qwen3.7-Max"},
		{"non-existent model", "nonexistent-model", ""},
		{"empty string", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cat.resolve(tt.input)
			if got != tt.want {
				t.Errorf("resolve(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestFetchModelIDsFrom(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "cli" {
			t.Errorf("expected User-Agent: cli, got %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/success":
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, sampleCatalogHTML)
		case "/error":
			w.WriteHeader(http.StatusInternalServerError)
		case "/empty":
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "<html><body>no models here</body></html>")
		}
	}))
	defer ts.Close()

	client := ts.Client()

	// 1. Success
	ids, err := fetchModelIDsFrom(context.Background(), client, ts.URL+"/success")
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if len(ids) != 3 {
		t.Fatalf("expected 3 IDs, got %d", len(ids))
	}

	// 2. HTTP error
	_, err = fetchModelIDsFrom(context.Background(), client, ts.URL+"/error")
	if err == nil {
		t.Fatal("expected error on HTTP 500, got nil")
	}

	// 3. Empty catalog / no models parsed
	_, err = fetchModelIDsFrom(context.Background(), client, ts.URL+"/empty")
	if err == nil {
		t.Fatal("expected error on empty catalog, got nil")
	}
}

func TestFetchModelIDsFromCanceledContext(t *testing.T) {
	started := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := fetchModelIDsFrom(ctx, ts.Client(), ts.URL)
		errCh <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("catalog handler did not start")
	}
	cancel()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected cancellation error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled catalog fetch did not return")
	}
}

func TestModelCatalogConcurrentAccess(t *testing.T) {
	cat := &modelCatalog{}
	cat.update([]string{"deepseek/deepseek-v4-pro", "moonshotai/kimi-k2.5"})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				cat.update([]string{
					"deepseek/deepseek-v4-pro",
					"moonshotai/kimi-k2.5",
					fmt.Sprintf("vendor/model-%d", n),
				})
			} else {
				_ = cat.resolve("deepseek-v4-pro")
				_ = cat.resolve("kimi-k2.5")
				_ = cat.idList()
				_ = cat.openAIModels()
			}
		}(i)
	}
	wg.Wait()
}
