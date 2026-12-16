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
var tunnelDialer = net.Dialer{
	Timeout: 10 * time.Second,
	Resolver: &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:53")
	}},
	Control: func(_, address string, c syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !a.Addr().Unmap().IsGlobalUnicast() {
			return errUnavailable
		}
		return bindTunnel(c)
	},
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
	mu      sync.Mutex
	active  map[*flow]struct{}
	in, out atomic.Int64
}
type flow struct {
	net.Conn
	set *flowSet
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
	active := fs.active
	fs.active = nil
	fs.mu.Unlock()
	for f := range active {
		f.Conn.Close()
	}
}
func (c *Controller) readyLocked() bool {
	s := &c.state
	return s.DesiredConnected && s.VPN.Status == "connected" && s.Service == "running" && s.Login == "logged_in"
}
func (c *Controller) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	c.mu.Lock()
	ready := c.readyLocked()
	c.mu.Unlock()
	if !ready {
		return nil, errUnavailable
	}
	conn, err := tunnelDialer.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.readyLocked() {
		conn.Close()
		return nil, errUnavailable
	}
	f := &flow{Conn: conn, set: &c.flows}
	c.flows.mu.Lock()
	if c.flows.active == nil {
		c.flows.active = make(map[*flow]struct{})
	}
	c.flows.active[f] = struct{}{}
	c.flows.mu.Unlock()
	return f, nil
}
