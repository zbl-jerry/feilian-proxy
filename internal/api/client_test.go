package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCallAndWatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Error("missing authorization")
		}
		switch r.URL.Path {
		case "/api/v1/status":
			fmt.Fprint(w, `{"health":"ok"}`)
		case "/api/v1/login/qr.png":
			w.Write([]byte{255, 0})
		case "/api/v1/vpn/connect":
			body, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || string(body) != `{"id":2}` {
				t.Error("wrong JSON request")
			}
			w.WriteHeader(204)
		case "/api/v1/events":
			fmt.Fprint(w, ": heartbeat\n\ndata: a\n\nevent: status\ndata: b\n\n")
		case "/api/v1/error":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"bad private"}`)
		case "/api/v1/redirect":
			http.Redirect(w, r, "/bad", 302)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.Listener.Addr().(*net.TCPAddr).Port, "private")
	ctx := t.Context()
	var s Status
	if err := c.Call(ctx, "GET", "/status", nil, &s); err != nil || s.Health != "ok" {
		t.Fatal(err, s)
	}
	if err := c.Call(ctx, "POST", "/vpn/connect", map[string]int{"id": 2}, nil); err != nil {
		t.Fatal(err)
	}
	var b []byte
	if err := c.Call(ctx, "GET", "/login/qr.png", nil, &b); err != nil || string(b) != "\xff\x00" {
		t.Fatal(err, b)
	}
	if err := c.Call(ctx, "GET", "/error", nil, nil); err == nil || err.Error() != "bad [redacted]" {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "GET", "/redirect", nil, nil); err == nil {
		t.Error("redirect accepted")
	}
	n := 0
	if err := c.Watch(ctx, func() { n++ }); !errors.Is(err, io.EOF) || n != 2 {
		t.Fatalf("events=%d err=%v", n, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := c.Watch(canceled, func() {}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
