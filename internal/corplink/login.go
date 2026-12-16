package corplink

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"strings"
	"time"

	"feilian-proxy/internal/api"
	pb "feilian-proxy/internal/corplink/proto"
	qrcode "github.com/skip2/go-qrcode"
)

type matchInfo struct {
	Name, Domain     string
	EnableSelfSigned bool   `json:"enable_self_signed"`
	SelfSignedCert   string `json:"self_signed_cert"`
	EnablePublicKey  bool   `json:"enable_public_key"`
	PublicKey        string `json:"public_key"`
}

// Only expose a known operation and error category, never the server's text.
type loginError struct {
	stage string
	cause error
}

func (e *loginError) Unwrap() error { return e.cause }
func (e *loginError) Error() string { return e.LoginMessage() }
func (e *loginError) LoginMessage() string {
	var code serviceCode
	switch {
	case errors.Is(e.cause, context.DeadlineExceeded):
		return e.stage + "超时，请稍后重试"
	case errors.As(e.cause, &code):
		return e.stage + "失败，" + code.Error()
	case errors.Is(e.cause, api.ErrLoginRequired):
		return e.stage + "失败，请重新扫码登录"
	case errors.Is(e.cause, errLoginFormat):
		return e.stage + "失败，" + errLoginFormat.Error()
	case errors.Is(e.cause, errScanDenied):
		return errScanDenied.Error()
	default:
		return e.stage + "失败，请检查公司代码和飞连服务状态"
	}
}

var errLoginFormat = errors.New("飞连登录响应格式异常")
var errScanDenied = errors.New("扫码未获授权")

type loginReply struct {
	Code   int32
	Action string
	Data   json.RawMessage
}

// Keep the authenticated session inside the vendor daemon. Polling needs the
// action as well as the code, since an explicit alert stops the login.
func (c *Client) loginRequest(ctx context.Context, req *pb.HttpRequest) (loginReply, error) {
	var reply loginReply
	r, err := c.rpc.Http(ctx, req)
	if err != nil {
		return reply, err
	}
	outer := check(r.GetCode(), nil)
	if outer != nil && (!errors.Is(outer, scanPending) || strings.TrimSpace(r.GetData()) == "") {
		return reply, outer
	}
	if json.Unmarshal([]byte(r.GetData()), &reply) != nil {
		return reply, errLoginFormat
	}
	if err := check(reply.Code, nil); err != nil {
		return reply, err
	}
	return reply, outer
}

func (c *Client) relay(ctx context.Context, req *pb.HttpRequest, data any) error {
	reply, err := c.loginRequest(ctx, req)
	if err != nil {
		return err
	}
	if json.Unmarshal(reply.Data, data) != nil {
		return errors.New("飞连登录数据格式异常")
	}
	return nil
}

const scanPending = serviceCode(1005)

// 3.3.24 can return 1005 on the first poll before the phone has scanned.
// Only retry it here, and never accept a nonzero code as a successful login.
func (c *Client) checkScan(ctx context.Context, req *pb.HttpRequest) (string, error) {
	reply, err := c.loginRequest(ctx, req)
	if err != nil && (!errors.Is(err, scanPending) || reply.Action == "alert") {
		return "", err
	}
	switch reply.Action {
	case "alert", "denied", "cancelled":
		return "", errScanDenied
	case "":
	default:
		return "", errLoginFormat
	}
	if err != nil && (len(reply.Data) == 0 || string(reply.Data) == "null") {
		return "pending", nil
	}
	var state struct{ Result string }
	if json.Unmarshal(reply.Data, &state) != nil {
		return "", errLoginFormat
	}
	switch state.Result {
	case "alert", "denied", "cancelled":
		return "", errScanDenied
	case "expired":
		return "expired", nil
	case "ensure", "pending", "success":
		if err != nil {
			return "pending", nil
		}
		return state.Result, nil
	default:
		return "", errLoginFormat
	}
}

func (c *Client) company(ctx context.Context, code string) (*url.URL, error) {
	body, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		return nil, err
	}
	var info matchInfo
	if err := c.relay(ctx, &pb.HttpRequest{Method: "POST", Url: "https://corplink.volcengine.cn/api/match?language=en", Data: string(body)}, &info); err != nil {
		return nil, err
	}
	base, err := url.Parse(info.Domain)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.Fragment != "" {
		return nil, errors.New("飞连公司域名无效")
	}
	r, err := c.rpc.SetCompanyInfo(ctx, &pb.CompanyInfoRequest{
		Code: code, Name: info.Name, Domain: info.Domain,
		EnableSelfSigned: info.EnableSelfSigned, SelfSignedCert: info.SelfSignedCert,
		EnablePublicKey: info.EnablePublicKey, PublicKey: info.PublicKey,
	})
	if err := check(r.GetCode(), err); err != nil {
		return nil, err
	}
	var osVersion string
	release, _ := os.ReadFile("/etc/os-release")
	for _, line := range strings.Split(string(release), "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			osVersion = strings.Trim(v, "\"")
			break
		}
	}
	base.RawQuery = url.Values{"app_version": {c.version}, "build_number": {c.build}, "language": {"en"}, "os": {"Linux"}, "os_version": {osVersion}, "brand": {""}, "model": {""}}.Encode()
	return base, nil
}

func (c *Client) Login(ctx context.Context, company string, qr func([]byte)) (err error) {
	company = strings.TrimSpace(company)
	if company == "" || qr == nil {
		return errors.New("需要公司代码和二维码接收器")
	}
	stage := "检查登录状态"
	defer func() {
		if err != nil && !errors.Is(err, context.Canceled) {
			err = &loginError{stage, err}
		}
	}()
	// Avoid changing company information on an existing session.
	if _, err := c.Nodes(ctx); !errors.Is(err, api.ErrLoginRequired) {
		return err
	}
	stage = "匹配公司信息"
	base, err := c.company(ctx, company)
	if err != nil {
		return err
	}
	stage = "确认公司登录状态"
	if _, err := c.Nodes(ctx); !errors.Is(err, api.ErrLoginRequired) {
		return err
	}
	for range 10 {
		stage = "获取扫码凭证"
		var token struct{ Token string }
		if err := c.relay(ctx, &pb.HttpRequest{Method: "GET", Url: base.JoinPath("/api/login/token").String()}, &token); err != nil {
			return err
		}
		if token.Token == "" {
			return errors.New("未收到扫码凭证")
		}
		verify := *base
		values := verify.Query()
		values.Set("token", token.Token)
		verify.RawQuery = values.Encode()
		stage = "生成二维码"
		png, err := qrcode.Encode(verify.JoinPath("/api/token/verify/view").String(), qrcode.Low, 384)
		if err != nil {
			return errors.New("生成二维码失败")
		}
		qr(png)
		stage = "等待扫码确认"
		values.Set("login_scene", "feilian")
		verify.RawQuery = values.Encode()
		req := &pb.HttpRequest{Method: "GET", Url: verify.JoinPath("/api/login/token/check").String()}
		expires := time.Now().Add(time.Minute)
		waitingLogged := false
		for time.Now().Before(expires) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			result, err := c.checkScan(ctx, req)
			if err != nil {
				return err
			}
			if result == "success" {
				return nil
			}
			if result == "expired" {
				break
			}
			if !waitingLogged {
				log.Print("[agent] 正在等待手机扫码确认")
				waitingLogged = true
			}
		}
	}
	return context.DeadlineExceeded
}
