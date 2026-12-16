package proxy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testTimeout = 5 * time.Second

func localListener(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func startProxy(t *testing.T, target, backend string) (string, string) {
	t.Helper()
	socks, web := localListener(t), localListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != target || backend == "" {
			return nil, fmt.Errorf("unexpected target %q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, backend)
	}
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, socks, web, dial) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve returned %v on shutdown", err)
			}
		case <-time.After(testTimeout):
			t.Error("Serve did not stop after cancellation")
		}
	})
	return socks.Addr().String(), web.Addr().String()
}

func TestForward(t *testing.T) {
	for _, tc := range []struct{ scheme, host string }{
		{"http", "origin.test"},
		{"socks5h", "origin.test"},
		{"socks5h", "192.0.2.1"},
		{"socks5h", "[2001:db8::1]"},
	} {
		t.Run(tc.scheme+"/"+tc.host, func(t *testing.T) {
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Proxy-Authorization") != "" {
					t.Error("proxy credentials reached origin")
				}
				fmt.Fprint(w, r.Method, " ", r.Host, r.RequestURI, " ")
				io.Copy(w, r.Body)
			}))
			defer origin.Close()
			socks, web := startProxy(t, tc.host+":80", origin.Listener.Addr().String())
			proxyURL := &url.URL{Scheme: tc.scheme, Host: socks}
			if tc.scheme == "http" {
				proxyURL.Host = web
				proxyURL.User = url.UserPassword("user", "secret")
			}
			tr := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
			defer tr.CloseIdleConnections()
			client := http.Client{Transport: tr, Timeout: testTimeout}
			res, err := client.Post("http://"+tc.host+"/a?b=1", "text/plain", strings.NewReader("body"))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 || string(body) != "POST "+tc.host+"/a?b=1 body" {
				t.Fatalf("%s body=%q err=%v", res.Status, body, err)
			}
		})
	}
}

func proxyConn(t *testing.T, addr string) *net.TCPConn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(testTimeout))
	return c.(*net.TCPConn)
}

func TestSOCKSRejectsUnsupportedRequests(t *testing.T) {
	socks, _ := startProxy(t, "", "")
	for _, tc := range []struct{ name, request, reply string }{
		{"password only", "\x05\x01\x02", "\x05\xff"},
		{"UDP associate", "\x05\x01\x00\x05\x03\x00\x01\x00\x00\x00\x00\x00\x50", "\x05\x00\x05\x07"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := proxyConn(t, socks)
			io.WriteString(c, tc.request)
			got := make([]byte, len(tc.reply))
			if _, err := io.ReadFull(c, got); err != nil || string(got) != tc.reply {
				t.Fatalf("reply %x, want %x, err=%v", got, tc.reply, err)
			}
		})
	}
}

func TestConnectBufferedDataAndHalfClose(t *testing.T) {
	backend := localListener(t)
	_, web := startProxy(t, "origin.test:443", backend.Addr().String())
	go func() {
		c, err := backend.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(testTimeout))
		// Reply only after the proxy propagates the client's write EOF.
		if b, err := io.ReadAll(c); err == nil {
			fmt.Fprintf(c, "echo:%s", b)
		}
	}()
	c := proxyConn(t, web)
	io.WriteString(c, "CONNECT origin.test:443 HTTP/1.1\r\nHost: origin.test:443\r\n\r\nearly")
	reader := bufio.NewReader(c)
	res, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != "echo:early" {
		t.Fatalf("reply %q err=%v", got, err)
	}
}

func TestConnectFailure(t *testing.T) {
	_, web := startProxy(t, "", "")
	for _, tc := range []struct {
		addr string
		code int
	}{
		{"origin.test", 400}, {"origin.test:443", 502},
	} {
		c := proxyConn(t, web)
		fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", tc.addr, tc.addr)
		res, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: "CONNECT"})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.code {
			t.Errorf("CONNECT %s: got %d", tc.addr, res.StatusCode)
		}
	}
}

func TestCancelClosesTunnels(t *testing.T) {
	socks, web := localListener(t), localListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := localListener(t)
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, socks, web, (&net.Dialer{}).DialContext) }()
	addr := backend.Addr().String()
	c := proxyConn(t, web.Addr().String())
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr)
	reader := bufio.NewReader(c)
	res, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("CONNECT: %v %v", res, err)
	}
	remote, err := backend.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	remote.SetDeadline(time.Now().Add(testTimeout))
	cancel()
	for _, conn := range []net.Conn{c, remote} {
		if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("expected EOF, got %v", err)
		}
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testTimeout):
		t.Fatal("Serve did not stop")
	}
}

func TestTLSOverCONNECT(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "TLS OK")
	}))
	defer origin.Close()
	addr := origin.Listener.Addr().String()
	_, web := startProxy(t, addr, addr)
	client := origin.Client()
	client.Timeout = testTimeout
	client.Transport.(*http.Transport).Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: web})
	defer client.CloseIdleConnections()
	res, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "TLS OK" {
		t.Fatalf("TLS response %q, err=%v", body, err)
	}
}

func TestHTTPIdentityHeaders(t *testing.T) {
	blocked := []string{"Forwarded", "Via", "X-Real-IP", "X-Forwarded-For", "X-Forwarded-Port",
		"X-Forwarded-Custom", "Client-IP", "True-Client-IP", "X-Client-IP", "X-Cluster-Client-IP",
		"X-Proxy-ID", "X-BlueCoat-Via", "Proxy-Connection", "Proxy-Authorization"}
	keep := map[string]string{"Authorization": "Bearer example", "Cookie": "key=value", "X-Application": "example"}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, key := range blocked {
			if r.Header.Values(key) != nil {
				t.Errorf("%s reached origin", key)
			}
		}
		for key, want := range keep {
			if r.Header.Get(key) != want {
				t.Errorf("%s was modified", key)
			}
		}
	}))
	defer origin.Close()
	_, web := startProxy(t, "origin.test:80", origin.Listener.Addr().String())
	tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: web})}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: testTimeout}
	req, err := http.NewRequest("GET", "http://origin.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range blocked {
		req.Header.Add(key, "example")
	}
	for key, value := range keep {
		req.Header.Set(key, value)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatal(res.Status)
	}
}

type trackedUpstream struct {
	*net.TCPConn
	client chan net.Conn
}

func (u *trackedUpstream) AttachClient(c net.Conn) { u.client <- c }

func TestRelaySessionStopAfterUpstreamEOF(t *testing.T) {
	pair := func() (*net.TCPConn, *net.TCPConn) {
		l := localListener(t)
		peer := proxyConn(t, l.Addr().String())
		conn, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return peer, conn.(*net.TCPConn)
	}
	user, client := pair()
	remote, dst := pair()
	upstream := &trackedUpstream{dst, make(chan net.Conn, 1)}
	done := make(chan struct{})
	go func() {
		relay(t.Context(), client, client, upstream)
		close(done)
	}()
	if err := remote.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := user.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("upstream EOF: %v", err)
	}
	// The client's send direction must remain usable until the VPN stops.
	if _, err := user.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := io.ReadFull(remote, b[:]); err != nil || b[0] != 'x' {
		t.Fatalf("client write after EOF: %q, %v", b, err)
	}
	select {
	case attached := <-upstream.client:
		attached.Close()
		dst.Close()
	default:
		t.Fatal("relay client was not registered for session shutdown")
	}
	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("relay blocked on client read after session shutdown")
	}
}
