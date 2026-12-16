// Package corplink controls the vendor daemon over its container-local API.
package corplink

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"feilian-proxy/internal/api"
	pb "feilian-proxy/internal/corplink/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type Client struct {
	conn           *grpc.ClientConn
	rpc            pb.CorpLinkClient
	version, build string
}

func New(dir, version, build string) (*Client, error) {
	u, err := user.Current()
	if err != nil {
		return nil, errors.New("无法读取服务用户")
	}
	conn, err := grpc.NewClient("127.0.0.1:31055",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(authenticate(filepath.Join(dir, "rpc.conf"), u.Username)))
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, rpc: pb.NewCorpLinkClient(conn), version: version, build: build}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

// Service restarts can rotate the local credentials. Never log RPC headers,
// payloads, error details, or the file's contents.
func authenticate(path, user string) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		tok, err := os.ReadFile(path)
		if err != nil || len(tok) != 32 {
			return errors.New("飞连服务认证文件尚未就绪")
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs("corplink-user", user, "corplink-token", string(tok)))
		if err := invoke(ctx, method, req, reply, cc, opts...); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if status.Code(err) == codes.DeadlineExceeded {
				return context.DeadlineExceeded
			}
			return fmt.Errorf("飞连 RPC %s 失败 (%v)", method, status.Code(err))
		}
		return nil
	}
}

type serviceCode int32

func (code serviceCode) Error() string {
	return fmt.Sprintf("飞连服务返回错误码 %d", int32(code))
}

func check(code int32, err error) error {
	if err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case 21021000:
		return api.ErrLoginRequired
	default:
		return serviceCode(code)
	}
}

func (c *Client) Nodes(ctx context.Context) ([]api.Node, error) {
	r, err := c.rpc.GetVpnList(ctx, &pb.EmptyRequest{})
	// After SetCompanyInfo, 3.3.24 can report an expired session as 101
	// or 403. An unrelated permission denial must still stop the login.
	if err == nil && (r.GetCode() == 101 || r.GetCode() == 403) {
		message := strings.ToLower(r.GetMessage())
		if strings.Contains(message, "login status is invalid") || strings.Contains(message, "登录状态无效") {
			return nil, api.ErrLoginRequired
		}
	}
	if err := check(r.GetCode(), err); err != nil {
		return nil, err
	}
	var nodes []api.Node
	add := func(mode string, list []*pb.VpnItemInfo) {
		for _, v := range list {
			name := v.GetName()
			if name == "" {
				name = v.GetDisplayName()
			}
			nodes = append(nodes, api.Node{ID: v.GetId(), Name: name, Mode: mode, Delay: v.GetDelay()})
		}
	}
	add("split", r.SplitList)
	add("full", r.FullList)
	return nodes, nil
}

func (c *Client) Status(ctx context.Context) (api.VPN, error) {
	r, err := c.rpc.GetVpnStatus(ctx, &pb.EmptyRequest{})
	if err := check(r.GetCode(), err); err != nil {
		return api.VPN{}, err
	}
	d := r.GetData()
	if d == nil {
		return api.VPN{}, errors.New("飞连服务未返回 VPN 状态")
	}
	v := api.VPN{Status: strings.ToLower(d.Status.String()), Mode: strings.ToLower(d.Mode.String()), UpSpeed: d.UpSpeed, DownSpeed: d.DownSpeed}
	// Some service versions don't provide getDeviceInfo. The node name is optional.
	if d.Status == pb.VpnStatus_Connected {
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if device, err := c.rpc.GetDeviceInfo(short, &pb.EmptyRequest{}); err == nil && device.GetCode() == 0 {
			v.Node = device.GetData().GetVpn().GetServerName()
		}
	} else if d.Status == pb.VpnStatus_Disconnected {
		// Status alone can report "disconnected" for a logged-out session.
		if _, err := c.Nodes(ctx); err != nil {
			return api.VPN{}, err
		}
	}
	return v, nil
}

func (c *Client) Connect(ctx context.Context, node api.Node) error {
	mode := pb.VpnMode_Split
	switch node.Mode {
	case "split":
	case "full":
		mode = pb.VpnMode_Full
	default:
		return errors.New("无效的 VPN 模式")
	}
	r, err := c.rpc.ConnectVpn(ctx, &pb.ConnectVpnRequest{Server: node.ID, Mode: mode})
	return check(r.GetCode(), err)
}

func (c *Client) Disconnect(ctx context.Context) error {
	r, err := c.rpc.DisconnectVpn(ctx, &pb.EmptyRequest{})
	return check(r.GetCode(), err)
}

func (c *Client) Logout(ctx context.Context) error {
	r, err := c.rpc.Logout(ctx, &pb.EmptyRequest{})
	return check(r.GetCode(), err)
}
