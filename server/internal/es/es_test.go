package es

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fake 起一个假的 Elasticsearch，用固定的状态和响应体回答，并记下最后一个请求。
func fake(t *testing.T, status int, body string) (*Client, *http.Request, *string) {
	t.Helper()
	var last http.Request
	var got string
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last, got = *r, string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(hs.Close)
	return New(hs.URL+"/", "elastic", "pw"), &last, &got
}

func TestDo(t *testing.T) {
	c, req, body := fake(t, 200, `{"status":"green"}`)
	var out struct{ Status string }
	if err := c.Do(context.Background(), "POST", "/x?y=1", map[string]int{"a": 1}, &out); err != nil || out.Status != "green" {
		t.Fatalf("Do = %v, %+v", err, out)
	}
	user, pw, _ := req.BasicAuth()
	if req.URL.String() != "/x?y=1" || *body != `{"a":1}` || user != "elastic" || pw != "pw" {
		t.Errorf("请求 %s %s，认证 %s", req.URL, *body, user)
	}
}

// 错误里不能带出字段内容和关键词。
func TestErrorsHideContent(t *testing.T) {
	const content = "张三的工资"
	c, _, _ := fake(t, 400, `{"error":{"type":"search_phase_execution_exception","reason":"`+content+`","root_cause":[{"type":"parsing_exception","reason":"`+content+`"}]},"status":400}`)
	err := c.Do(context.Background(), "GET", "/", nil, nil)
	if !IsStatus(err, 400) || strings.Contains(err.Error(), content) || !strings.Contains(err.Error(), "parsing_exception") {
		t.Errorf("err = %v", err)
	}
	c, _, _ = fake(t, 200, content)
	if err := c.Do(context.Background(), "GET", "/", nil, &struct{}{}); err == nil || strings.Contains(err.Error(), content) {
		t.Errorf("响应不是 JSON：err = %v", err)
	}
}

func TestUnavailable(t *testing.T) {
	for status, want := range map[int]bool{401: true, 429: true, 503: true, 400: false, 403: false, 404: false, 500: false} {
		c, _, _ := fake(t, status, `{}`)
		if err := c.Ping(context.Background()); errors.Is(err, ErrUnavailable) != want {
			t.Errorf("状态 %d：err = %v，算作不可用应为 %v", status, err, want)
		}
	}
	c, _, _ := fake(t, 401, `{"error":{"type":"security_exception"},"status":401}`)
	if err := c.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "口令不对，或者刚启动") {
		t.Errorf("401：err = %v，应当写明可能的原因", err)
	}
	hs := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer hs.Close()
	c = New(hs.URL, "", "")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Ping(ctx); !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("没按时响应：err = %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if err := c.Ping(ctx); errors.Is(err, ErrUnavailable) || !errors.Is(err, context.Canceled) {
		t.Errorf("调用方取消：err = %v", err)
	}
	hs.CloseClientConnections()
	hs.Close()
	if err := c.Ping(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("连不上：err = %v", err)
	}
}

func TestBulk(t *testing.T) {
	c, _, body := fake(t, 200, `{"items":[{"index":{"status":201}},{"index":{"status":409,"error":{"type":"version_conflict_engine_exception"}}},
		{"delete":{"status":404}},{"delete":{"status":404,"error":{"type":"index_not_found_exception"}}},
		{"index":{"status":400,"error":{"type":"document_parsing_exception","reason":"正文"}}},{"index":{"status":429,"error":{"type":"es_rejected_execution_exception"}}}]}`)
	doc := map[string]string{"text": "<a> & b"}
	errs, err := c.Bulk(context.Background(), []Op{{"i", "1", 1, doc}, {"i", "2", 1, doc}, {"i", "3", 2, nil}, {"没有", "4", 2, nil}, {"i", "5", 1, doc}, {"i", "6", 1, doc}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, false, false, true, true, true} {
		if (errs[i] != nil) != want {
			t.Errorf("第 %d 项：err = %v", i+1, errs[i])
		}
	}
	if strings.Contains(errs[4].Error(), "正文") || !errors.Is(errs[5], ErrUnavailable) {
		t.Errorf("errs = %v", errs)
	}
	lines := strings.Split(strings.TrimSuffix(*body, "\n"), "\n")
	var meta struct {
		Index map[string]any `json:"index"`
	}
	if len(lines) != 10 || json.Unmarshal([]byte(lines[0]), &meta) != nil || meta.Index["version_type"] != "external_gte" || lines[1] != `{"text":"<a> & b"}` {
		t.Errorf("请求体不对：%s", *body)
	}
	if errs, err := c.Bulk(context.Background(), nil); errs != nil || err != nil {
		t.Errorf("空的一批 = %v, %v", errs, err)
	}
	if _, err := c.Bulk(context.Background(), []Op{{"i", "1", 1, doc}}); err == nil {
		t.Error("结果数对不上时应报错")
	}
}
