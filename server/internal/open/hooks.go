package open

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/httpapi"
	"im/server/internal/im"
	"im/server/internal/iprange"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 群机器人的 Webhook（docs/api/hooks.md）：往机器人所在的群发一条消息。请求体的解析在 hookbody.go。

const (
	hookPath   = httpapi.HookPrefix + "*key" // 签名会接在后面，里面有斜杠
	signWindow = 5 * time.Minute
	robotPerM  = 20 // 每个机器人每分钟的条数
)

// push 是一次推送。
type push struct {
	call
	robot    db.RobotByKeyRow // ID 为 0 表示还没找到
	conv     group
	admitted bool // 过了签名和频率的检查，这样的一分钟最多 20 次
}

// registerHook 挂上 Webhook；它不需要登录，凭地址里的 key。
func (h *Handler) registerHook(r *gin.Engine) {
	r.POST(hookPath, h.hook)
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		r.Handle(m, hookPath, func(c *gin.Context) {
			c.Header("Allow", http.MethodPost)
			c.JSON(http.StatusMethodNotAllowed, protocol.RobotHookResponse{ErrCode: http.StatusMethodNotAllowed, ErrMsg: "群机器人地址只接受 POST"})
		})
	}
}

func (h *Handler) hook(c *gin.Context) {
	x := &push{call: call{Context: c, ctx: c.Request.Context(), now: h.svc.now(), detail: map[string]any{}}}
	resp, status := protocol.RobotHookResponse{ErrMsg: "ok"}, http.StatusOK
	id, err := h.svc.push(x)
	if err != nil {
		var body protocol.OpenError
		status, resp.Code, body = x.failure(err)
		resp.ErrCode, resp.ErrMsg = status, body.Msg
	} else {
		resp.MessageID = id.String()
	}
	h.svc.recordPush(x, resp)
	c.JSON(status, resp)
}

var errNoHook = fail(http.StatusNotFound, protocol.CodeNotFound, "地址不存在或已失效，请到群设置里重置地址", nil)

// push 按 hooks.md「错误」的顺序检查，然后把消息写进机器人所在的群，返回消息 ID。
func (s *Service) push(x *push) (id im.MsgID, err error) {
	if x.robot, err = s.q.RobotByKey(x.ctx, keyHash(httpapi.HookKey(x.Request))); errors.Is(err, sql.ErrNoRows) {
		return id, errNoHook
	} else if err != nil {
		return id, err
	}
	r := x.robot
	groups, err := s.groups(x.ctx, []int64{r.ConvID})
	if err != nil {
		return id, err
	}
	if x.conv = groups[r.ConvID]; !x.conv.live {
		return id, errNoHook
	}
	if err := s.admitPush(x); err != nil {
		return id, s.deny(&x.call, "hook", r.ID, err)
	}
	ok, wait, err := s.Limiter.Window(x.ctx, "hook", strconv.FormatInt(r.ID, 10), kv.Limit{Count: robotPerM, Per: time.Minute}, s.Now())
	if err != nil {
		slog.WarnContext(x.ctx, "频率限制不可用，放行", "rule", "hook", "err", err)
	} else if !ok {
		return id, x.limited(protocol.CodeRateLimited, "每个机器人每分钟最多发 20 条，请稍后再发", wait)
	}
	x.admitted = true

	var raw json.RawMessage
	if err := x.bind(&raw); err != nil {
		return id, err
	}
	b, err := parseHook(r.Format, raw)
	if err != nil {
		return id, err
	}
	x.detail["kind"] = b.kind
	if t, ok := b.content.(*protocol.TextContent); ok {
		if t.Mentions, err = s.mentioned(x.ctx, r.ConvID, b.mobiles, b.employeeNos); err != nil {
			return id, err
		}
		x.detail["mentions"] = len(t.Mentions)
	}
	am := im.AppMessage{ID: im.NewMsgID(x.now), RobotID: r.ID, GroupID: r.ConvID, Kind: b.kind, Text: b.text,
		With: func(ctx context.Context, q *db.Queries, _ im.Message) error {
			return q.TouchRobot(ctx, db.TouchRobotParams{Day: day(s.Now()), At: nullTime(x.now), ID: r.ID})
		}}
	if t, ok := b.content.(*protocol.TextContent); ok {
		am.Mentions = t.Mentions
	}
	if am.Content, err = json.Marshal(b.content); err != nil {
		return id, err
	}
	m, err := s.Sender.Send(x.ctx, am)
	return m.ID, err
}

// admitPush 依次检查机器人是否停用、全局开关与部门、来源 IP 和签名。
func (s *Service) admitPush(x *push) error {
	r := x.robot
	if r.DisabledAt.Valid {
		return fail(http.StatusForbidden, protocol.CodeRobotDisabled, "机器人已停用", nil)
	}
	if err := s.notBlocked(x.ctx, x.conv); err != nil {
		return err
	}
	var ips []string
	if err := json.Unmarshal(r.IpAllowlist, &ips); err != nil {
		return fmt.Errorf("机器人 %d 的 IP 白名单：%w", r.ID, err)
	}
	if len(ips) > 0 && !iprange.Contains(ips, x.ClientIP()) {
		return fail(http.StatusForbidden, protocol.CodeRobotIPNotAllowed, "来源 IP 不在机器人的 IP 白名单里："+x.ClientIP(), nil)
	}
	if !r.SignSecretEnc.Valid {
		return nil
	}
	secret, err := s.Sealer.Open(signAD(r.ID), []byte(r.SignSecretEnc.String))
	if err != nil {
		return fmt.Errorf("解开机器人 %d 的签名密钥：%w", r.ID, err)
	}
	return checkSign(string(secret), x.Query("timestamp"), x.Query("sign"), s.Now())
}

// checkSign 按钉钉加签的算法检查：Base64(HMAC-SHA256(密钥, timestamp + "\n" + 密钥))，timestamp 是毫秒。
func checkSign(secret, timestamp, sign string, now time.Time) error {
	bad := fail(http.StatusUnauthorized, protocol.CodeRobotSignInvalid, "签名不正确，请检查签名密钥和算法", nil)
	ms, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || sign == "" {
		return bad
	}
	if d := now.Sub(time.UnixMilli(ms)); d > signWindow || d < -signWindow {
		return fail(http.StatusUnauthorized, protocol.CodeRobotTimestampExpired, "timestamp 与服务器时间相差超过 5 分钟，请校准时间", nil)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "\n" + secret))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(strings.ReplaceAll(sign, " ", "+"))) { // 没做 URL 编码的 + 会解成空格，换回来
		return bad
	}
	return nil
}

// recordPush 写一次推送的操作日志，不记内容和签名。找不到机器人的没有地方记，只有访问日志。
// 签名不对、停用以后还在推之类的可以无限地造出来，而操作日志删不掉，所以同样的一分钟只记一条。
func (s *Service) recordPush(x *push, resp protocol.RobotHookResponse) {
	r := x.robot
	if r.ID == 0 || resp.Code == protocol.CodeNotFound {
		return
	}
	ctx := context.WithoutCancel(x.ctx)
	if resp.Code != "" && !x.admitted {
		key := fmt.Sprintf("hook:log:%d:%s:%s", r.ID, resp.Code, x.ClientIP())
		if first, err := s.KV.SetNX(ctx, key, "1", logMerge); err == nil && !first {
			return
		}
	}
	x.detail["conv_id"], x.detail["conv_name"], x.detail["result"] = r.ConvID, x.conv.name, protocol.OpenCallResultSuccess
	summary := fmt.Sprintf("群机器人 %s 往 %s 推送消息", r.Name, x.conv.name)
	if resp.Code != "" {
		x.detail["result"], x.detail["error_code"] = protocol.OpenCallResultFailed, resp.Code
		summary += "，失败：" + resp.ErrMsg
	} else {
		x.detail["msg_id"] = resp.MessageID
	}
	s.Auditor.Record(ctx, auth.AuditEntry{Action: "open.robot.push", ActorID: r.ID, Role: protocol.AuditActorApp, IP: x.ClientIP(), Target: fmt.Sprintf("robot:%d", r.ID),
		TargetLabel: r.Name, Summary: summary, Detail: x.detail})
}
