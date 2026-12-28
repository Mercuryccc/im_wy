// Package es 是 Elasticsearch 的客户端：直接用标准库的 HTTP 调，只做本项目要用的几个操作。
//
// Elasticsearch 的错误说明会带出字段内容（例如解析失败时的“Preview of field's value”）和关键词，
// 而日志里不能有消息正文，所以这里的错误只留 HTTP 状态和错误类型，不留说明文字。
package es

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// ErrUnavailable 是 Elasticsearch 连不上、没按时响应、太忙或不认口令；稍后可以重试。
var ErrUnavailable = errors.New("elasticsearch 不可用")

// StatusError 是 Elasticsearch 返回的失败响应。
type StatusError struct {
	Status int
	Type   string // 错误类型，如 index_not_found_exception
}

func (e *StatusError) Error() string {
	if e.Status == http.StatusUnauthorized {
		return fmt.Sprintf("elasticsearch 返回 401 %s：口令不对，或者刚启动", e.Type)
	}
	return fmt.Sprintf("elasticsearch 返回 %d %s", e.Status, e.Type)
}

// Is 让忙和网关错误（429、502、503、504）算作 ErrUnavailable。401 也算：刚启动时存用户的索引还没恢复，对的口令也不认，
// 和口令配错了分不出来，配错的写在日志里。
func (e *StatusError) Is(target error) bool {
	if target != ErrUnavailable {
		return false
	}
	switch e.Status {
	case http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// IsStatus 报告 err 是不是状态为 status 的失败响应。
func IsStatus(err error, status int) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == status
}

// Client 是 Elasticsearch 客户端，可并发使用。
type Client struct {
	url, user, password string
	http                *http.Client
}

// dialTimeout 是连接的超时：机器不可达时尽快报不可用，会话内搜索好退回 MySQL。响应的超时由调用方的 ctx 定。
const dialTimeout = time.Second

// New 返回客户端；不在这里连接。url 如 http://127.0.0.1:9200；password 为空时不带认证（只有测试这样用）。
func New(url, user, password string) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // 都在本机的容器网络里
	tr.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	tr.MaxIdleConnsPerHost = 32
	return &Client{url: strings.TrimRight(url, "/"), user: user, password: password, http: &http.Client{Transport: tr}}
}

// Do 发一个请求，把 JSON 响应解析到 out（可为 nil）。body 为 nil 时没有请求体，[]byte 按 NDJSON 原样发，其余序列化成 JSON。
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	typ := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		rd, typ = bytes.NewReader(b), "application/x-ndjson"
	default:
		data, err := json.Marshal(b)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", typ)
	if c.password != "" {
		req.SetBasicAuth(c.user, c.password)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return unavailable(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return unavailable(ctx, err)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal(data, &e) // 不是 JSON 时没有类型
		return &StatusError{Status: resp.StatusCode, Type: errorType(e.Error)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("elasticsearch 的响应不是预期的 JSON") // 不带原错误：里面可能有响应内容
	}
	return nil
}

// unavailable 包装请求没完成的错误；调用方自己取消的原样返回。
func unavailable(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return fmt.Errorf("%w：%w", ErrUnavailable, err)
}

// errorType 取错误对象里的 type。整个搜索失败时外层是 search_phase_execution_exception，真正的原因在 root_cause 里，一并带上。
func errorType(raw json.RawMessage) string {
	var e struct {
		Type      string `json:"type"`
		RootCause []struct {
			Type string `json:"type"`
		} `json:"root_cause"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return ""
	}
	if len(e.RootCause) > 0 && e.RootCause[0].Type != e.Type {
		return e.Type + "（" + e.RootCause[0].Type + "）"
	}
	return e.Type
}

// Ping 检查能不能连上。
func (c *Client) Ping(ctx context.Context) error {
	return c.Do(ctx, http.MethodGet, "/_cluster/health?filter_path=status", nil, nil)
}

// Op 是批量写入里的一项。
type Op struct {
	Index string
	ID    string
	// Version 是文档内容的版本，只增不减：比索引里已有的小时不写，所以先后到达的旧内容不会盖掉新内容。
	Version int64
	// Doc 是整份文档；nil 表示删除。
	Doc any
}

// Bulk 批量写入，返回和 ops 一一对应的结果（nil 是写好了，含已有更新的版本、要删的本来就没有）。
// 第二个返回值是整个请求的失败，这时没有逐项结果。
func (c *Client) Bulk(ctx context.Context, ops []Op) ([]error, error) {
	if len(ops) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // Encode 自带换行
	enc.SetEscapeHTML(false)
	for _, op := range ops {
		meta := map[string]any{"_index": op.Index, "_id": op.ID, "version": op.Version, "version_type": "external_gte"}
		action := "index"
		if op.Doc == nil {
			action = "delete"
		}
		if err := enc.Encode(map[string]any{action: meta}); err != nil {
			return nil, err
		}
		if op.Doc != nil {
			if err := enc.Encode(op.Doc); err != nil {
				return nil, err
			}
		}
	}
	var res struct {
		Items []map[string]struct {
			Status int             `json:"status"`
			Error  json.RawMessage `json:"error"`
		} `json:"items"`
	}
	if err := c.Do(ctx, http.MethodPost, "/_bulk?filter_path=items.*.status,items.*.error", buf.Bytes(), &res); err != nil {
		return nil, err
	}
	if len(res.Items) != len(ops) {
		return nil, fmt.Errorf("elasticsearch 批量写入返回 %d 项结果，应为 %d 项", len(res.Items), len(ops))
	}
	errs := make([]error, len(ops))
	for i, item := range res.Items {
		for _, r := range item { // 只有一个键：index 或 delete
			switch {
			case r.Status < 300, r.Status == http.StatusConflict:
			case r.Status == http.StatusNotFound && ops[i].Doc == nil && len(r.Error) == 0: //nolint:gosec // 上面已核对过两边一样长
			default:
				errs[i] = &StatusError{Status: r.Status, Type: errorType(r.Error)}
			}
		}
	}
	return errs, nil
}
