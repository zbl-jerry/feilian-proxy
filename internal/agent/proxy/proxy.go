// Package proxy provides TCP-only SOCKS5 and HTTP forward proxies.
package proxy

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"time"
)

type dialFunc func(context.Context, string, string) (net.Conn, error)

const handshakeTimeout = 15 * time.Second

// Serve owns both listeners. All outbound connections go through dial, including
// those made by the HTTP transport. No system proxy settings are consulted.
func Serve(ctx context.Context, socks, web net.Listener, dial func(context.Context, string, string) (net.Conn, error)) error {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	connect := func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, stop := context.WithTimeout(ctx, handshakeTimeout)
		defer stop()
		return dial(ctx, network, addr)
	}
	transport := &http.Transport{
		DialContext:           connect,
		DisableCompression:    true,
		DisableKeepAlives:     true, // Recheck the VPN policy for every request.
		ResponseHeaderTimeout: 60 * time.Second,
	}
	quiet := log.New(io.Discard, "", 0)
	forward := &httputil.ReverseProxy{
		Transport: transport,
		ErrorLog:  quiet,
		Rewrite: func(req *httputil.ProxyRequest) {
			// Strip proxy and client identity only on plaintext HTTP requests.
			for name := range req.Out.Header {
				key := strings.ToLower(name)
				switch key {
				case "forwarded", "via", "x-real-ip", "client-ip", "true-client-ip", "x-client-ip",
					"x-cluster-client-ip", "x-proxy-id", "x-bluecoat-via", "proxy-connection":
					delete(req.Out.Header, name)
				default:
					if strings.HasPrefix(key, "x-forwarded-") {
						delete(req.Out.Header, name)
					}
				}
			}
			req.Out.Host = req.In.URL.Host
			req.Out.URL.RawQuery = req.In.URL.RawQuery
		},
	}
	server := &http.Server{
		ReadHeaderTimeout: handshakeTimeout, IdleTimeout: 90 * time.Second,
		ErrorLog:    quiet,
		BaseContext: func(net.Listener) context.Context { return run },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodConnect:
				tunnel(run, w, r, connect)
			case r.URL.Scheme == "http" && r.URL.Hostname() != "" && r.URL.User == nil:
				forward.ServeHTTP(w, r)
			default:
				http.Error(w, "absolute HTTP URL required", http.StatusBadRequest)
			}
		}),
	}
	errs := make(chan error, 2)
	go func() { errs <- server.Serve(web) }()
	go func() {
		for {
			c, err := socks.Accept()
			if err != nil {
				errs <- err
				return
			}
			go serveSOCKS(run, c, connect)
		}
	}()
	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	cancel()
	socks.Close()
	server.Close()
	return err
}

func tunnel(ctx context.Context, w http.ResponseWriter, r *http.Request, dial dialFunc) {
	host, port, err := net.SplitHostPort(r.RequestURI)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || portErr != nil || n == 0 {
		http.Error(w, "CONNECT requires host:port", http.StatusBadRequest)
		return
	}
	dst, err := dial(r.Context(), "tcp", r.RequestURI)
	if err != nil {
		http.Error(w, "connection failed", http.StatusBadGateway)
		return
	}
	defer dst.Close()
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	// The HTTP parser may already have buffered the first bytes of TLS.
	relay(ctx, client, rw.Reader, dst)
}

func relay(ctx context.Context, client net.Conn, fromClient io.Reader, dst net.Conn) {
	if flow, ok := dst.(interface{ AttachClient(net.Conn) }); ok {
		flow.AttachClient(client)
	}
	closeBoth := func() { client.Close(); dst.Close() }
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	send := func(to net.Conn, from io.Reader) {
		_, err := io.Copy(to, from)
		if tcp, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
			tcp.CloseWrite()
		} else {
			closeBoth()
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		send(dst, fromClient)
	}()
	send(client, dst)
	<-done
}
