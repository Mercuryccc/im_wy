package auth

import (
	"context"
	"strconv"

	"im/server/internal/protocol"
)

// PlatformLabels 是终端类型在操作日志里的叫法。
var PlatformLabels = map[string]string{protocol.PlatformWindows: " Windows ", protocol.PlatformWeb: "浏览器",
	protocol.PlatformAndroid: "安卓", protocol.PlatformHarmony: "鸿蒙"}

// failReasons 是登录失败日志里的原因；没列出的用返回给客户端的提示。
var failReasons = map[string]string{
	protocol.CodeIPNotAllowed:             "来源 IP 不在允许的网段",
	protocol.CodeAuthWrongPassword:        "工号或密码不对",
	protocol.CodeAuthAccountLocked:        "账号已锁定",
	protocol.CodeAuthAccountDisabled:      "账号已停用",
	protocol.CodeAuthDeviceLimitReached:   "同类终端已达上限",
	protocol.CodeAuthRegistrationPending:  "注册申请还在审核",
	protocol.CodeAuthRegistrationRejected: "注册申请被退回",
}

// record 写一条本人操作的日志：对象是账号 u，摘要是“某某做了什么”。
func (s *Service) record(ctx context.Context, action string, u User, ip, what string, detail map[string]any) {
	e := AuditEntry{Action: action, ActorID: u.ID, Target: "user:" + strconv.FormatInt(u.ID, 10), IP: ip, Summary: what, Detail: detail}
	if u.DisplayName != "" {
		e.TargetLabel, e.Summary = u.DisplayName+"（"+u.Username+"）", u.DisplayName+what
	}
	s.audit.Record(ctx, e)
}

// recordUnknown 写一条还没有账号的工号的日志。
func (s *Service) recordUnknown(ctx context.Context, action, username, ip, what string, detail map[string]any) {
	s.audit.Record(ctx, AuditEntry{Action: action, TargetLabel: username, IP: ip, Summary: "工号 " + username + " " + what, Detail: detail})
}

// person 取写日志要用的姓名和工号；取不到时只有 ID，不影响业务。
func (s *Service) person(ctx context.Context, id int64) User {
	u, err := s.store.UserByID(ctx, id)
	if err != nil {
		return User{ID: id}
	}
	return u
}

// recordFailed 写登录失败的日志；u 是零值时工号还没有账号。
func (s *Service) recordFailed(ctx context.Context, username string, u User, e *Error, ip string) {
	why := failReasons[e.Body.Code]
	if why == "" {
		why = e.Body.Msg
	}
	detail := map[string]any{"username": username, "code": e.Body.Code}
	if e.Body.Code == protocol.CodeAdminDeviceWiped {
		detail["device_id"] = e.Body.Details["device_id"]
	}
	if u.ID == 0 {
		s.recordUnknown(ctx, "auth.login_failed", username, ip, "登录失败："+why, detail)
		return
	}
	s.record(ctx, "auth.login_failed", u, ip, "登录失败："+why, detail)
}

// recordWiped 给 e 里别的账号的每个终端写一条日志：它们的擦除进度不变，靠这一条看出那台机器已经收到。by 是在那台机器上登录或刷新的人。
func (s *Service) recordWiped(ctx context.Context, by User, e *Error, ip string) {
	for _, d := range e.wipedOthers {
		u := s.person(ctx, d.UserID)
		detail := map[string]any{"device_id": d.ID}
		if e.wipedOn != "" {
			detail["by_device_id"] = e.wipedOn
		}
		s.audit.Record(ctx, AuditEntry{Action: "auth.device_wiped", ActorID: by.ID, Target: "user:" + strconv.FormatInt(u.ID, 10), TargetLabel: u.DisplayName + "（" + u.Username + "）", IP: ip,
			Summary: by.DisplayName + "使用的终端收到了对" + u.DisplayName + "的" + PlatformLabels[d.Platform] + "终端下达的清除指令", Detail: detail})
	}
}

// recordLocked 在 checkUserPassword 的事务提交后调用：这一次输错让账号锁定时写一条日志。
func (s *Service) recordLocked(ctx context.Context, u User, e *Error, ip string) {
	if e != nil && !e.lockedUntil.IsZero() {
		s.record(ctx, "auth.locked", u, ip, "连续输错密码，账号锁定", map[string]any{"locked_until": e.lockedUntil})
	}
}
