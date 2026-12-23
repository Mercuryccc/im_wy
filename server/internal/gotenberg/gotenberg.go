// Package gotenberg 把 Office 文档交给 Gotenberg（封装 LibreOffice）转成 PDF（技术设计「Office 转换」）。
package gotenberg

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// Timeout 是单个转换的时限，和 Gotenberg 的启动参数 --api-timeout 一致。它从收到请求算起，含上传文件的时间；
// LibreOffice 一次只转一个，前面有别的转换时等待的时间也算在内，所以不要同时发多个请求。
const Timeout = 120 * time.Second

// grace 是客户端比 Gotenberg 多等的时间，让超时由 Gotenberg 报出来（它会停掉这次转换）。
const grace = 10 * time.Second

var (
	// ErrDocument 是文档本身的问题：已损坏、加了密码、格式和扩展名不符，重试也不会好。
	ErrDocument = errors.New("gotenberg: 文档转换不了")
	// ErrTimeout 是转换超过了时限。
	ErrTimeout = errors.New("gotenberg: 转换超时")
)

// StatusError 是 Gotenberg 返回的其他错误状态。
type StatusError struct {
	Status int
	Msg    string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("gotenberg: 返回 %d：%s", e.Status, e.Msg)
}

// Client 是 Gotenberg 的客户端，可并发使用。
type Client struct {
	url     string
	http    *http.Client
	timeout time.Duration
}

// New 返回连到 base（如 http://127.0.0.1:3000）的客户端。请求不经代理，也不跟随跳转：文档明文只发给 Gotenberg。
func New(base string) *Client {
	return &Client{url: strings.TrimSuffix(base, "/") + "/forms/libreoffice/convert", timeout: Timeout,
		http: &http.Client{
			Transport:     &http.Transport{Proxy: nil, MaxIdleConns: 2, IdleConnTimeout: time.Minute},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}}
}

// Convert 把一份 size 字节的文档转成 PDF。ext 是文档的扩展名（小写、不带点），Gotenberg 按它判断能不能转；
// write 写出文档内容，read 读转换出来的 PDF，两边都是边读边传，不在内存里放整个文件。
// 文档本身转不了时返回 ErrDocument，超时返回 ErrTimeout，其他错误（连不上、服务出错、读写出错）可以重试。
func (c *Client) Convert(ctx context.Context, ext string, size int64, write func(io.Writer) error, read func(io.Reader) error) error {
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	if _, err := mw.CreateFormFile("files", "document."+ext); err != nil { // 不发原文件名，它会出现在 Gotenberg 的日志里
		return err
	}
	head := form.Len()
	if err := mw.Close(); err != nil {
		return err
	}

	start := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout+grace)
	defer cancel()
	pr, pw := io.Pipe()
	body := io.MultiReader(bytes.NewReader(form.Bytes()[:head]), pr, bytes.NewReader(form.Bytes()[head:]))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.url, struct {
		io.Reader
		io.Closer
	}{body, pr})
	if err != nil {
		return err
	}
	req.ContentLength = int64(form.Len()) + size
	req.Header.Set("Content-Type", mw.FormDataContentType())

	written := make(chan error, 1)
	go func() {
		err := write(pw)
		_ = pw.CloseWithError(err)
		written <- err
	}()
	resp, err := c.http.Do(req) //nolint:gosec // 地址来自配置
	if err == nil {
		defer func() { _ = resp.Body.Close() }()
	}
	_ = pr.Close() // 没读完就返回时，让 write 停下
	if werr := <-written; werr != nil && !errors.Is(werr, io.ErrClosedPipe) {
		return werr // 读原文件出错，不是 Gotenberg 的问题
	}
	if err == nil {
		err = c.result(resp, time.Since(start), read)
	}
	if err != nil && ctx.Err() == nil && reqCtx.Err() != nil {
		return ErrTimeout
	}
	return err
}

func (c *Client) result(resp *http.Response, took time.Duration, read func(io.Reader) error) error {
	if resp.StatusCode == http.StatusOK {
		br := bufio.NewReader(resp.Body)
		if magic, err := br.Peek(5); err != nil || string(magic) != "%PDF-" {
			return errors.Join(fmt.Errorf("gotenberg: 返回的不是 PDF：%q", magic), err)
		}
		return read(br)
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
	e := &StatusError{Status: resp.StatusCode, Msg: strings.TrimSpace(string(msg))}
	switch {
	case resp.StatusCode == http.StatusBadRequest:
		return fmt.Errorf("%w：%s", ErrDocument, e.Msg)
	case resp.StatusCode == http.StatusServiceUnavailable && took >= c.timeout: // 没到时限的 503 是服务的问题或参数没配对
		return ErrTimeout
	}
	return e
}
