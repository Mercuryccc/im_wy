package admin

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

// device 给 user 建一个登录着的终端；ago 是多久以前登录的。
func (e *env) device(t *testing.T, id string, user int64, platform string, ago time.Duration) {
	t.Helper()
	at := e.now.Add(-ago)
	e.exec(t, `INSERT INTO devices (id, user_id, platform, name, client_version, ip, last_seen_at, created_at, updated_at) VALUES (?, ?, ?, ?, '1.0.3', '192.0.2.7', ?, ?, ?)`,
		id, user, platform, "PC-"+id, at, at, at)
	e.session(t, id, user, ago)
}

func (e *env) session(t *testing.T, id string, user int64, ago time.Duration) {
	t.Helper()
	at := e.now.Add(-ago)
	h := sha256.Sum256(fmt.Append(nil, id, ago))
	e.exec(t, `INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		h[:16], id, user, h[:], at.Add(30*24*time.Hour), h[:], at.Add(2*time.Hour), at)
}

func (e *env) connect(user int64, ids ...string) {
	for _, id := range ids {
		e.online = append(e.online, gateway.Identity{UserID: user, DeviceID: id})
	}
}

func TestDevices(t *testing.T) {
	e := newEnv(t)
	e.device(t, "dv_60", root, "windows", 3*time.Hour)
	e.device(t, "dv_w1", wang, "windows", 2*time.Hour)
	e.session(t, "dv_w1", wang, 5*time.Hour)
	e.device(t, "dv_w2", wang, "android", time.Hour)
	e.device(t, "dv_l1", li, "web", 4*time.Hour)
	e.device(t, "dv_old", liu, "windows", 31*24*time.Hour) // 登录已过期
	e.connect(root, "dv_60")
	e.connect(wang, "dv_w1", "dv_w2")
	var resp protocol.AdminDeviceListResponse
	list := func(query string) string {
		t.Helper()
		resp = protocol.AdminDeviceListResponse{}
		want(t, query, e.call(t, root, "GET", "/devices"+query, nil, &resp), "200")
		var ids []string
		for _, d := range resp.Items {
			ids = append(ids, strings.TrimPrefix(d.ID, "dv_"))
		}
		return fmt.Sprint(ids, resp.Total, resp.OnlineDevices, resp.OnlineUsers)
	}
	for query, s := range map[string]string{"": "[w2 w1 60] 3 3 2", "?status=all": "[w2 w1 60 l1] 4 3 2", "?platform=windows": "[w1 60] 2 3 2",
		"?user_id=9&platform=android": "[w2] 1 3 2", "?status=all&q=李": "[l1] 1 3 2", "?q=t0009": "[w2 w1] 2 3 2", "?q=pc-dv_w1": "[w1] 1 3 2",
		"?q=192.0.2": "[w2 w1 60] 3 3 2", "?page=2&page_size=2": "[60] 3 3 2", "?q=没有": "[] 0 3 2"} {
		if got := list(query); got != s {
			t.Errorf("%s = %s，应为 %s", query, got, s)
		}
	}
	list("?status=all")
	w2, w1, own, l1 := resp.Items[0], resp.Items[1], resp.Items[2], resp.Items[3]
	if w1.User != (protocol.UserRef{ID: wang, DisplayName: "王强"}) || w1.Username != "T0009" || l1.Username == w1.Username || w1.Name != "PC-dv_w1" || w1.IP != "192.0.2.7" || w1.ClientVersion != "1.0.3" ||
		!w1.Outdated || w2.Outdated || !w1.Online || !w1.LoggedInAt.Equal(t0.Add(-2*time.Hour)) || !w1.LastSeenAt.Equal(t0) || w1.Current || !own.Current || w1.Wipe != "" {
		t.Errorf("终端 = %+v", w1)
	}
	if l1.Online || !l1.LastSeenAt.Equal(t0.Add(-4*time.Hour)) {
		t.Errorf("离线终端 = %+v", l1)
	}
	want(t, "参数不对", e.call(t, root, "GET", "/devices?platform=ios&status=x", nil, nil), `400 invalid_request {"fields":{"platform":"invalid","status":"invalid"}}`)
	e.audits = nil
	list("?status=all&platform=web&page=1")
	list("?status=all&platform=web&page=2")
	if len(e.audits) != 1 || fmt.Sprint(e.audits[0].Detail["platform"], e.audits[0].Detail["total"]) != "web1" {
		t.Errorf("查看终端的日志 = %+v", e.audits)
	}
}

func TestKickDevice(t *testing.T) {
	e := newEnv(t)
	e.device(t, "dv_60", root, "windows", time.Hour)
	e.device(t, "dv_w1", wang, "web", time.Hour)
	e.connect(wang, "dv_w1")
	want(t, "自己正在用的", e.call(t, root, "POST", "/devices/dv_60/kick", nil, nil), "409 self_operation")
	want(t, "不存在", e.call(t, root, "POST", "/devices/dv_x/kick", nil, nil), "404 not_found")
	e.logs()
	want(t, "强制下线", e.call(t, root, "POST", "/devices/dv_w1/kick", nil, nil), "204")
	if !slices.Equal(e.kicks, []string{"dv_w1 device_removed"}) || e.row(t, "SELECT revoke_reason FROM sessions WHERE device_id = 'dv_w1'") != "device_removed" {
		t.Errorf("踢下线 = %q", e.kicks)
	}
	if a := e.audits; len(a) != 1 || a[0].Summary != "强制下线 王强的浏览器终端" || fmt.Sprint(a[0].Detail["user_id"], a[0].Detail["platform"], a[0].Detail["online"]) != "9webtrue" {
		t.Errorf("日志 = %+v", a)
	}
	want(t, "已经下线", e.call(t, root, "POST", "/devices/dv_w1/kick", nil, nil), "404 not_found")

	// 登录已经失效、长连接还在的，再点一次能断开。
	e.connect(wang, "dv_w1")
	want(t, "连接还在", e.call(t, root, "POST", "/devices/dv_w1/kick", nil, nil), "204")
	if !slices.Equal(e.kicks, []string{"dv_w1 device_removed", "dv_w1 device_removed"}) || e.Online("dv_w1") {
		t.Errorf("踢下线 = %q", e.kicks)
	}
}

func TestWipeDevice(t *testing.T) {
	e := newEnv(t)
	e.device(t, "dv_60", root, "windows", time.Hour)
	e.device(t, "dv_w1", wang, "windows", time.Hour)
	e.device(t, "dv_w2", wang, "android", 2*time.Hour)
	e.device(t, "dv_web", wang, "web", time.Hour)
	e.connect(wang, "dv_w1")
	var resp protocol.AdminDeviceWipeResponse
	wipe := func(id string) string {
		resp = protocol.AdminDeviceWipeResponse{}
		return e.call(t, root, "POST", "/devices/"+id+"/wipe", nil, &resp)
	}
	want(t, "自己正在用的", wipe("dv_60"), "409 self_operation")
	want(t, "不存在", wipe("dv_x"), "404 not_found")
	want(t, "浏览器", wipe("dv_web"), "400 wipe_not_supported")
	e.logs()

	want(t, "在线", wipe("dv_w1"), "202")
	if resp.Wipe != "delivered" || len(e.kicks) != 0 || !slices.Equal(e.frames, []string{
		`dv_w1 {"kind":"device_wipe","device_id":"dv_w1","msg":"管理员已清除本机的聊天数据，请重新登录"} 4003 wiped`}) {
		t.Errorf("在线终端：%s，踢下线 %q，推送 %q", resp.Wipe, e.kicks, e.frames)
	}
	if s := e.row(t, "SELECT CONCAT(revoke_reason, ' ', revoked_at IS NOT NULL) FROM sessions WHERE device_id = 'dv_w1'"); s != "device_wiped 1" {
		t.Errorf("会话 = %s", s)
	}
	want(t, "离线", wipe("dv_w2"), "202")
	if resp.Wipe != "pending" || len(e.frames) != 1 {
		t.Errorf("离线终端：%s，推送 %q", resp.Wipe, e.frames)
	}
	if a := e.audits; len(a) != 2 || a[0].Summary != "远程擦除 王强的 Windows 终端" || a[0].Detail["online"] != true || a[1].Detail["online"] != false {
		t.Errorf("日志 = %+v", a)
	}
	e.logs()
	want(t, "重复下达", wipe("dv_w1"), "202")
	if resp.Wipe != "delivered" || len(e.frames) != 1 {
		t.Errorf("重复下达：%s，推送 %q", resp.Wipe, e.frames)
	}
	e.connect(wang, "dv_w1", "dv_w2") // 上一次已经提交、却没有返回成功：登录已经失效，长连接还在
	for _, id := range []string{"dv_w1", "dv_w2"} {
		want(t, "还连着时重复下达", wipe(id), "202")
		if f := e.frames; resp.Wipe != "delivered" || e.Online(id) || !strings.HasPrefix(f[len(f)-1], id+` {"kind":"device_wipe"`) {
			t.Errorf("还连着时重复下达 %s：%s，推送 %q", id, resp.Wipe, f)
		}
	}
	if n := e.row(t, "SELECT CONCAT(COUNT(*), '') FROM devices WHERE wipe_delivered_at IS NOT NULL"); n != "2" {
		t.Errorf("记了送达时间的 = %s 个", n)
	}
	e.exec(t, "UPDATE devices SET wipe_delivered_at = NULL WHERE id = 'dv_w2'") // 下面看离线的
	e.wantLogs(t, "重复下达")
	want(t, "已擦除的不能再强制下线", e.call(t, root, "POST", "/devices/dv_w2/kick", nil, nil), "404 not_found")

	// 列表里还看得到进度；离线的终端下次连上时算送达，设备 ID 不能再用。
	state := func() string {
		var list protocol.AdminDeviceListResponse
		want(t, "列表", e.call(t, root, "GET", "/devices?status=all&user_id=9", nil, &list), "200")
		var out []string
		for _, d := range list.Items {
			out = append(out, fmt.Sprint(d.ID, " ", d.Online, " ", d.Wipe))
		}
		return strings.Join(out, ", ")
	}
	if got := state(); got != "dv_w1 false delivered, dv_web false , dv_w2 false pending" {
		t.Errorf("列表 = %s", got)
	}
	if _, err := e.auth.AuthenticateDevice(t.Context(), "at_x", "dv_w2"); err == nil || !strings.Contains(err.Error(), "unauthorized") || !strings.HasSuffix(state(), "dv_w2 false pending") {
		t.Errorf("拿别的令牌建连 = %v，%s", err, state())
	}
	own := "at_dv_w2"
	h := sha256.Sum256([]byte(own))
	e.exec(t, "UPDATE sessions SET access_hash = ? WHERE device_id = 'dv_w2'", h[:])
	if _, err := e.auth.AuthenticateDevice(t.Context(), own, "dv_w2"); err == nil || !strings.Contains(err.Error(), "device_wiped") {
		t.Errorf("擦除后建连 = %v", err)
	}
	if got := state(); !strings.HasSuffix(got, "dv_w2 false delivered") {
		t.Errorf("连上后 = %s", got)
	}
}
