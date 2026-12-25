package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 系统参数（docs/api/http/admin.md「登录限制与密码策略」「消息与文件设置」）。

func (h *Handler) loginSettings(c *gin.Context, _ *Actor) (int, any, error) {
	v, err := h.svc.settings.LoginSettings(c.Request.Context())
	return http.StatusOK, protocol.AdminLoginSettingsResponse{Settings: v, Defaults: auth.DefaultLoginSettings()}, err
}

func (h *Handler) setLoginSettings(c *gin.Context, a *Actor) (int, any, error) {
	var v protocol.AdminLoginSettings
	if err := bindJSON(c, &v); err != nil {
		return 0, nil, err
	}
	err := h.svc.SetLoginSettings(c.Request.Context(), a, &v)
	return http.StatusOK, protocol.AdminLoginSettingsResponse{Settings: v, Defaults: auth.DefaultLoginSettings()}, err
}

func (h *Handler) messageSettings(c *gin.Context, _ *Actor) (int, any, error) {
	v, err := h.svc.settings.MessageSettings(c.Request.Context())
	return http.StatusOK, protocol.AdminMessageSettingsResponse{Settings: v, Defaults: settings.DefaultMessages()}, err
}

func (h *Handler) setMessageSettings(c *gin.Context, a *Actor) (int, any, error) {
	var v protocol.AdminMessageSettings
	if err := bindJSON(c, &v); err != nil {
		return 0, nil, err
	}
	err := h.svc.SetMessageSettings(c.Request.Context(), a, &v)
	return http.StatusOK, protocol.AdminMessageSettingsResponse{Settings: v, Defaults: settings.DefaultMessages()}, err
}

// SetLoginSettings 整体替换登录限制与密码策略。保存后 a 自己的来源 IP 不能再登录时拒绝，免得把自己锁在外面。
func (s *Service) SetLoginSettings(ctx context.Context, a *Actor, v *protocol.AdminLoginSettings) error {
	if fields := settings.CheckLogin(v); len(fields) > 0 {
		return invalidFields(fields)
	}
	if !auth.IPAllowed(v.IPAllowlist, a.IP) {
		return fail(http.StatusConflict, protocol.CodeAdminSelfIPExcluded, "保存后你当前的 IP 将不能再登录", map[string]any{"ip": a.IP})
	}
	old, err := s.settings.SetLogin(ctx, a.UserID, *v)
	if err != nil {
		return err
	}
	s.record(ctx, a, entry{action: "admin.settings.update", target: "settings:login", label: "登录限制与密码策略",
		summary: "修改登录限制与密码策略", detail: map[string]any{"changes": audit.Changes(old, *v)}})
	return nil
}

// SetMessageSettings 整体替换消息与文件设置。
func (s *Service) SetMessageSettings(ctx context.Context, a *Actor, v *protocol.AdminMessageSettings) error {
	if fields := settings.CheckMessages(v); len(fields) > 0 {
		return invalidFields(fields)
	}
	old, err := s.settings.SetMessages(ctx, a.UserID, *v)
	if err != nil {
		return err
	}
	s.record(ctx, a, entry{action: "admin.settings.update", target: "settings:messages", label: "消息与文件设置",
		summary: "修改消息与文件设置", detail: map[string]any{"changes": audit.Changes(old, *v)}})
	if old.RecallWindow != v.RecallWindow {
		s.gateway.RecallWindowChanged(ctx)
	}
	return nil
}

func (h *Handler) retentionPreview(c *gin.Context, _ *Actor) (int, any, error) {
	var q protocol.AdminRetentionPreviewRequest
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.RetentionPreview(c.Request.Context(), q)
	return http.StatusOK, resp, err
}

// RetentionPreview 按拟设的期限预估下一次清理会删除多少。
func (s *Service) RetentionPreview(ctx context.Context, q protocol.AdminRetentionPreviewRequest) (*protocol.AdminRetentionPreview, error) {
	fields := map[string]string{}
	if q.MessageKeepYears == 0 && q.FileKeepYears == 0 {
		fields["message_keep_years"] = "required" // 两项至少给一项
	}
	for key, v := range map[string]int{"message_keep_years": q.MessageKeepYears, "file_keep_years": q.FileKeepYears} {
		if v < 0 || v > settings.RetentionMaxYears {
			fields[key] = "out_of_range"
		}
	}
	if len(fields) > 0 {
		return nil, invalidFields(fields)
	}
	// 每天 01:00（服务器时区）清理一次。
	now := s.now().In(time.Local)
	run := time.Date(now.Year(), now.Month(), now.Day(), 1, 0, 0, 0, time.Local)
	if !run.After(now) {
		run = run.AddDate(0, 0, 1)
	}
	resp := &protocol.AdminRetentionPreview{RunAt: run.UTC()}
	if q.MessageKeepYears > 0 {
		before := settings.RetentionCutoff(run, q.MessageKeepYears).UTC()
		n, err := s.q.CountMessagesBefore(ctx, before)
		if err != nil {
			return nil, err
		}
		resp.MessagesBefore, resp.MessageCount = &before, n
	}
	if q.FileKeepYears > 0 {
		before := settings.RetentionCutoff(run, q.FileKeepYears).UTC()
		n, err := s.q.CountChatFilesBefore(ctx, before)
		if err != nil {
			return nil, err
		}
		resp.FilesBefore, resp.FileCount, resp.FileBytes = &before, n.Files, n.Bytes
	}
	return resp, nil
}
