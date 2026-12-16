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
	"time"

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

type sessionProbe struct {
	*fakeService
	code       int32
	message    string
	afterMatch bool
}

func (s *sessionProbe) GetVpnList(ctx context.Context, req *pb.EmptyRequest, opts ...grpc.CallOption) (*pb.VpnListResponse, error) {
	if s.afterMatch && !s.matched {
		return s.fakeService.GetVpnList(ctx, req, opts...)
	}
	return &pb.VpnListResponse{Code: s.code, Message: s.message}, nil
}

func TestInvalidSessionCanRequestQR(t *testing.T) {
	for _, tc := range []struct {
		code    int32
		message string
		invalid bool
	}{
		{101, "The login status is invalid, please log in again", true},
		{403, "The login status is invalid, please log in again", true},
		{403, "登录状态无效，请重新登录", true},
		{403, "Access denied: private-company", false},
		{101, "", false},
		{500, "The login status is invalid", false},
	} {
		s := &sessionProbe{fakeService: &fakeService{}, code: tc.code, message: tc.message}
		c := &Client{rpc: s, version: "3.3.24", build: "10013"}
		_, err := c.Status(t.Context())
		if errors.Is(err, api.ErrLoginRequired) != tc.invalid {
			t.Errorf("code %d invalid=%t status error %v", tc.code, tc.invalid, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		err = c.Login(ctx, "example", func([]byte) { cancel() })
		cancel()
		if tc.invalid {
			if !errors.Is(err, context.Canceled) || s.tokens != 1 {
				t.Errorf("code %d did not reach QR, tokens=%d err=%v", tc.code, s.tokens, err)
			}
		} else if err == nil || s.matched || s.tokens != 0 || err.Error() != "检查登录状态失败，"+serviceCode(tc.code).Error() {
			t.Errorf("unexpected access for code %d", tc.code)
		}
	}
}

func TestSessionChangesAfterCompanyMatch(t *testing.T) {
	s := &sessionProbe{fakeService: &fakeService{}, code: 101, message: "The login status is invalid", afterMatch: true}
	c := &Client{rpc: s, version: "3.3.24", build: "10013"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := c.Login(ctx, "example", func([]byte) { cancel() })
	if !errors.Is(err, context.Canceled) || !s.matched || s.tokens != 1 {
		t.Fatalf("did not reach QR after company match: %v", err)
	}
	s.matched, s.code, s.message = false, 403, "forbidden for private-company"
	err = c.Login(t.Context(), "example", func([]byte) { t.Fatal("unexpected QR") })
	if err == nil || err.Error() != "确认公司登录状态失败，飞连服务返回错误码 403" {
		t.Fatalf("unexpected login error: %v", err)
	}
}

type tokenFailure struct {
	*fakeService
	err error
}

func (s tokenFailure) Http(ctx context.Context, req *pb.HttpRequest, opts ...grpc.CallOption) (*pb.HttpResponse, error) {
	if s.matched {
		return nil, s.err
	}
	return s.fakeService.Http(ctx, req, opts...)
}

func TestLoginErrorRedaction(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "获取扫码凭证超时，请稍后重试"},
		{serviceCode(1005), "获取扫码凭证失败，飞连服务返回错误码 1005"},
		{errors.New("private-company token=secret"), "获取扫码凭证失败，请检查公司代码和飞连服务状态"},
	} {
		c := &Client{rpc: tokenFailure{&fakeService{}, tc.err}}
		err := c.Login(t.Context(), "example", func([]byte) { t.Fatal("unexpected QR") })
		if !errors.Is(err, tc.err) || err.Error() != tc.want {
			t.Errorf("expected safe error %q, got %v", tc.want, err)
		}
	}
}

type scanService struct {
	*fakeService
	replies []*pb.HttpResponse
	checks  int
	scene   string
}

func (s *scanService) Http(ctx context.Context, req *pb.HttpRequest, opts ...grpc.CallOption) (*pb.HttpResponse, error) {
	u, err := url.Parse(req.Url)
	if err != nil || u.Path != "/api/login/token/check" {
		return s.fakeService.Http(ctx, req, opts...)
	}
	s.scene = u.Query().Get("login_scene")
	if req.Method != "GET" || u.Query().Get("token") != "abc+1" {
		return nil, errors.New("unexpected token check")
	}
	reply := s.replies[min(s.checks, len(s.replies)-1)]
	s.checks++
	return reply, nil
}

func TestScanPolling(t *testing.T) {
	pending := &pb.HttpResponse{Data: `{"code":1005,"data":null}`}
	success := &pb.HttpResponse{Data: `{"data":{"result":"success"}}`}
	for _, tc := range []struct {
		name    string
		replies []*pb.HttpResponse
		want    error
		checks  int
	}{
		{"pending then confirmed", []*pb.HttpResponse{pending, {Code: 1005}, {Data: `{"data":{"result":"ensure"}}`}, success}, nil, 4},
		{"no success on nonzero code", []*pb.HttpResponse{{Data: `{"code":1005,"data":{"result":"success"}}`}, success}, nil, 2},
		{"explicit alert", []*pb.HttpResponse{{Data: `{"code":1005,"action":"alert","message":"private"}`}, success}, serviceCode(1005), 1},
		{"explicit denial with code", []*pb.HttpResponse{{Data: `{"code":1005,"data":{"result":"denied"}}`}, success}, errScanDenied, 1},
		{"access denied", []*pb.HttpResponse{{Data: `{"code":403}`}, success}, serviceCode(403), 1},
		{"denied after pending", []*pb.HttpResponse{pending, {Data: `{"data":{"result":"denied"}}`}, success}, errScanDenied, 2},
		{"cancelled", []*pb.HttpResponse{{Data: `{"data":{"result":"cancelled"}}`}, success}, errScanDenied, 1},
		{"outer pending empty data", []*pb.HttpResponse{{Code: 1005, Data: "null"}, {Code: 1005, Data: `{"data":null}`}, success}, nil, 3},
		{"outer pending inner error", []*pb.HttpResponse{{Code: 1005, Data: `{"code":403,"message":"private","data":{"result":"success"}}`}, success}, serviceCode(403), 1},
		{"outer pending denied", []*pb.HttpResponse{{Code: 1005, Data: `{"action":"denied"}`}, success}, errScanDenied, 1},
		{"outer pending malformed", []*pb.HttpResponse{{Code: 1005, Data: "private"}, success}, errLoginFormat, 1},
		{"outer pending malformed state", []*pb.HttpResponse{{Code: 1005, Data: `{"data":{"result":42}}`}, success}, errLoginFormat, 1},
		{"inner pending malformed state", []*pb.HttpResponse{{Data: `{"code":1005,"data":"private"}`}, success}, errLoginFormat, 1},
		{"unknown action", []*pb.HttpResponse{{Data: `{"action":"private","data":{"result":"success"}}`}, success}, errLoginFormat, 1},
		{"unknown result", []*pb.HttpResponse{{Code: 1005, Data: `{"data":{"result":"private"}}`}, success}, errLoginFormat, 1},
		{"missing result", []*pb.HttpResponse{{Data: `{"data":{}}`}, success}, errLoginFormat, 1},
		{"pending deadline", []*pb.HttpResponse{pending}, context.DeadlineExceeded, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scanService{fakeService: &fakeService{}, replies: tc.replies}
				c := &Client{rpc: s, version: "3.3.24", build: "10013"}
				ctx, cancel := context.WithTimeout(t.Context(), 11*time.Second)
				defer cancel()
				count := 0
				err := c.Login(ctx, "example", func([]byte) { count++ })
				if !errors.Is(err, tc.want) || (err != nil && strings.Contains(err.Error(), "private")) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
				if tc.want == errLoginFormat && err.Error() != "等待扫码确认失败，飞连登录响应格式异常" {
					t.Fatalf("unexpected format error: %v", err)
				}
				if s.scene != "feilian" || count != 1 || s.tokens != 1 || s.checks != tc.checks {
					t.Fatalf("scene=%q qr=%d tokens=%d checks=%d", s.scene, count, s.tokens, s.checks)
				}
			})
		})
	}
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
