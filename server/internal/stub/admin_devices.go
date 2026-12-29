package stub

// 管理后台 · 终端管控：docs/api/http/admin.md「终端管控」的接口桩。终端就是 Server.sessions 里的会话。

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"im/server/internal/protocol"
)

// adminWiped 是已下达远程擦除的终端。设备 ID 永久作废：会话记录从 Server.sessions 删掉，再登录会分到新的设备 ID。
type adminWiped struct {
	userID     int64
	platform   string
	loggedInAt time.Time
	status     string // pending 或 delivered
	access     string // 下达时它的令牌，拿着这个来的才是它
	refresh    string
}

// adminCheckWiped：设备 ID 已被远程擦除时返回 403 device_wiped，并把进度改为 delivered；
// 由登录、刷新令牌、WebSocket auth 调用（docs/api/http/admin.md「远程擦除」）。调用方持有 mu。
func (s *Server) adminCheckWiped(deviceID string) *apiError {
	w := s.adminDB().wiped[deviceID]
	if deviceID == "" || w == nil {
		return nil
	}
	w.status = protocol.AdminWipeDelivered
	return adminWipedErr(deviceID)
}

// adminRefuseWiped：ids 是账号 userID 登录、刷新时带来的设备 ID，有已被远程擦除的就拒绝；它自己的账号来才算送达。调用方持有 mu。
func (s *Server) adminRefuseWiped(userID int64, ids []string) (e *apiError) {
	for _, id := range ids {
		w := s.adminDB().wiped[id]
		if id == "" || w == nil {
			continue
		}
		if e == nil {
			e = adminWipedErr(id)
		}
		if w.userID == userID {
			w.status = protocol.AdminWipeDelivered
		}
	}
	return e
}

func adminWipedErr(deviceID string) *apiError {
	return fail(http.StatusForbidden, protocol.CodeAdminDeviceWiped, "本设备的数据已被管理员清除，请重新登录",
		details(protocol.AdminDeviceWipedDetails{DeviceID: deviceID}))
}

var adminPlatformLabels = map[string]string{
	protocol.PlatformWindows: "Windows", protocol.PlatformWeb: "浏览器",
	protocol.PlatformAndroid: "安卓", protocol.PlatformHarmony: "鸿蒙",
}

// adminDeviceSummary 是日志里的终端说明，例如“孙悦的浏览器终端”。
func (s *Server) adminDeviceSummary(userID int64, platform string) string {
	name := s.userRef(userID).DisplayName
	if platform == protocol.PlatformWindows {
		return name + "的 Windows 终端"
	}
	return name + "的" + adminPlatformLabels[platform] + "终端"
}

func (s *Server) adminDeviceView(r *adminReq, id string, userID int64, platform string, loggedIn time.Time, wipe string) protocol.AdminDevice {
	conn := s.conns[id]
	d := protocol.AdminDevice{ID: id, User: s.userRef(userID), Platform: platform, Online: conn != nil && !conn.closing,
		LoggedInAt: loggedIn, Wipe: wipe, Current: id == curSession(r.c).deviceID}
	if u := s.users[userID]; u != nil {
		d.Username = u.username
	}
	if dev := authSt(s).devices[id]; dev != nil { // 登录接口记下的终端名称和来源 IP
		d.Name, d.IP = dev.name, dev.ip
	}
	if d.Online {
		t := s.now().UTC().Truncate(time.Millisecond)
		d.LastSeenAt = &t
	}
	return d
}

func (s *Server) adminListDevices(r *adminReq) (int, any, *apiError) {
	var q protocol.AdminDeviceListRequest
	if e := adminQuery(r.c, &q); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	if q.Platform != "" && adminPlatformLabels[q.Platform] == "" {
		fields["platform"] = "invalid"
	}
	status := cmp.Or(q.Status, protocol.AdminDeviceListOnline)
	loggedOut := status == protocol.AdminDeviceListLoggedOut
	if status != protocol.AdminDeviceListOnline && status != protocol.AdminDeviceListAll && !loggedOut {
		fields["status"] = "invalid"
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	now := s.now()
	var all []protocol.AdminDevice
	for id, sess := range s.sessions {
		valid := !sess.revoked && now.Before(sess.refreshExp)
		if valid != loggedOut && (valid || sess.platform != protocol.PlatformWeb) {
			all = append(all, s.adminDeviceView(r, id, sess.userID, sess.platform, s.adminLoginAt(sess), ""))
		}
	}
	for id, w := range s.adminDB().wiped {
		if !loggedOut || w.status == protocol.AdminWipePending {
			all = append(all, s.adminDeviceView(r, id, w.userID, w.platform, w.loggedInAt, w.status))
		}
	}
	text := strings.ToLower(strings.TrimSpace(q.Q))
	items := []protocol.AdminDevice{}
	for _, d := range all {
		u := s.users[d.User.ID]
		switch {
		case status == protocol.AdminDeviceListOnline && !d.Online,
			q.Platform != "" && d.Platform != q.Platform,
			q.UserID != 0 && d.User.ID != q.UserID,
			text != "" && (u == nil || (!strings.Contains(strings.ToLower(u.name), text) && !strings.Contains(strings.ToLower(u.username), text))):
			continue
		}
		items = append(items, d)
	}
	sort.Slice(items, func(i, j int) bool {
		if a, b := items[i].LoggedInAt, items[j].LoggedInAt; !a.Equal(b) {
			return a.After(b)
		}
		return items[i].ID < items[j].ID
	})
	start, end, e := adminPaging(q.Page, q.PageSize, len(items))
	if e != nil {
		return 0, nil, e
	}
	var online []int64
	devices := 0
	for _, c := range s.conns {
		if !c.closing {
			devices++
			if !slices.Contains(online, c.userID) {
				online = append(online, c.userID)
			}
		}
	}
	if q.Page <= 1 {
		s.adminLog(r, "admin.device.query", "", "", fmt.Sprintf("查看终端，共 %d 个", len(items)), map[string]any{
			"platform": q.Platform, "status": status, "user_id": q.UserID, "q": q.Q, "total": len(items)})
	}
	return http.StatusOK, protocol.AdminDeviceListResponse{Items: items[start:end], Total: len(items),
		OnlineDevices: devices, OnlineUsers: len(online)}, nil
}

func adminSelfDevice() *apiError {
	return fail(http.StatusConflict, protocol.CodeAdminSelfOperation, "不能对你正在使用的这个终端操作", nil)
}

func (s *Server) adminKickDevice(r *adminReq) (int, any, *apiError) {
	id := r.c.Param("device_id")
	if id == curSession(r.c).deviceID {
		return 0, nil, adminSelfDevice()
	}
	sess := s.sessions[id]
	if sess == nil || sess.revoked {
		return 0, nil, notFoundMsg("终端不存在或登录已失效")
	}
	conn := s.conns[id]
	online := conn != nil && !conn.closing
	s.revoke(sess)
	s.kick(id, protocol.WSKickDeviceRemoved, "管理员已移除本终端的登录，请重新登录")
	label := ""
	if u := s.users[sess.userID]; u != nil {
		label = adminUserLabel(u)
	}
	s.adminLog(r, "admin.device.kick", "device:"+id, label, s.adminDeviceSummary(sess.userID, sess.platform),
		map[string]any{"user_id": sess.userID, "platform": sess.platform, "online": online})
	return http.StatusNoContent, nil, nil
}

func (s *Server) adminWipeDevice(r *adminReq) (int, any, *apiError) {
	id := r.c.Param("device_id")
	if id == curSession(r.c).deviceID {
		return 0, nil, adminSelfDevice()
	}
	st := s.adminDB()
	if w := st.wiped[id]; w != nil {
		return http.StatusAccepted, protocol.AdminDeviceWipeResponse{Wipe: w.status}, nil // 已下达过：返回当前进度
	}
	sess := s.sessions[id]
	if sess == nil {
		return 0, nil, notFoundMsg("终端不存在")
	}
	if sess.platform == protocol.PlatformWeb {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeAdminWipeNotSupported, "浏览器端不在本地保存数据，只能强制下线", nil)
	}
	w := &adminWiped{userID: sess.userID, platform: sess.platform, loggedInAt: s.adminLoginAt(sess), status: protocol.AdminWipePending,
		access: sess.access, refresh: sess.refresh}
	s.revoke(sess)
	delete(s.sessions, id)
	conn := s.conns[id]
	online := conn != nil && !conn.closing
	if online {
		conn.push(protocol.Frame{T: protocol.FrameEventPush, D: mustJSON(protocol.AdminDeviceWipeEvent{
			Kind: protocol.EventDeviceWipe, DeviceID: id, Msg: "管理员已清除本机的聊天数据，请重新登录"})})
		conn.closeAfter(protocol.WSCloseKicked, "wiped")
		w.status = protocol.AdminWipeDelivered
	}
	st.wiped[id] = w
	label := ""
	if u := s.users[sess.userID]; u != nil {
		label = adminUserLabel(u)
	}
	s.adminLog(r, "admin.device.wipe", "device:"+id, label, "远程擦除 "+s.adminDeviceSummary(sess.userID, sess.platform),
		map[string]any{"user_id": sess.userID, "platform": sess.platform, "online": online})
	return http.StatusAccepted, protocol.AdminDeviceWipeResponse{Wipe: w.status}, nil
}
