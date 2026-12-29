package admin

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 终端管控（docs/api/http/admin.md「终端管控」）。

const wipeMsg = "管理员已清除本机的聊天数据，请重新登录"

// deviceSummary 是日志里的终端说明，例如“孙悦的浏览器终端”。
func deviceSummary(name, platform string) string {
	return name + "的" + auth.PlatformLabels[platform] + "终端"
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

// Devices 列出登录状态有效的终端和下达过远程擦除的终端，或者登录已经失效、上面可能还有数据的终端；在线与否以网关里的连接为准。
func (s *Service) Devices(ctx context.Context, a *Actor, q protocol.AdminDeviceListRequest) (*protocol.AdminDeviceListResponse, error) {
	fields := map[string]string{}
	if q.Platform != "" && auth.PlatformLabels[q.Platform] == "" {
		fields["platform"] = "invalid"
	}
	q.Status = cmp.Or(q.Status, protocol.AdminDeviceListOnline)
	switch q.Status {
	case protocol.AdminDeviceListOnline, protocol.AdminDeviceListAll, protocol.AdminDeviceListLoggedOut:
	default:
		fields["status"] = "invalid"
	}
	if len(fields) > 0 {
		return nil, invalidFields(fields)
	}
	now := s.now()
	rows, err := s.listedDevices(ctx, q.Status, now)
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
	for _, r := range rows { // 同一终端的几行里，最近一次登录在最前面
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
		d := protocol.AdminDevice{ID: r.ID, User: userRef(a.snap, r.UserID), Username: u.Username, Platform: r.Platform, Name: r.Name, IP: r.Ip,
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
	s.recordList(ctx, a, q.Page, "admin.device.query", fmt.Sprintf("查看终端，共 %d 个", len(items)),
		map[string]any{"platform": q.Platform, "status": q.Status, "user_id": q.UserID, "q": q.Q}, len(items))
	return resp, nil
}

// listedDevices 按范围取出终端，已经排好序；登录有效的，同一终端可能有几行。
func (s *Service) listedDevices(ctx context.Context, status string, now time.Time) ([]db.ListAdminDevicesRow, error) {
	if status != protocol.AdminDeviceListLoggedOut {
		return s.q.ListAdminDevices(ctx, now)
	}
	rows, err := s.q.ListLoggedOutDevices(ctx, now)
	out := make([]db.ListAdminDevicesRow, len(rows))
	for i, r := range rows {
		out[i] = db.ListAdminDevicesRow(r)
	}
	return out, err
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
	if !ok && !s.accounts.KickOnline(id, protocol.WSKickDeviceRemoved) {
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
// 离线的下次登录、刷新令牌或建连时收到 device_wiped（auth 模块）。已经下达过的返回现在的进度；登录已经失效、长连接却还在的，
// 同样推 device_wipe 后断开。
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
	if err != nil {
		return state, err
	}
	if done != nil {
		done()
	}
	online := s.gateway.Online(id)
	if online {
		s.gateway.CloseWith(id, protocol.AdminDeviceWipeEvent{Kind: protocol.EventDeviceWipe, DeviceID: id, Msg: wipeMsg}, protocol.WSCloseKicked, "wiped")
	}
	if online && state != protocol.AdminWipeDelivered {
		state = protocol.AdminWipeDelivered
		now := s.now()
		if err := s.q.SetWipeDelivered(ctx, db.SetWipeDeliveredParams{WipeDeliveredAt: nullTime(now), UpdatedAt: now, ID: id}); err != nil {
			s.log.ErrorContext(ctx, "记远程擦除的送达时间失败", "device_id", id, "err", err)
		}
	}
	if log != nil {
		log.detail["online"] = online
		s.record(ctx, a, *log)
	}
	return state, nil
}
