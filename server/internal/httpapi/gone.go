package httpapi

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/gin-gonic/gin"
)

const (
	ctxBody = "httpapi.body"
	ctxGone = "httpapi.gone"
)

// StatusClientGone 是客户端没等响应就断开的请求在访问日志里的状态，和 nginx 的用法一样；对方已经收不到了。
const StatusClientGone = 499

// ClientGone 判断是不是客户端自己断开了（刷新页面、取消上传、下载到一半取消），是的话在访问日志里记成 499，带上 err，返回 true：
// 不用再写响应，也不用记 ERROR。处理请求出了错、准备回 500 时先调它；有状态和错误码的业务错误照常回，不用调。
func ClientGone(c *gin.Context, err error) bool {
	if !errors.Is(c.Request.Context().Err(), context.Canceled) {
		return false
	}
	if body, ok := c.Value(ctxBody).(*timedBody); ok && body.late {
		return false
	}
	c.Set(ctxGone, err)
	c.Status(StatusClientGone) // 已经发出去一部分的改不了，访问日志按 ctxGone 记
	c.Abort()
	return true
}

// timedBody 记下请求体有没有到时间还没收完（BodyWithin）：那是我们断开的，net/http 一样会取消请求。
type timedBody struct {
	io.ReadCloser
	late bool
}

func (b *timedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.late = b.late || errors.Is(err, os.ErrDeadlineExceeded)
	return n, err
}

func watchBody(c *gin.Context) {
	if c.Request.ContentLength != 0 {
		b := &timedBody{ReadCloser: c.Request.Body}
		c.Request.Body = b
		c.Set(ctxBody, b)
	}
}
