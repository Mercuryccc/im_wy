package open

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/iprange"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 开放接口 /open/v1 共用的部分（docs/api/open.md「通用约定」「规则」）：验证令牌、应用状态、来源 IP、权限范围和频率，写响应和操作日志。

const (
	openBodyMax  = 64 << 10         // JSON 请求体上限
	openPerSec   = 50               // 每个应用每秒的请求数
	logMerge     = time.Minute      // 反复失败的合并成一条日志的时间
	touchMinimum = 10 * time.Second // 最近调用时间隔多久才更新一次，免得每次调用都写 apps
)

// mergedCodes 是合并着写日志的错误：不知道凭证的人、停不下来的脚本可以无限地造出来，而操作日志删不掉。
var mergedCodes = []string{protocol.CodeOpenInvalidCredentials, protocol.CodeRateLimited, protocol.CodeOpenReceiverRateLimited,
	protocol.CodeOpenAppDisabled, protocol.CodeIPNotAllowed, protocol.CodeOpenScopeRequired}

// rejected 是算作“被拒绝”的错误和写在摘要里的原因。
var rejected = map[string]string{
	protocol.CodeOpenAppDisabled: "应用已停用", protocol.CodeIPNotAllowed: "IP 不在白名单",
	protocol.CodeOpenScopeRequired: "缺少权限", protocol.CodeOpenReceiverNotAllowed: "接收人不允许",
}

// call 是一次开放接口调用。处理函数往里补摘要和日志的对象。
type call struct {
	*gin.Context
	ctx context.Context
	id  string            // 请求编号 X-Request-Id
	app *protocol.OpenApp // 还不知道是哪个应用时为空
	now time.Time

	event   string // 调用记录的事件
	summary string
	target  string // 日志的对象，可空
	label   string
	detail  map[string]any
}

// openAPI 登记一个开放接口。scope 是需要的权限范围，为空时不查令牌（换令牌的接口）；fn 返回状态码和响应体。
func (h *Handler) openAPI(r *gin.Engine, method, path, scope, action, event, summary string, fn func(x *call) (int, any, error)) {
	r.Handle(method, "/open/v1"+path, func(c *gin.Context) {
		x := &call{Context: c, ctx: c.Request.Context(), id: "req_" + rand.Text(), now: h.svc.now(), event: event, summary: summary, detail: map[string]any{}}
		c.Header("X-Request-Id", x.id)
		status, body, err, begun := 0, any(nil), error(nil), false
		if scope != "" {
			if err = h.svc.authenticate(x); err == nil {
				err = h.svc.admit(x, scope)
			}
		}
		if err == nil {
			begun = true
			status, body, err = fn(x)
		}
		code := ""
		if err != nil {
			status, code, body = x.failure(err)
		}
		h.svc.recordCall(x, action, status, code)
		if err != nil && x.app != nil && scope == protocol.OpenScopeFileUpload {
			x.drain(begun)
		}
		c.JSON(status, body)
	})
}

// drain 在上传失败时把剩下的文件内容收完丢掉，再返回错误：不收完就断开的话，还在发送的客户端只看到连接中断，看不到错误码。
// begun 是已经开始收了。还没有开始、客户端又在等答复（Expect: 100-continue）的，它没有在发，不用收。
// HTTP/2 不用收：提前答复只结束这一个请求，不断开连接；这时 Go 也不给出 Expect，一收就等于叫客户端发。
func (x *call) drain(begun bool) {
	if x.Request.ProtoMajor >= 2 {
		return
	}
	if !begun {
		if x.GetHeader("Expect") != "" {
			return
		}
		httpapi.BodyWithin(httpapi.UploadTimeout)(x.Context)
	}
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(x.Writer, x.Request.Body, file.AppMaxFile+1<<20))
}

// failure 把错误换成平铺的 {code, msg, request_id}。这里没有 details，出错的字段写进 msg。
func (x *call) failure(err error) (int, string, protocol.OpenError) {
	var e *Error
	var other interface { // 文件模块的业务错误
		HTTPStatus() int
		ProtocolError() protocol.Error
	}
	if errors.As(err, &other) {
		e = &Error{Status: other.HTTPStatus(), Body: other.ProtocolError()}
	} else if !errors.As(err, &e) && httpapi.ClientGone(x.Context, err) {
		e = fail(httpapi.StatusClientGone, protocol.CodeInternal, "调用方已经断开", nil)
	} else if e == nil {
		slog.ErrorContext(x.ctx, "open api failed", "path", x.FullPath(), "request_id", x.id, "err", err)
		e = fail(http.StatusInternalServerError, protocol.CodeInternal, "服务器出错了，请稍后再试", nil)
	}
	msg := e.Body.Msg
	if fields, ok := e.Body.Details["fields"].(map[string]string); ok {
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			parts = append(parts, k+"（"+fields[k]+"）")
		}
		msg += "：" + strings.Join(parts, "，")
	}
	return e.Status, e.Body.Code, protocol.OpenError{Code: e.Body.Code, Msg: msg, RequestID: x.id}
}

// authenticate 按访问令牌找到应用。
func (s *Service) authenticate(x *call) error {
	bad := fail(http.StatusUnauthorized, protocol.CodeUnauthorized, "应用访问令牌无效或已过期，请重新换取", nil)
	token, ok := strings.CutPrefix(x.GetHeader("Authorization"), "Bearer ")
	if !ok || !strings.HasPrefix(token, tokenPrefix) || len(token) > 128 {
		return bad
	}
	id, err := s.tokenApp(x.ctx, token)
	if err != nil || id == 0 {
		return cmp.Or(err, error(bad))
	}
	return s.load(x, id)
}

// load 读出应用，每次调用都重新读，所以停用、改权限立即生效。
func (s *Service) load(x *call, id int64) error {
	list, err := s.apps(x.ctx, id)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return fmt.Errorf("应用 %d 不存在", id)
	}
	x.app = &list[0]
	return nil
}

// admit 依次检查应用状态、来源 IP、权限范围和每秒请求数。scope 为空表示有任何一项服务端权限就行。
func (s *Service) admit(x *call, scope string) error {
	a := x.app
	switch {
	case a.Status != protocol.OpenAppStatusActive:
		return s.deny(x, "open", a.ID, fail(http.StatusForbidden, protocol.CodeOpenAppDisabled, "应用已被停用，请联系系统管理员", nil))
	case !iprange.Contains(a.IPAllowlist, x.ClientIP()):
		return s.deny(x, "open", a.ID, fail(http.StatusForbidden, protocol.CodeIPNotAllowed, "来源 IP 不在应用的 IP 白名单里："+x.ClientIP(), nil))
	case scope == "" && !hasServer(a.Scopes):
		return s.deny(x, "open", a.ID, fail(http.StatusForbidden, protocol.CodeOpenScopeRequired, "应用没有服务端权限（msg:send、contact:read、file:upload），不能换取访问令牌", nil))
	case scope != "" && !slices.Contains(a.Scopes, scope):
		return s.deny(x, "open", a.ID, fail(http.StatusForbidden, protocol.CodeOpenScopeRequired, "应用缺少权限 "+scope+"，请联系系统管理员在应用设置里勾选", nil))
	}
	return s.perSecond(x, "open", strconv.FormatInt(a.ID, 10))
}

// deny 给因为 err 被拒绝的请求计数，太多时改为返回 429：停用后停不下来的脚本也要有上限。
// 和正常请求分开、按来源 IP 计，白名单外的人占不掉正常请求的次数。
func (s *Service) deny(x *call, rule string, id int64, err error) error {
	return cmp.Or(s.perSecond(x, rule+".denied", fmt.Sprintf("%d:%s", id, x.ClientIP())), err)
}

// perSecond 限制每秒 50 次；计数不可用时放行。
func (s *Service) perSecond(x *call, rule, subject string) error {
	ok, wait, err := s.Limiter.Allow(x.ctx, rule, subject, kv.Limit{Count: openPerSec, Per: time.Second}, s.Now())
	if err != nil {
		slog.WarnContext(x.ctx, "频率限制不可用，放行", "rule", rule, "err", err)
	} else if !ok {
		return x.limited(protocol.CodeRateLimited, "请求过于频繁，请稍后再试", wait)
	}
	return nil
}

// limited 是 429，并写 Retry-After 响应头（秒，向上取整）。
func (x *call) limited(code, msg string, wait time.Duration) *Error {
	x.Header("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
	return fail(http.StatusTooManyRequests, code, msg, nil)
}

// bind 读 JSON 请求体，忽略未知字段。
func (x *call) bind(v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(x.Writer, x.Request.Body, openBodyMax))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求体不能超过 64 KB", nil)
	case err != nil || json.Unmarshal(body, v) != nil:
		return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求体不是合法的 JSON，或字段的类型不对", nil)
	}
	return nil
}

// recordCall 写操作日志（后台的调用记录也从这里读）和最近调用时间；不知道是哪个应用时没有地方记，只有访问日志。
func (s *Service) recordCall(x *call, action string, status int, code string) {
	if x.app == nil {
		return
	}
	ctx := context.WithoutCancel(x.ctx)
	if code != protocol.CodeOpenInvalidCredentials {
		s.Touch(ctx, x.app, x.now)
	}
	if slices.Contains(mergedCodes, code) {
		key := fmt.Sprintf("open:log:%d:%s:%s:%s:%s", x.app.ID, action, code, x.ClientIP(), x.target)
		if first, err := s.KV.SetNX(ctx, key, "1", logMerge); err == nil && !first {
			return
		}
	}
	result := protocol.OpenCallResultSuccess
	if code != "" {
		result, x.detail["error_code"] = protocol.OpenCallResultFailed, code
		if reason, ok := rejected[code]; ok {
			result, x.summary = protocol.OpenCallResultRejected, x.summary+" · "+reason
		}
	}
	maps.Copy(x.detail, map[string]any{"event": x.event, "result": result, "http_status": status, "request_id": x.id, "app_name": x.app.Name,
		"latency_ms": s.Now().Sub(x.now).Milliseconds()})
	s.Auditor.Record(ctx, auth.AuditEntry{Action: action, ActorID: x.app.ID, Role: protocol.AuditActorApp, IP: x.ClientIP(), Target: x.target, TargetLabel: x.label,
		Summary: x.summary, Detail: x.detail})
}
