package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/dev2k6/command-code-proxy-server/internal/proxy"
)

const defaultPort = "55990"
const defaultHost = "127.0.0.1"

const maxBodyBytes int64 = 32 << 20 // 32 MB

// requestReadTimeout bounds reading the request body on non-streaming
// handlers. Chat and Responses clear it after the body is buffered so a
// long SSE generation is not cut by the same timer. ReadHeaderTimeout
// still bounds the header phase for every request.
const requestReadTimeout = 60 * time.Second

// drainBudget is how long Shutdown waits before Close drops the rest.
// It is intentionally longer than a typical tool round-trip and shorter
// than systemd TimeoutStopSec (40s) so the process exits before SIGKILL.
const drainBudget = 30 * time.Second

// Server represents the HTTP server
type Server struct {
	Port    string
	Host    string
	Proxy   *proxy.Proxy
	Handler http.Handler
	httpSrv *http.Server

	// drainBudget overrides the production 30s wait in tests.
	drainBudget time.Duration
	// readTimeout overrides the production request-body budget in tests.
	// Zero uses requestReadTimeout. Generation handlers clear it after the
	// body is buffered so it does not apply to SSE.
	readTimeout time.Duration
	// draining is closed only when the drain budget expires and Close begins.
	// It is not the signal context: that context is already canceled when
	// Shutdown starts, and request handlers must keep running during the budget.
	draining  chan struct{}
	drainOnce sync.Once
}

// NewServer creates a new server instance
func NewServer(proxy *proxy.Proxy) *Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", logger(proxy.HandleChatCompletions))
	mux.HandleFunc("/chat/completions", logger(proxy.HandleChatCompletions))
	mux.HandleFunc("/v1/responses", logger(proxy.HandleResponses))
	mux.HandleFunc("/v1/models", logger(proxy.HandleModels))
	mux.HandleFunc("/health", logger(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(`{"status":"ok"}`)); err != nil {
			log.Printf("failed to write health response: %v", err)
		}
	}))

	return &Server{
		Port:     defaultPort,
		Host:     defaultHost,
		Proxy:    proxy,
		Handler:  limitBody(mux),
		draining: make(chan struct{}),
	}
}

// SetPort sets the port for the server
func (s *Server) SetPort(port string) {
	if port != "" {
		s.Port = port
	}
}

// SetHost sets the host for the server
func (s *Server) SetHost(host string) {
	if host != "" {
		s.Host = host
	}
}

// GetPort returns the server port
func (s *Server) GetPort() string {
	return s.Port
}

// GetHost returns the server host
func (s *Server) GetHost() string {
	return s.Host
}

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func logger(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		log.Printf("[%s] %s", r.Method, r.URL.Path)
		next(w, r)
		log.Printf("[%s] %s done in %v", r.Method, r.URL.Path, time.Since(start))
	}
}

func (s *Server) budget() time.Duration {
	if s.drainBudget > 0 {
		return s.drainBudget
	}
	return drainBudget
}

func (s *Server) readBudget() time.Duration {
	if s.readTimeout > 0 {
		return s.readTimeout
	}
	return requestReadTimeout
}

// Draining reports the channel closed when forced close begins.
// Handlers may select on it to abandon an upstream read after the drain
// budget. It is not closed at SIGTERM.
func (s *Server) Draining() <-chan struct{} {
	return s.draining
}

func (s *Server) forceClose() {
	s.drainOnce.Do(func() {
		close(s.draining)
	})
}

// ErrPublicBindRequiresAuth is returned before Listen when the effective
// bind is not loopback and no client whitelist is configured. Check it
// against the host and keys that would actually be used, not the flag
// defaults, so an empty override still fails closed.
var ErrPublicBindRequiresAuth = errors.New("non-loopback bind requires a client key whitelist (-auth-keys or CCP_AUTH_KEYS)")

// ValidateBind reports whether this server may listen with its effective
// host and the whitelist currently configured on Proxy.
func (s *Server) ValidateBind() error {
	if loopbackBind(s.Host) {
		return nil
	}
	if s.Proxy == nil || len(s.Proxy.AuthKeys) == 0 {
		return ErrPublicBindRequiresAuth
	}
	return nil
}

func loopbackBind(host string) bool {
	return proxy.LoopbackHost(host)
}

// Start listens until ctx is canceled, then drains.
// ctx is the process signal context. It is not installed as BaseContext:
// that would cancel every active request at the instant Shutdown starts.
// Active requests keep the context they were accepted with. After the drain
// budget, Close drops remaining connections, which cancels those requests.
//
// A non-loopback bind without a whitelist never listens. ReadTimeout covers
// a slow request body; generation handlers clear it before streaming.
func (s *Server) Start(ctx context.Context) error {
	if err := s.ValidateBind(); err != nil {
		return fmt.Errorf("refusing to listen: %w", err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	addr := net.JoinHostPort(s.Host, s.Port)
	s.httpSrv = &http.Server{
		Addr:              addr,
		Handler:           s.Handler,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       s.readBudget(),
		IdleTimeout:       120 * time.Second,
		// WriteTimeout stays unset: SSE streams may stay open for minutes.
		// Generation handlers clear ReadTimeout after the body is buffered.
		// BaseContext is left at the default. Do not pass the signal context.
	}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("listening on %s", addr)
		err := s.httpSrv.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.budget())
	defer cancel()
	err := s.httpSrv.Shutdown(shutdownCtx)
	if err != nil {
		log.Printf("drain budget exceeded, forcing close: %v", err)
		s.forceClose()
		closeErr := s.httpSrv.Close()
		if closeErr != nil {
			err = closeErr
		}
	}
	serveErr := <-errCh
	if serveErr != nil {
		return serveErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}
