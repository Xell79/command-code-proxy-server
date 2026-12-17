package version

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBaselineConstant(t *testing.T) {
	if Baseline != "1.96.2" {
		t.Fatalf("expected Baseline 1.96.2, got %q", Baseline)
	}
}

func TestResolveSuccess(t *testing.T) {
	resetForTesting()
	defer resetForTesting()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"version":"1.55.2"}`)
	}))
	defer ts.Close()

	npmLatestURL = ts.URL
	defer func() { npmLatestURL = "https://registry.npmjs.org/command-code/latest" }()

	Resolve()

	if got := GetCommandCodeVersion(); got != "1.55.2" {
		t.Fatalf("expected resolved version 1.55.2, got %q", got)
	}
}

func TestResolveInvalidSemverFallsBack(t *testing.T) {
	resetForTesting()
	defer resetForTesting()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"version":"not-a-valid-semver"}`)
	}))
	defer ts.Close()

	npmLatestURL = ts.URL
	defer func() { npmLatestURL = "https://registry.npmjs.org/command-code/latest" }()

	Resolve()

	if got := GetCommandCodeVersion(); got != Baseline {
		t.Fatalf("expected fallback to Baseline %q, got %q", Baseline, got)
	}
}

func TestResolveMalformedJSONFallsBack(t *testing.T) {
	resetForTesting()
	defer resetForTesting()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{broken json`)
	}))
	defer ts.Close()

	npmLatestURL = ts.URL
	defer func() { npmLatestURL = "https://registry.npmjs.org/command-code/latest" }()

	Resolve()

	if got := GetCommandCodeVersion(); got != Baseline {
		t.Fatalf("expected fallback to Baseline %q, got %q", Baseline, got)
	}
}

func TestResolveHTTPErrorFallsBack(t *testing.T) {
	resetForTesting()
	defer resetForTesting()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	npmLatestURL = ts.URL
	defer func() { npmLatestURL = "https://registry.npmjs.org/command-code/latest" }()

	Resolve()

	if got := GetCommandCodeVersion(); got != Baseline {
		t.Fatalf("expected fallback to Baseline %q, got %q", Baseline, got)
	}
}

func TestResolveIdempotency(t *testing.T) {
	resetForTesting()
	defer resetForTesting()

	var hits int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"version":"1.52.0"}`)
	}))
	defer ts.Close()

	npmLatestURL = ts.URL
	defer func() { npmLatestURL = "https://registry.npmjs.org/command-code/latest" }()

	Resolve()
	Resolve()
	Resolve()

	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("expected exactly 1 hit to npm registry, got %d", got)
	}
	if got := GetCommandCodeVersion(); got != "1.52.0" {
		t.Fatalf("expected version 1.52.0, got %q", got)
	}
}

func TestResolveConcurrentSafety(t *testing.T) {
	resetForTesting()
	defer resetForTesting()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(10 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"version":"1.53.0"}`)
	}))
	defer ts.Close()

	npmLatestURL = ts.URL
	defer func() { npmLatestURL = "https://registry.npmjs.org/command-code/latest" }()

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			Resolve()
			_ = GetCommandCodeVersion()
		}()
	}
	wg.Wait()

	if got := GetCommandCodeVersion(); got != "1.53.0" {
		t.Fatalf("expected version 1.53.0, got %q", got)
	}
}
