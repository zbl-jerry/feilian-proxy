package agent

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"feilian-proxy/internal/api"
)

type Control interface {
	Snapshot() api.Status
	Nodes(context.Context) ([]api.Node, error)
	QR() []byte
	Logs() []string
	Diagnostics(context.Context) []string
	Changed() <-chan struct{}
	Action(context.Context, string, any) error
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func failHTTP(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func Handler(control Control, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) { events(w, r, control) })
	mux.HandleFunc("GET /api/v1/login/qr.png", func(w http.ResponseWriter, r *http.Request) {
		data := control.QR()
		if len(data) == 0 {
			failHTTP(w, 404, "二维码尚未就绪")
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(data)
	})
	for _, path := range []string{"status", "health", "nodes", "login", "config", "logs", "diagnostics"} {
		mux.HandleFunc("GET /api/v1/"+path, func(w http.ResponseWriter, r *http.Request) {
			var result any
			switch path {
			case "status", "health":
				result = control.Snapshot()
			case "config":
				result = control.Snapshot().Config
			case "login":
				result = map[string]string{"login": control.Snapshot().Login}
			case "logs":
				result = control.Logs()
			case "diagnostics":
				result = control.Diagnostics(r.Context())
			case "nodes":
				nodes, err := control.Nodes(r.Context())
				if err != nil {
					failHTTP(w, 503, "节点不可用，请检查登录和服务状态")
					return
				}
				result = nodes
			}
			writeJSON(w, 200, result)
		})
	}
	for route, action := range map[string]string{
		"POST /api/v1/login/start": "login", "POST /api/v1/login/cancel": "cancel",
		"POST /api/v1/logout": "logout", "POST /api/v1/vpn/connect": "connect",
		"POST /api/v1/vpn/disconnect": "disconnect", "POST /api/v1/vpn/reconnect": "reconnect",
		"POST /api/v1/service/restart": "restart", "PUT /api/v1/config": "config",
	} {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			arg, ok := actionArg(w, r, action)
			if !ok {
				return
			}
			if err := control.Action(r.Context(), action, arg); err != nil {
				failHTTP(w, 409, strings.ReplaceAll(err.Error(), token, "[redacted]"))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	bearer := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if len(token) < 32 || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), bearer) != 1 {
			failHTTP(w, 401, "管理令牌无效")
			return
		}
		if len(r.Header.Values("Origin")) != 0 || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			failHTTP(w, 403, "禁止跨域请求")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func actionArg(w http.ResponseWriter, r *http.Request, action string) (any, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		failHTTP(w, 413, "请求体过大或读取失败")
		return nil, false
	}
	if action != "login" && action != "config" && action != "connect" {
		if len(b) > 0 {
			failHTTP(w, 400, "不接受请求体")
			return nil, false
		}
		return nil, true
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		failHTTP(w, 415, "请提交 JSON")
		return nil, false
	}
	var login struct {
		Company string `json:"company"`
	}
	var node api.Node
	var config api.Config
	var value any
	switch action {
	case "login":
		value = &login
	case "connect":
		value = &node
	case "config":
		value = &config
	}
	b = bytes.TrimSpace(b)
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if len(b) == 0 || b[0] != '{' || dec.Decode(value) != nil || dec.Decode(new(any)) != io.EOF {
		failHTTP(w, 400, "无效的 JSON 请求")
		return nil, false
	}
	switch action {
	case "login":
		company := strings.TrimSpace(login.Company)
		if company == "" {
			failHTTP(w, 400, "缺少公司代码")
			return nil, false
		}
		return company, true
	case "connect":
		return node, true
	default:
		return config, true
	}
}

// Give each subscriber one invalidation after connecting, then collapse bursts.
func events(w http.ResponseWriter, r *http.Request, c Control) {
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	payload := "data: changed\n\n"
	for {
		changed := c.Changed()
		rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(w, payload); err != nil || rc.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			payload = ": heartbeat\n\n"
		case <-changed:
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
				payload = "data: changed\n\n"
			}
		}
	}
}
