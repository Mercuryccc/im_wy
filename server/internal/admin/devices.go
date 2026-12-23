package admin

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 终端管控（docs/api/http/admin.md「终端管控」）。

const wipeMsg = "管理员已清除本机的聊天数据，请重新登录"

var platformLabels = map[string]string{protocol.PlatformWindows: " Windows ", protocol.PlatformWeb: "浏览器",
	protocol.PlatformAndroid: "安卓", protocol.PlatformHarmony: "鸿蒙"}

// deviceSummary 是日志里的终端说明，例如“孙悦的浏览器终端”。
func deviceSummary(name, platform string) string {
	return name + "的" + platformLabels[platform] + "终端"
}

func wipeState(pending bool, delivered sql.NullTime) string {
	switch {
	case !pending:
		return ""
	case delivered.Valid:
		return protocol.AdminWipeDelivered
	}
	return protocol.AdminWipePending
}

func (h *Handler) listDevices(c *gin.Context, a *Actor) (int, any, error) {
	var q protocol.AdminDeviceListRequest
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Devices(c.Request.Context(), a, q)
	return http.StatusOK, resp, err
}

// Devices 列出登录状态有效的终端和下达过远程擦除的终端；在线与否以网关里的连接为准。
func (s *Service) Devices(ctx context.Context, a *Actor, q protocol.AdminDeviceListRequest) (*protocol.AdminDeviceListResponse, error) {
	fields := map[string]string{}
	if q.Platform != "" && platformLabels[q.Platform] == "" {
		fields["platform"] = "invalid"
	}
	q.Status = cmp.Or(q.Status, protocol.AdminDeviceListOnline)
	if q.Status != protocol.AdminDeviceListOnline && q.Status != protocol.AdminDeviceListAll {
		fields["status"] = "invalid"
	}
	if len(fields) > 0 {
		return nil, invalidFields(fields)
	}
	now := s.now()
	rows, err := s.q.ListAdminDevices(ctx, now)
	if err != nil {
		return nil, err
	}
	online, users := map[string]bool{}, map[int64]bool{}
	for _, id := range s.gateway.OnlineDevices() {
		online[id.DeviceID], users[id.UserID] = true, true
	}
	resp := &protocol.AdminDeviceListResponse{Items: []protocol.AdminDevice{}, OnlineDevices: len(online), OnlineUsers: len(users)}
	text := strings.ToLower(strings.TrimSpace(q.Q))
	seen := map[string]bool{}
	var items []protocol.AdminDevice
	for _, r := range rows { // 按登录时间从新到旧
		u, _ := a.snap.User(r.UserID)
		has := func(v string) bool { return strings.Contains(strings.ToLower(v), text) }
		on := online[r.ID] && !r.WipePending // 已下达擦除的，连接正在断开
		switch {
		case seen[r.ID], // 同一终端登录过几次，只看最近一次
			q.Status == protocol.AdminDeviceListOnline && !on,
			q.Platform != "" && r.Platform != q.Platform,
			q.UserID != 0 && r.UserID != q.UserID,
			!has(u.DisplayName) && !has(u.Username) && !has(r.Name) && !has(r.Ip):
			continue
		}
		seen[r.ID] = true
		d := protocol.AdminDevice{ID: r.ID, User: userRef(a.snap, r.UserID), Platform: r.Platform, Name: r.Name, IP: r.Ip,
			ClientVersion: r.ClientVersion, Outdated: s.versions != nil && s.versions.Outdated(r.Platform, r.ClientVersion), Online: on,
			LoggedInAt: r.LoggedInAt, Wipe: wipeState(r.WipePending, r.WipeDeliveredAt), Current: r.ID == a.DeviceID}
		switch {
		case on:
			d.LastSeenAt = &now
		case r.LastSeenAt.Valid:
			d.LastSeenAt = &r.LastSeenAt.Time
		}
		items = append(items, d)
	}
	start, end, err := paging(q.Page, q.PageSize, len(items))
	if err != nil {
		return nil, err
	}
	resp.Items, resp.Total = append(resp.Items, items[start:end]...), len(items)
	if q.Page <= 1 { // 翻页不重复写
		s.record(ctx, a, entry{action: "admin.device.query", summary: fmt.Sprintf("查看终端，共 %d 个", len(items)), detail: map[string]any{
			"platform": q.Platform, "status": q.Status, "user_id": q.UserID, "q": q.Q, "total": len(items)}})
	}
	return resp, nil
}

// device 读出要操作的终端和它的使用人；不能对自己正在用的这个终端操作。
func (s *Service) device(ctx context.Context, q *db.Queries, a *Actor, id string) (*db.GetDeviceRow, *person, error) {
	if id == a.DeviceID {
		return nil, nil, fail(http.StatusConflict, protocol.CodeAdminSelfOperation, "不能对你正在使用的这个终端操作", nil)
	}
	d, err := q.GetDevice(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, notFound("终端不存在")
	}
	if err != nil {
		return nil, nil, err
	}
	p, err := find(ctx, q, a, d.UserID)
	return &d, p, err
}

func (h *Handler) kickDevice(c *gin.Context, a *Actor) (int, any, error) {
	return http.StatusNoContent, nil, h.svc.KickDevice(c.Request.Context(), a, c.Param("device_id"))
}

// KickDevice 移除一个终端的登录：令牌和设备证书立即失效，在线时收到 kicked 后断开。
func (s *Service) KickDevice(ctx context.Context, a *Actor, id string) error {
	d, p, err := s.device(ctx, s.q, a, id)
	if err != nil {
		return err
	}
	online := s.gateway.Online(id)
	ok, err := s.accounts.ForceLogoutDevice(ctx, id, protocol.WSKickDeviceRemoved)
	if err != nil {
		return err
	}
	if !ok {
		return notFound("终端不存在或登录已失效")
	}
	s.record(ctx, a, entry{action: "admin.device.kick", target: "device:" + id, label: p.label(), summary: "强制下线 " + deviceSummary(p.DisplayName, d.Platform),
		detail: map[string]any{"user_id": p.ID, "platform": d.Platform, "online": online}})
	return nil
}

func (h *Handler) wipeDevice(c *gin.Context, a *Actor) (int, any, error) {
	state, err := h.svc.WipeDevice(c.Request.Context(), a, c.Param("device_id"))
	return http.StatusAccepted, protocol.AdminDeviceWipeResponse{Wipe: state}, err
}

// WipeDevice 让终端删除本机的全部本地数据：设备 ID 永久作废，令牌和设备证书吊销；在线的马上收到 device_wipe 后断开，
// 离线的下次登录、刷新令牌或建连时收到 device_wiped（auth 模块）。已经下达过的返回现在的进度。
func (s *Service) WipeDevice(ctx context.Context, a *Actor, id string) (state string, err error) {
	var done func()
	var log *entry
	err = s.change(ctx, a, sysOnly, func(x *change) error {
		d, p, err := s.device(ctx, x.q, x.a, id)
		switch {
		case err != nil:
			return err
		case d.WipePending:
			state = wipeState(true, d.WipeDeliveredAt)
			return nil
		case d.Platform == protocol.PlatformWeb:
			return fail(http.StatusBadRequest, protocol.CodeAdminWipeNotSupported, "浏览器端不在本地保存数据，只能强制下线", nil)
		}
		state = protocol.AdminWipePending
		if err := x.q.SetDeviceWipe(ctx, db.SetDeviceWipeParams{UpdatedAt: x.now, ID: id}); err != nil {
			return err
		}
		out, err := s.accounts.ForceLogout(ctx, x.q, p.ID, id, protocol.CARevokeDeviceWiped)
		if err != nil {
			return err
		}
		done = func() { out.Done(false) } // 不推 kicked，由下面推 device_wipe
		log = &entry{action: "admin.device.wipe", target: "device:" + id, label: p.label(), summary: "远程擦除 " + deviceSummary(p.DisplayName, d.Platform),
			detail: map[string]any{"user_id": p.ID, "platform": d.Platform}}
		return nil
	})
	if err != nil || log == nil {
		return state, err
	}
	done()
	online := s.gateway.Online(id)
	if online {
		s.gateway.PushDevices([]string{id}, protocol.FrameEventPush, protocol.AdminDeviceWipeEvent{Kind: protocol.EventDeviceWipe, DeviceID: id, Msg: wipeMsg})
		s.gateway.Close(id, protocol.WSCloseKicked, "wiped")
		state = protocol.AdminWipeDelivered
		now := s.now()
		if err := s.q.SetWipeDelivered(ctx, db.SetWipeDeliveredParams{WipeDeliveredAt: nullTime(now), UpdatedAt: now, ID: id}); err != nil {
			s.log.ErrorContext(ctx, "记远程擦除的送达时间失败", "device_id", id, "err", err)
		}
	}
	log.detail["online"] = online
	s.record(ctx, a, *log)
	return state, nil
}
