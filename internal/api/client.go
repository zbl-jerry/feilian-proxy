package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	base, token string
	http        *http.Client
}

func NewClient(port int, token string) *Client {
	return &Client{base: fmt.Sprintf("http://127.0.0.1:%d/api/v1", port), token: token,
		http: &http.Client{
			Transport:     &http.Transport{Proxy: nil, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 30 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}}
}

func (c *Client) request(ctx context.Context, method, path string, in any) (*http.Response, error) {
	if c.token == "" || !strings.HasPrefix(path, "/") {
		return nil, errors.New("需要管理令牌和有效的 API 路径")
	}
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if path == "/events" {
		req.Header.Set("Accept", "text/event-stream")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		var info struct{ Error string }
		if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&info) == nil && info.Error != "" {
			return nil, errors.New(strings.ReplaceAll(info.Error, c.token, "[redacted]"))
		}
		return nil, fmt.Errorf("Agent HTTP %d", res.StatusCode)
	}
	return res, nil
}

func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	res, err := c.request(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	const maxSize = 4 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, maxSize+1))
	if err != nil {
		return err
	}
	if len(b) > maxSize {
		return errors.New("Agent 响应过大")
	}
	if out == nil {
		return nil
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = b
		return nil
	}
	return json.Unmarshal(b, out)
}

// Watch streams invalidations only. The caller refreshes its snapshot and
// controls retry/backoff when the agent restarts.
func (c *Client) Watch(ctx context.Context, changed func()) error {
	res, err := c.request(ctx, http.MethodGet, "/events", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		if strings.HasPrefix(lines.Text(), "data:") {
			changed()
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := lines.Err(); err != nil {
		return err
	}
	return io.EOF
}
