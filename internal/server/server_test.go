package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dev2k6/command-code-proxy-server/internal/proxy"
)

func TestStartDrainClosesListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(proxy.NewProxy(""))
	srv.SetHost(host)
	srv.SetPort(port)
	srv.drainBudget = 200 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Start(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, dialErr := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not listen: %v", dialErr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("drain did not return")
	}
	if conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatal("listener still accepted a connection after drain")
	}
}

func TestDrainBudgetKeepsRequestUntilForceClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	released := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/block", func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		close(released)
		w.WriteHeader(http.StatusOK)
	})

	srv := NewServer(proxy.NewProxy(""))
	srv.Handler = mux
	srv.SetHost(host)
	srv.SetPort(port)
	srv.drainBudget = 150 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- srv.Start(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	var resp *http.Response
	for {
		resp, err = http.Get("http://" + addr + "/block")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("request did not connect: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer resp.Body.Close()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("forced close did not release the handler")
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Start did not return after forced close")
	}
}

func TestValidateBindRequiresWhitelistOffLoopback(t *testing.T) {
	open := NewServer(proxy.NewProxy(""))
	open.SetHost("0.0.0.0")
	if err := open.ValidateBind(); !errors.Is(err, ErrPublicBindRequiresAuth) {
		t.Fatalf("open public bind: %v", err)
	}
	open.SetHost("::")
	if err := open.ValidateBind(); !errors.Is(err, ErrPublicBindRequiresAuth) {
		t.Fatalf("open ipv6 any: %v", err)
	}
	open.SetHost("192.0.2.10")
	if err := open.ValidateBind(); !errors.Is(err, ErrPublicBindRequiresAuth) {
		t.Fatalf("open unicast: %v", err)
	}

	locked := NewServer(proxy.NewProxy("server-key"))
	locked.Proxy.SetAuthKeys([]string{"client-a"})
	locked.SetHost("0.0.0.0")
	if err := locked.ValidateBind(); err != nil {
		t.Fatalf("whitelisted public bind: %v", err)
	}

	for _, host := range []string{"", "127.0.0.1", "::1", "localhost"} {
		local := NewServer(proxy.NewProxy(""))
		local.SetHost(host)
		if err := local.ValidateBind(); err != nil {
			t.Fatalf("loopback %q: %v", host, err)
		}
	}
}

func TestStartRefusesPublicBindWithoutWhitelist(t *testing.T) {
	srv := NewServer(proxy.NewProxy(""))
	srv.SetHost("0.0.0.0")
	srv.SetPort("0")
	err := srv.Start(context.Background())
	if !errors.Is(err, ErrPublicBindRequiresAuth) {
		t.Fatalf("Start err %v", err)
	}
}

func TestReadTimeoutDoesNotCutUpstreamWait(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(250 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"type":"text-delta","text":"ok"}` + "\n" + `{"type":"finish","finishReason":"stop"}` + "\n"))
	}))
	defer upstream.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}

	p := proxy.NewProxy("server-key")
	p.BaseURL = upstream.URL
	srv := NewServer(p)
	srv.SetHost(host)
	srv.SetPort(port)
	srv.readTimeout = 80 * time.Millisecond
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(srv.readTimeout)); err != nil {
			t.Errorf("SetReadDeadline: %v", err)
		}
		srv.Proxy.HandleChatCompletions(w, r)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- srv.Start(ctx)
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(2 * time.Second)
	var resp *http.Response
	body := strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	for {
		req, reqErr := http.NewRequest(http.MethodPost, "http://"+addr+"/v1/chat/completions", body)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		req.Header.Set("Authorization", "Bearer client-key")
		resp, err = client.Do(req)
		if err == nil {
			break
		}
		body = strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
		if time.Now().After(deadline) {
			t.Fatalf("request did not connect: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(resp.Body)
		t.Fatalf("status %d body %s; ReadTimeout must not cut the upstream wait", resp.StatusCode, payload)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop")
	}
}
