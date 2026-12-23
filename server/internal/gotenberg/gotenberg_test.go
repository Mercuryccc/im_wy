package gotenberg

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// convert 用内容 doc 转换一次，返回读到的 PDF。
func convert(ctx context.Context, c *Client, ext string, doc []byte) (string, error) {
	var out bytes.Buffer
	err := c.Convert(ctx, ext, int64(len(doc)), func(w io.Writer) error {
		_, err := w.Write(doc)
		return err
	}, func(r io.Reader) error {
		_, err := io.Copy(&out, r)
		return err
	})
	return out.String(), err
}

func TestConvert(t *testing.T) {
	doc := bytes.Repeat([]byte("内容"), 1<<20)
	var handler http.HandlerFunc
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler(w, r) }))
	defer srv.Close()
	c := New(srv.URL + "/")
	ctx := context.Background()

	handler = func(w http.ResponseWriter, r *http.Request) {
		f, h, err := r.FormFile("files")
		if err != nil || r.Method != "POST" || r.URL.Path != "/forms/libreoffice/convert" || h.Filename != "document.docx" || r.ContentLength <= 0 {
			t.Errorf("请求 = %s %s %+v，长度 %d，%v", r.Method, r.URL, h, r.ContentLength, err)
			return
		}
		if got, _ := io.ReadAll(f); !bytes.Equal(got, doc) {
			t.Errorf("收到 %d 字节，应为 %d", len(got), len(doc))
		}
		_, _ = io.WriteString(w, "%PDF-1.7 转好了")
	}
	if got, err := convert(ctx, c, "docx", doc); err != nil || got != "%PDF-1.7 转好了" {
		t.Fatalf("转换 = %q, %v", got, err)
	}

	status := func(code int, msg string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			http.Error(w, msg, code)
		}
	}
	handler = status(400, "The document 'document.docx' is password-protected.")
	if _, err := convert(ctx, c, "docx", doc); !errors.Is(err, ErrDocument) || !strings.Contains(err.Error(), "password-protected") {
		t.Errorf("400 = %v", err)
	}
	handler = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "busy", http.StatusTooManyRequests) } // 不读完请求体就回应
	var se *StatusError
	if _, err := convert(ctx, c, "docx", doc); err == nil || errors.Is(err, ErrDocument) || errors.Is(err, ErrTimeout) {
		t.Errorf("429 = %v", err)
	}
	for code, h := range map[int]http.HandlerFunc{500: status(500, "crashed"), 503: status(503, "time limit"),
		302: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) }} {
		handler = h
		if _, err := convert(ctx, c, "docx", []byte("x")); !errors.As(err, &se) || se.Status != code {
			t.Errorf("%d = %v", code, err)
		}
	}
	handler = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") }
	if got, err := convert(ctx, c, "docx", []byte("x")); err == nil || errors.Is(err, ErrDocument) || got != "" {
		t.Errorf("不是 PDF = %q, %v", got, err)
	}
	handler = func(w http.ResponseWriter, _ *http.Request) { // 传到一半断开
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "%PDF-1.7")
	}
	if _, err := convert(ctx, c, "docx", []byte("x")); err == nil {
		t.Error("PDF 不完整时应报错")
	}

	// 读原文件出错：原样返回，不当成 Gotenberg 的问题
	handler = status(400, "bad form")
	broken := errors.New("磁盘坏了")
	err := c.Convert(ctx, "docx", 100, func(w io.Writer) error {
		_, _ = w.Write([]byte("一半"))
		return broken
	}, func(io.Reader) error { return nil })
	if !errors.Is(err, broken) {
		t.Errorf("读原文件出错 = %v", err)
	}
}

func TestConvertTimeout(t *testing.T) {
	slow := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(60 * time.Millisecond)
		http.Error(w, "time limit", http.StatusServiceUnavailable)
	}
	hang := func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
	for name, h := range map[string]http.HandlerFunc{"Gotenberg 报超时": slow, "一直不回应": hang} {
		srv := httptest.NewServer(h)
		c := New(srv.URL)
		c.timeout = 50 * time.Millisecond
		if name == "一直不回应" {
			c.timeout -= grace // 客户端总共只等 50 毫秒
		}
		if _, err := convert(context.Background(), c, "docx", []byte("x")); !errors.Is(err, ErrTimeout) {
			t.Errorf("%s = %v", name, err)
		}
		srv.Close()
	}

	// 调用方自己取消（im-worker 退出）不算转换超时
	srv := httptest.NewServer(http.HandlerFunc(hang))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := convert(ctx, New(srv.URL), "docx", nil); err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("调用方取消 = %v", err)
	}
	if _, err := convert(context.Background(), New("http://127.0.0.1:1"), "docx", []byte("x")); err == nil || errors.Is(err, ErrDocument) || errors.Is(err, ErrTimeout) {
		t.Errorf("连不上 = %v", err)
	}
}
