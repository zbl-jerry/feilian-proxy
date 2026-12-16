package corplink

import (
	"context"
	"encoding/json"
	"errors"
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

// relay keeps the authenticated session inside the vendor daemon.
func (c *Client) relay(ctx context.Context, req *pb.HttpRequest, data any) error {
	r, err := c.rpc.Http(ctx, req)
	if err := check(r.GetCode(), err); err != nil {
		return err
	}
	var envelope struct {
		Code int32
		Data json.RawMessage
	}
	if json.Unmarshal([]byte(r.Data), &envelope) != nil {
		return errors.New("飞连登录响应格式异常")
	}
	if err := check(envelope.Code, nil); err != nil {
		return err
	}
	if json.Unmarshal(envelope.Data, data) != nil {
		return errors.New("飞连登录数据格式异常")
	}
	return nil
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

func (c *Client) Login(ctx context.Context, company string, qr func([]byte)) error {
	company = strings.TrimSpace(company)
	if company == "" || qr == nil {
		return errors.New("需要公司代码和二维码接收器")
	}
	// Avoid changing company information on an existing session.
	if _, err := c.Nodes(ctx); !errors.Is(err, api.ErrLoginRequired) {
		return err
	}
	base, err := c.company(ctx, company)
	if err != nil {
		return err
	}
	if _, err := c.Nodes(ctx); !errors.Is(err, api.ErrLoginRequired) {
		return err
	}
	for range 10 {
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
		png, err := qrcode.Encode(verify.JoinPath("/api/token/verify/view").String(), qrcode.Low, 384)
		if err != nil {
			return errors.New("生成二维码失败")
		}
		qr(png)
		req := &pb.HttpRequest{Method: "GET", Url: verify.JoinPath("/api/login/token/check").String()}
		expires := time.Now().Add(time.Minute)
		for time.Now().Before(expires) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			var state struct{ Result string }
			if err := c.relay(ctx, req, &state); err != nil {
				return err
			}
			if state.Result == "success" {
				return nil
			}
			if state.Result == "expired" {
				break
			}
			if state.Result == "denied" || state.Result == "cancelled" {
				return errors.New("扫码未获授权")
			}
		}
	}
	return errors.New("扫码已超时，请重新登录")
}
