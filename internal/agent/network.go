package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var errUnavailable = errors.New("VPN 隧道不可用")

// Keep DNS inside the VPN service. A stopped resolver must not fall back to
// another nameserver and disclose internal hostnames.
var tunnelResolver = &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:53")
}}

var tunnelDialer = net.Dialer{
	Timeout:  10 * time.Second,
	Resolver: tunnelResolver,
	Control: func(_, address string, c syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !a.Addr().Unmap().IsGlobalUnicast() {
			return errUnavailable
		}
		return bindTunnel(c)
	},
}

var directDialer = net.Dialer{Timeout: 10 * time.Second, Resolver: tunnelResolver}

// dialTarget chooses the outbound path for a proxy connection. Full mode sends
// everything through utun. Split mode follows the kernel routing table: only
// destinations routed to utun are tunnel-bound; other public destinations use
// the container's normal network, so a globally-configured proxy keeps working
// for the public internet. Destinations that cannot be classified stay on the
// tunnel, and tunnel-routed connections never fall back to direct.
func dialTarget(ctx context.Context, mode, network, addr string) (net.Conn, error) {
	if mode != "split" {
		return tunnelDialer.DialContext(ctx, network, addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip.Unmap()}
	} else {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ips, err = tunnelResolver.LookupNetIP(lctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	tunnel, direct := splitTargets(ips)
	if len(tunnel) > 0 {
		return dialAddrs(ctx, network, port, tunnel, &tunnelDialer)
	}
	if len(direct) > 0 {
		return dialAddrs(ctx, network, port, direct, &directDialer)
	}
	return nil, errUnavailable
}

func splitTargets(ips []netip.Addr) (tunnel, direct []netip.Addr) {
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() {
			continue
		}
		dev, err := lookupRoute(ip)
		if err != nil || dev == "utun" {
			// Unknown routes fail closed through the tunnel.
			tunnel = append(tunnel, ip)
		} else {
			direct = append(direct, ip)
		}
	}
	return tunnel, direct
}

func dialAddrs(ctx context.Context, network, port string, ips []netip.Addr, d *net.Dialer) (net.Conn, error) {
	var err error
	for _, ip := range ips {
		var conn net.Conn
		conn, err = d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	if err == nil {
		err = errUnavailable
	}
	return nil, err
}

func probe(ctx context.Context, target string) error {
	dev, err := net.InterfaceByName("utun")
	if err != nil || dev.Flags&net.FlagUp == 0 {
		return errUnavailable
	}
	if target == "" {
		return nil
	}
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return err
	}
	// One round trip, no redirects, proxy environment or cached connections.
	tr := http.Transport{DialContext: tunnelDialer.DialContext, DisableKeepAlives: true}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return errors.New("内网检查端点暂不可用")
	}
	return nil
}

func (c *Controller) Diagnostics(ctx context.Context) []string {
	s := c.Snapshot()
	results := []string{"Agent " + s.Version, "飞连服务 " + s.Service, "登录 " + s.Login, "VPN " + s.VPN.Status, fmt.Sprintf("代理连接 %d，接收 %d B，发送 %d B", s.Connections, s.BytesIn, s.BytesOut)}
	if s.VPN.Status == "connected" && s.VPN.Node == "" {
		results = append(results, "服务未提供当前节点，无法确认实际连接节点")
	}
	if probe(ctx, "") != nil {
		return append(results, "隧道 utun 未就绪")
	}
	results = append(results, "隧道 utun 正常")
	if s.Config.CheckURL == "" {
		return append(results, "未设置 HTTPS 探测地址，仅检查隧道接口")
	}
	if c.check(ctx, s.Config.CheckURL) != nil {
		return append(results, "容器 DNS / 隧道 HTTPS 检查失败")
	}
	return append(results, "隧道 HTTPS 检查通过")
}

type flowSet struct {
	mu         sync.Mutex
	generation uint64
	active     map[*flow]struct{}
	in, out    atomic.Int64
}
type flow struct {
	net.Conn
	set    *flowSet
	client net.Conn
}

// AttachClient lets a VPN stop interrupt client reads even after upstream EOF.
func (f *flow) AttachClient(client net.Conn) {
	f.set.mu.Lock()
	_, active := f.set.active[f]
	if active {
		f.client = client
	}
	f.set.mu.Unlock()
	if !active {
		client.Close()
	}
}

func (f *flow) Read(p []byte) (int, error) {
	n, e := f.Conn.Read(p)
	f.set.in.Add(int64(n))
	return n, e
}
func (f *flow) Write(p []byte) (int, error) {
	n, e := f.Conn.Write(p)
	f.set.out.Add(int64(n))
	return n, e
}
func (f *flow) CloseWrite() error {
	if v, ok := f.Conn.(interface{ CloseWrite() error }); ok {
		return v.CloseWrite()
	}
	return f.Close()
}
func (f *flow) Close() error {
	f.set.mu.Lock()
	delete(f.set.active, f)
	f.set.mu.Unlock()
	return f.Conn.Close()
}
func (fs *flowSet) stats() (int64, int64, int64) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return int64(len(fs.active)), fs.in.Load(), fs.out.Load()
}
func (fs *flowSet) closeAll() {
	fs.mu.Lock()
	fs.generation++
	active := fs.active
	fs.active = nil
	fs.mu.Unlock()
	for f := range active {
		if f.client != nil {
			f.client.Close()
		}
		f.Conn.Close()
	}
}
func (c *Controller) readyLocked() bool {
	s := &c.state
	return c.stopping == 0 && !s.Recovering && s.DesiredConnected && s.VPN.Status == "connected" && s.Service == "running" && s.Login == "logged_in"
}
func (c *Controller) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return c.dialFlow(func(mode string) (net.Conn, error) {
		return dialTarget(ctx, mode, network, addr)
	})
}

func (c *Controller) dialFlow(dial func(mode string) (net.Conn, error)) (net.Conn, error) {
	fs := &c.flows
	c.mu.Lock()
	if !c.readyLocked() {
		c.mu.Unlock()
		return nil, errUnavailable
	}
	mode := c.state.VPN.Mode
	fs.mu.Lock()
	generation := fs.generation
	fs.mu.Unlock()
	c.mu.Unlock()

	conn, err := dial(mode)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	fs.mu.Lock()
	if !c.readyLocked() || generation != fs.generation {
		fs.mu.Unlock()
		c.mu.Unlock()
		conn.Close()
		return nil, errUnavailable
	}
	f := &flow{Conn: conn, set: fs}
	if fs.active == nil {
		fs.active = make(map[*flow]struct{})
	}
	fs.active[f] = struct{}{}
	fs.mu.Unlock()
	c.mu.Unlock()
	return f, nil
}
