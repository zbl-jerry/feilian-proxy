package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"feilian-proxy/internal/api"
)

func TestPrivateFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if v, err := readToken(path); err != nil || v != "test" {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readToken(path); err == nil {
		t.Fatal("accepted public token file")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/login/qr.png":
			w.Write([]byte("qr"))
		case "GET /api/v1/status":
			w.Write([]byte(`{"token":"secret","login":"ok"}`))
		case "POST /api/v1/login/start":
			w.Write([]byte("secret"))
		default:
			t.Error("unexpected command")
		}
	}))
	defer srv.Close()
	c := api.NewClient(srv.Listener.Addr().(*net.TCPAddr).Port, "test")
	var out bytes.Buffer
	qr := path + ".png"
	for _, args := range [][]string{{"login", "demo"}, {"qr", qr}, {"status"}} {
		if err := run(t.Context(), c, args, &out); err != nil {
			t.Fatal(err)
		}
	}
	if bytes.Contains(out.Bytes(), []byte("secret")) || !bytes.Contains(out.Bytes(), []byte(`"login":"ok"`)) {
		t.Fatal("unexpected output")
	}
	if s, err := os.Stat(qr); err != nil || s.Mode().Perm() != 0600 {
		t.Fatal("insecure QR")
	}
	if err := run(t.Context(), c, []string{"qr", qr}, &out); err == nil {
		t.Fatal("overwrote file")
	}
}
