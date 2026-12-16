package corplink

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"feilian-proxy/internal/api"
	pb "feilian-proxy/internal/corplink/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type fakeService struct {
	pb.CorpLinkClient
	loggedIn, matched bool
	tokens            int
	vpn               pb.VpnStatusInfo
}

func (s *fakeService) GetVpnList(context.Context, *pb.EmptyRequest, ...grpc.CallOption) (*pb.VpnListResponse, error) {
	if !s.loggedIn {
		return &pb.VpnListResponse{Code: 21021000}, nil
	}
	return &pb.VpnListResponse{SplitList: []*pb.VpnItemInfo{{Id: 1, Name: "Office"}}, FullList: []*pb.VpnItemInfo{{Id: 2, DisplayName: "Full"}}}, nil
}
func (s *fakeService) SetCompanyInfo(_ context.Context, r *pb.CompanyInfoRequest, _ ...grpc.CallOption) (*pb.CodeResponse, error) {
	if r.Code != "example" || r.Domain != "https://test.invalid" {
		return nil, errors.New("unexpected company")
	}
	s.matched = true
	return &pb.CodeResponse{}, nil
}
func (s *fakeService) Http(_ context.Context, r *pb.HttpRequest, _ ...grpc.CallOption) (*pb.HttpResponse, error) {
	u, err := url.Parse(r.Url)
	if err != nil {
		return nil, err
	}
	if u.Path == "/api/match" && r.Method == "POST" {
		return &pb.HttpResponse{Data: `{"data":{"domain":"https://test.invalid","name":"Test"}}`}, nil
	}
	q := u.Query()
	if !s.matched || u.Host != "test.invalid" || q.Get("app_version") != "3.3.24" || q.Get("build_number") != "10013" {
		return nil, errors.New("bad query")
	}
	if u.Path == "/api/login/token" {
		s.tokens++
		return &pb.HttpResponse{Data: `{"data":{"token":"abc+1"}}`}, nil
	}
	if u.Path != "/api/login/token/check" || q.Get("token") != "abc+1" {
		return nil, errors.New("unexpected login request")
	}
	if s.tokens == 1 {
		return &pb.HttpResponse{Data: `{"data":{"result":"expired"}}`}, nil
	}
	s.loggedIn = true
	return &pb.HttpResponse{Data: `{"data":{"result":"success"}}`}, nil
}
func (s *fakeService) GetVpnStatus(context.Context, *pb.EmptyRequest, ...grpc.CallOption) (*pb.VpnStatusResponse, error) {
	return &pb.VpnStatusResponse{Data: &s.vpn}, nil
}
func (s *fakeService) GetDeviceInfo(context.Context, *pb.EmptyRequest, ...grpc.CallOption) (*pb.DeviceInfoResponse, error) {
	return &pb.DeviceInfoResponse{Data: &pb.DeviceInfo{Vpn: &pb.VPNConnectionInfo{ServerName: "Full"}}}, nil
}
func (s *fakeService) ConnectVpn(_ context.Context, r *pb.ConnectVpnRequest, _ ...grpc.CallOption) (*pb.CodeResponse, error) {
	if r.Server != 2 || r.Mode != pb.VpnMode_Full {
		return nil, errors.New("wrong node")
	}
	s.vpn.Status = pb.VpnStatus_Connected
	s.vpn.Mode = r.Mode
	return &pb.CodeResponse{}, nil
}
func (s *fakeService) DisconnectVpn(context.Context, *pb.EmptyRequest, ...grpc.CallOption) (*pb.CodeResponse, error) {
	s.vpn.Status = pb.VpnStatus_Disconnected
	return &pb.CodeResponse{}, nil
}
func (s *fakeService) Logout(context.Context, *pb.EmptyRequest, ...grpc.CallOption) (*pb.CodeResponse, error) {
	s.loggedIn = false
	return &pb.CodeResponse{}, nil
}

func TestSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		c := &Client{rpc: &fakeService{}, version: "3.3.24", build: "10013"}
		if _, err := c.Status(ctx); !errors.Is(err, api.ErrLoginRequired) {
			t.Fatal(err)
		}
		count := 0
		qr := func(b []byte) {
			count++
			if _, err := png.Decode(bytes.NewReader(b)); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Login(ctx, "example", qr); err != nil {
			t.Fatal(err)
		}
		if err := c.Login(ctx, "example", qr); err != nil || count != 2 {
			t.Fatalf("QR refresh and session reuse: %v count=%d", err, count)
		}
		nodes, err := c.Nodes(ctx)
		if err != nil || len(nodes) != 2 || nodes[0].Mode != "split" || nodes[1].Name != "Full" {
			t.Fatal(nodes, err)
		}
		if err := c.Connect(ctx, nodes[1]); err != nil {
			t.Fatal(err)
		}
		if v, err := c.Status(ctx); err != nil || v.Status != "connected" || v.Node != "Full" || v.Mode != "full" {
			t.Fatal(v, err)
		}
		if err := c.Disconnect(ctx); err != nil {
			t.Fatal(err)
		}
		if v, err := c.Status(ctx); err != nil || v.Status != "disconnected" {
			t.Fatal(v, err)
		}
		if err := c.Logout(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Nodes(ctx); !errors.Is(err, api.ErrLoginRequired) {
			t.Fatal(err)
		}
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		if err := c.Login(cancelCtx, "example", func([]byte) { cancel() }); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestAuthenticationReloadAndRedaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rpc.conf")
	auth := authenticate(path, "tester")
	for _, token := range []string{strings.Repeat("x", 32), strings.Repeat("y", 32), "sensitive"} {
		if err := os.WriteFile(path, []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
		invoked := false
		err := auth(t.Context(), "status", nil, nil, nil, func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			invoked = true
			md, _ := metadata.FromOutgoingContext(ctx)
			if _, ok := ctx.Deadline(); !ok || md.Get("corplink-user")[0] != "tester" || md.Get("corplink-token")[0] != token {
				t.Error("missing deadline or stale auth")
			}
			return errors.New(token)
		})
		if invoked != (len(token) == 32) || err == nil || strings.Contains(err.Error(), token) {
			t.Fatal("unexpected authentication handling")
		}
	}
}

type missingInfo struct{ *fakeService }

func (missingInfo) GetDeviceInfo(context.Context, *pb.EmptyRequest, ...grpc.CallOption) (*pb.DeviceInfoResponse, error) {
	return nil, errors.New("unsupported")
}
func TestOptionalNodeInfo(t *testing.T) {
	s := &fakeService{}
	s.vpn.Status = pb.VpnStatus_Connected
	c := Client{rpc: missingInfo{s}}
	v, err := c.Status(t.Context())
	if err != nil || v.Status != "connected" || v.Node != "" {
		t.Fatal("optional node lookup should not invent active node", v, err)
	}
}
