package proxy

import "testing"

func TestParseKeyList(t *testing.T) {
	got := ParseKeyList(" a, b,,c ")
	if len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("ParseKeyList = %#v", got)
	}
	if len(ParseKeyList("")) != 0 {
		t.Fatal("empty list should be empty")
	}
}

func TestCheckAuthOpenProxy(t *testing.T) {
	p := NewProxy("")
	if msg := p.CheckAuth(""); msg != "" {
		t.Fatalf("open proxy rejected empty key: %s", msg)
	}
}

func TestCheckAuthWhitelist(t *testing.T) {
	p := NewProxy("upstream-secret")
	p.SetAuthKeys([]string{"client-a", "client-b"})
	if msg := p.CheckAuth(""); msg == "" {
		t.Fatal("expected reject empty client key")
	}
	if msg := p.CheckAuth("nope"); msg == "" {
		t.Fatal("expected reject unknown key")
	}
	if msg := p.CheckAuth("client-a"); msg != "" {
		t.Fatalf("expected allow client-a, got %s", msg)
	}
}

func TestUpstreamKey(t *testing.T) {
	p := NewProxy("server-key")
	if got := p.upstreamKey("client"); got != "server-key" {
		t.Fatalf("got %q", got)
	}
	p2 := NewProxy("")
	if got := p2.upstreamKey("client"); got != "client" {
		t.Fatalf("open proxy got %q", got)
	}
	// A whitelist credential is local. Without a separate server key it
	// must not be forwarded upstream.
	p3 := NewProxy("")
	p3.SetAuthKeys([]string{"client"})
	if got := p3.upstreamKey("client"); got != "" {
		t.Fatalf("whitelist without server key forwarded %q", got)
	}
	p4 := NewProxy("server-key")
	p4.SetAuthKeys([]string{"client"})
	if got := p4.upstreamKey("client"); got != "server-key" {
		t.Fatalf("whitelist with server key got %q", got)
	}
}

func TestBearerKey(t *testing.T) {
	if got := bearerKey("Bearer  abc  "); got != "abc" {
		t.Fatalf("got %q", got)
	}
	if got := bearerKey("Bearer "); got != "" {
		t.Fatalf("empty bearer should fall back, got %q", got)
	}
}

func TestExtractClientKey(t *testing.T) {
	if got := extractClientKey("Bearer my-bearer-token", ""); got != "my-bearer-token" {
		t.Fatalf("expected bearer key, got %q", got)
	}
	if got := extractClientKey("", "my-x-api-key"); got != "my-x-api-key" {
		t.Fatalf("expected x-api-key, got %q", got)
	}
	if got := extractClientKey("Bearer ", "my-fallback-key"); got != "my-fallback-key" {
		t.Fatalf("expected fallback key, got %q", got)
	}
}
