package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"feilian-proxy/internal/api"
)

func main() {
	path := flag.String("token-file", "", "只允许当前用户读取的管理令牌文件")
	port := flag.Int("port", 9090, "本机 Agent 管理端口")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, `feilianctl -token-file FILE [-port PORT] COMMAND
  status | nodes | diagnostics | logs | config | watch
  login COMPANY | qr NEW_FILE.png | cancel | logout
  connect NODE_JSON | disconnect | reconnect | restart
  set-config CONFIG_JSON`)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *path == "" || flag.NArg() == 0 || *port < 1 || *port > 65535 {
		flag.Usage()
		os.Exit(2)
	}
	token, err := readToken(*path)
	if err == nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		err = run(ctx, api.NewClient(*port, token), flag.Args(), os.Stdout)
		stop()
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func readToken(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return "", errors.New("令牌文件必须为私有普通文件（建议 chmod 600）")
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	token := strings.TrimSpace(string(b))
	if err != nil || len(b) > 4096 || token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("管理令牌格式无效")
	}
	return token, nil
}

func run(ctx context.Context, c *api.Client, args []string, w io.Writer) error {
	if len(args) == 0 {
		return errors.New("缺少命令")
	}
	cmd := args[0]
	wantsArg := cmd == "login" || cmd == "connect" || cmd == "set-config" || cmd == "qr"
	if (wantsArg && len(args) != 2) || (!wantsArg && len(args) != 1) {
		return errors.New("参数数量错误，请查看 -help")
	}
	method, path := "GET", "/"+cmd
	var in, out any
	switch cmd {
	case "status":
		out = &api.Status{}
	case "nodes":
		out = &[]api.Node{}
	case "diagnostics", "logs":
		out = &[]string{}
	case "config":
		out = &api.Config{}
	case "login":
		method, path, in = "POST", "/login/start", map[string]string{"company": args[1]}
	case "cancel":
		method, path = "POST", "/login/cancel"
	case "logout":
		method = "POST"
	case "connect":
		node := new(api.Node)
		if err := json.Unmarshal([]byte(args[1]), node); err != nil {
			return errors.New("节点 JSON 格式错误")
		}
		method, path, in = "POST", "/vpn/connect", node
	case "disconnect", "reconnect":
		method, path = "POST", "/vpn/"+cmd
	case "restart":
		method, path = "POST", "/service/restart"
	case "set-config":
		config := new(api.Config)
		if err := json.Unmarshal([]byte(args[1]), config); err != nil {
			return errors.New("配置 JSON 格式错误")
		}
		method, path, in = "PUT", "/config", config
	case "watch":
		return c.Watch(ctx, func() { fmt.Fprintln(w, "changed") })
	case "qr":
		var data []byte
		if err := c.Call(ctx, "GET", "/login/qr.png", nil, &data); err != nil {
			return err
		}
		f, err := os.OpenFile(args[1], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(args[1])
		}
		return err
	default:
		return errors.New("未知命令，请查看 -help")
	}
	if err := c.Call(ctx, method, path, in, out); err != nil {
		return err
	}
	if out != nil {
		return json.NewEncoder(w).Encode(out)
	}
	return nil
}
