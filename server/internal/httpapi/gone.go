package httpapi

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	ctxGone      = "httpapi.gone"
	ctxBodyUntil = "httpapi.body_until" // 请求体要在什么时候之前收完，见 BodyWithin
)

// StatusClientGone 是客户端没等响应就断开的请求在访问日志里的状态，和 nginx 的用法一样；对方已经收不到了。
const StatusClientGone = 499

// ClientGone 判断是不是客户端自己断开了（刷新页面、取消上传、下载到一半取消），是的话在访问日志里记成 499，带上 err，返回 true：
// 不用再写响应，也不用记 ERROR。处理请求出了错、准备回 500 时先调它；有状态和错误码的业务错误照常回，不用调。
//
// 请求体到时间没收完，是我们断开的，net/http 一样会取消请求，所以过了期限的都不算。请求体早就收完、处理到期限以后对方才断开的分不出来，
// 也不算，很少见。不能为了分清这两种去包装 c.Request.Body：net/http 写响应头时按它的类型决定要不要先收剩下的内容（Go 1.25），
// 换了类型，带 Expect: 100-continue 的客户端就等不到答复。
func ClientGone(c *gin.Context, err error) bool {
	if !errors.Is(c.Request.Context().Err(), context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) { // 我们先超时，对方后来才断开的
		return false
	}
	if until := c.GetTime(ctxBodyUntil); !until.IsZero() && !time.Now().Before(until) {
		return false
	}
	c.Set(ctxGone, err)
	c.Status(StatusClientGone) // 已经发出去一部分的改不了，访问日志按 ctxGone 记
	c.Abort()
	return true
}
