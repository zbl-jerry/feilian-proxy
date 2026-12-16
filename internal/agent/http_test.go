package agent

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"feilian-proxy/internal/api"
)

const testHTTPToken = "0123456789abcdef0123456789abcdef"

type mockHTTPControl struct {
	mu     sync.Mutex
	next   chan struct{}
	action string
	arg    any
}

func (c *mockHTTPControl) Snapshot() api.Status { return api.Status{Login: "pending", Message: "info"} }
func (c *mockHTTPControl) Nodes(context.Context) ([]api.Node, error) {
	return []api.Node{{ID: 5, Mode: "split"}}, nil
}
func (c *mockHTTPControl) QR() []byte                           { return []byte("png") }
func (c *mockHTTPControl) Logs() []string                       { return []string{"log"} }
func (c *mockHTTPControl) Diagnostics(context.Context) []string { return []string{"ok"} }
func (c *mockHTTPControl) Changed() <-chan struct{}             { c.mu.Lock(); defer c.mu.Unlock(); return c.next }
func (c *mockHTTPControl) Action(_ context.Context, act string, arg any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.action, c.arg = act, arg
	if c.next != nil {
		close(c.next)
	}
	c.next = make(chan struct{})
	return nil
}
func TestHTTPChecks(t *testing.T) {
	c := new(mockHTTPControl)
	for _, tc := range []struct {
		path, body, token, origin string
		status                    int
	}{
		{"logout", "", "", "", 401},
		{"logout", "", "tiny", "", 401},
		{"logout", "", testHTTPToken, "https://untrusted.invalid", 403},
		{"logout", "{}", testHTTPToken, "", 400},
		{"login/start", `{"company":"demo","other":1}`, testHTTPToken, "", 400},
		{"login/start", `{"company":"demo"}{}`, testHTTPToken, "", 400},
		{"login/start", strings.Repeat("x", 20000), testHTTPToken, "", 413},
		{"login/start", `null`, testHTTPToken, "", 400},
	} {
		r := httptest.NewRequest("POST", "/api/v1/"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+tc.token)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		Handler(c, tc.token).ServeHTTP(w, r)
		if w.Code != tc.status || c.action != "" {
			t.Fatalf("%s: %d action=%s", tc.path, w.Code, c.action)
		}
	}
	h := Handler(c, testHTTPToken)
	for path, body := range map[string]string{"login": `{"login":"pending"}`, "login/qr.png": "png", "logs": `["log"]`, "diagnostics": `["ok"]`} {
		r := httptest.NewRequest("GET", "/api/v1/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+testHTTPToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != body || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(path, w)
		}
	}
}
func TestHTTPClientRoundTrip(t *testing.T) {
	c := &mockHTTPControl{next: make(chan struct{})}
	srv := httptest.NewServer(Handler(c, testHTTPToken))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	cl := api.NewClient(port, testHTTPToken)
	if err := api.NewClient(port, strings.Repeat("x", 32)).Call(t.Context(), "GET", "/health", nil, nil); err == nil {
		t.Fatal("wrong token accepted")
	}
	node := api.Node{ID: 5, Mode: "split"}
	cfg := api.Config{Interval: 60}
	for _, tc := range []struct {
		method, path, action string
		in, arg              any
	}{
		{"POST", "/login/start", "login", map[string]string{"company": "demo"}, "demo"},
		{"POST", "/login/cancel", "cancel", nil, nil},
		{"POST", "/logout", "logout", nil, nil},
		{"POST", "/vpn/connect", "connect", node, node},
		{"POST", "/vpn/disconnect", "disconnect", nil, nil},
		{"POST", "/vpn/reconnect", "reconnect", nil, nil},
		{"POST", "/service/restart", "restart", nil, nil},
		{"PUT", "/config", "config", cfg, cfg},
	} {
		if err := cl.Call(t.Context(), tc.method, tc.path, tc.in, nil); err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		if c.action != tc.action || c.arg != tc.arg {
			t.Error(tc.path, c.action, c.arg)
		}
		c.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	count := 0
	err := cl.Watch(ctx, func() {
		count++
		if count == 1 {
			c.Action(ctx, "restart", nil)
		} else {
			cancel()
		}
	})
	if count != 2 || !errors.Is(err, context.Canceled) {
		t.Fatal(count, err)
	}
}
