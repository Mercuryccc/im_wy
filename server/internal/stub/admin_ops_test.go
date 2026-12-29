package stub

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestAdminImport(t *testing.T) {
	s, srv := newTestServer(t, func(s *Server) { s.adminDB().importDelay = 200 * time.Millisecond })
	sys := adminToken(t, srv, "IT0021")
	const imp = "/api/v1/admin/import"

	// 静态路径 /import/template 与 /import/:import_id 并存。
	r, h := adminRaw(t, srv, sys, http.MethodGet, imp+"/template", "", nil)
	if r.status != http.StatusOK || h.Get("Content-Type") != adminXLSXMime || !strings.Contains(adminSheetXML(t, r.body, 2), "部门路径") {
		t.Fatalf("template: %d %v", r.status, h)
	}
	if !strings.Contains(adminSheetXML(t, r.body, 1), "办公室") {
		t.Fatal("模板里没有办公室")
	}
	dept := adminToken(t, srv, "IT0002")
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, imp+"/template", nil), http.StatusForbidden, protocol.CodeForbidden)

	e := apiErr(t, adminUpload(t, srv, sys, "人员.txt", []byte("hello")), http.StatusBadRequest, protocol.CodeAdminImportBadFile)
	if e.Details["reason"] != "not_xlsx" {
		t.Fatalf("bad file = %v", e.Details)
	}
	apiErr(t, adminUpload(t, srv, sys, "人员.xlsx", []byte("not a zip")), http.StatusBadRequest, protocol.CodeAdminImportBadFile)
	r, _ = adminRaw(t, srv, sys, http.MethodPost, imp, "application/json", strings.NewReader("{}"))
	apiErr(t, r, http.StatusBadRequest, protocol.CodeInvalidRequest)

	file := adminXLSX([]adminSheet{{name: "人员", rows: [][]string{{"姓名"}}}})
	up := adminWant[protocol.AdminImport](t, adminUpload(t, srv, sys, "12月新人.xlsx", file), http.StatusCreated)
	if up.Status != protocol.AdminImportChecked || up.FileName != "12月新人.xlsx" || up.UserRows != 18 || up.OKRows != 16 ||
		up.ErrorRows != 1 || up.ConfirmRows != 1 || len(up.Issues) != 2 || up.ExpiresAt.Sub(up.CreatedAt) != 30*time.Minute {
		t.Fatalf("upload = %+v", up)
	}
	if is := up.Issues; is[0].Row != 9 || is[0].Code != protocol.AdminIssueEmployeeNoExists || is[0].Msg != "工号 IT0012 已存在（运维组 · 张伟）" ||
		is[1].Row != 16 || is[1].Level != protocol.AdminIssueConfirm || is[1].Code != protocol.AdminIssueDeptNotFound {
		t.Fatalf("issues = %+v", is)
	}
	path := imp + "/" + strconv.FormatInt(up.ID, 10)
	if got := adminWant[protocol.AdminImport](t, adminDo(t, srv, sys, http.MethodGet, path, nil), http.StatusOK); got.ID != up.ID || got.Status != protocol.AdminImportChecked {
		t.Fatalf("get = %+v", got)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, imp+"/99999", nil), http.StatusNotFound, protocol.CodeNotFound)
	r, _ = adminRaw(t, srv, sys, http.MethodGet, path+"/issues", "", nil)
	if x := adminSheetXML(t, r.body, 1); r.status != http.StatusOK || !strings.Contains(x, "后勤处") || !strings.Contains(x, "不导入") {
		t.Fatalf("issues file: %d %s", r.status, x)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, path+"/passwords", nil), http.StatusGone, protocol.CodeAdminPasswordsUnavailable)

	other := adminWant[protocol.AdminImport](t, adminUpload(t, srv, sys, "另一份.xlsx", file), http.StatusCreated)
	before := 0
	adminLocked(s, func() { before = len(s.users) })
	got := adminWant[protocol.AdminImport](t, adminDo(t, srv, sys, http.MethodPost, path+"/confirm", nil), http.StatusAccepted)
	if got.Status != protocol.AdminImportImporting {
		t.Fatalf("confirm = %+v", got)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, path+"/confirm", nil), http.StatusGone, protocol.CodeAdminImportExpired)
	e = apiErr(t, adminDo(t, srv, sys, http.MethodPost, imp+"/"+strconv.FormatInt(other.ID, 10)+"/confirm", nil), http.StatusConflict, protocol.CodeConflict)
	if e.Details["import_id"] != float64(up.ID) {
		t.Fatalf("conflict = %v", e.Details)
	}
	adminWaitFor(t, "import done", func() bool {
		return adminWant[protocol.AdminImport](t, adminDo(t, srv, sys, http.MethodGet, path, nil), http.StatusOK).Status == protocol.AdminImportDone
	})
	done := adminWant[protocol.AdminImport](t, adminDo(t, srv, sys, http.MethodGet, path, nil), http.StatusOK)
	if res := done.Result; res == nil || res.CreatedUsers != 16 || res.SkippedRows != 2 || !res.PasswordsAvailable || res.PasswordsExpireAt == nil {
		t.Fatalf("done = %+v", done)
	}
	adminLocked(s, func() {
		if len(s.users) != before+16 {
			t.Errorf("users %d -> %d", before, len(s.users))
		}
	})
	list := adminWant[protocol.AdminUserListResponse](t, adminDo(t, srv, sys, http.MethodGet,
		"/api/v1/admin/users?source=import&state=not_activated&dept_id=32&direct_only=true", nil), http.StatusOK)
	if list.Total != 8 {
		t.Fatalf("imported in 32 = %d", list.Total)
	}

	r, h = adminRaw(t, srv, sys, http.MethodGet, path+"/passwords", "", nil)
	x := adminSheetXML(t, r.body, 1)
	if r.status != http.StatusOK || !strings.Contains(h.Get("Content-Disposition"), "filename=\"初始密码-"+strconv.FormatInt(up.ID, 10)+".xlsx\"") ||
		strings.Count(x, "<row ") != 17 {
		t.Fatalf("passwords: %d %v", r.status, h)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, path+"/passwords", nil), http.StatusGone, protocol.CodeAdminPasswordsUnavailable)
	for _, action := range []string{"admin.import.upload", "admin.import.issues_download", "admin.import.passwords_download"} {
		if len(adminLogs(s, action)) == 0 {
			t.Fatalf("no %s log", action)
		}
	}
	if c := adminLogs(s, "admin.import.confirm"); len(c) != 2 || c[1].Detail["created_users"] != float64(16) {
		t.Fatalf("admin.import.confirm = %+v", c)
	}

	// 30 分钟没确认：作废。
	adminLocked(s, func() { s.now = func() time.Time { return time.Now().Add(31 * time.Minute) } })
	if got = adminWant[protocol.AdminImport](t, adminDo(t, srv, sys, http.MethodGet, imp+"/"+strconv.FormatInt(other.ID, 10), nil),
		http.StatusOK); got.Status != protocol.AdminImportExpired {
		t.Fatalf("expired = %+v", got)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, imp+"/"+strconv.FormatInt(other.ID, 10)+"/confirm", nil), http.StatusGone, protocol.CodeAdminImportExpired)
}

// 上传以后工号被占用的行，写入时跳过，说明是哪一行。
func TestAdminImportLateIssues(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	imp := "/api/v1/admin/import"
	file := adminXLSX([]adminSheet{{name: "人员", rows: [][]string{{"姓名"}}}})
	up := adminWant[protocol.AdminImport](t, adminUpload(t, srv, sys, "名单.xlsx", file), http.StatusCreated)
	adminLocked(s, func() { s.users[35].username = s.adminDB().imports[up.ID].rows[0][1] })
	path := imp + "/" + strconv.FormatInt(up.ID, 10)
	adminWant[protocol.AdminImport](t, adminDo(t, srv, sys, http.MethodPost, path+"/confirm", nil), http.StatusAccepted)
	var res *protocol.AdminImportResult
	adminWaitFor(t, "import done", func() bool {
		res = adminWant[protocol.AdminImport](t, adminDo(t, srv, sys, http.MethodGet, path, nil), http.StatusOK).Result
		return res != nil
	})
	if res.CreatedUsers != 15 || res.SkippedRows != 3 || len(res.LateIssues) != 1 || res.LateIssues[0].Row != 2 || res.LateIssues[0].Code != protocol.AdminIssueEmployeeNoExists {
		t.Fatalf("result = %+v", res)
	}
	r, _ := adminRaw(t, srv, sys, http.MethodGet, path+"/issues", "", nil)
	if x := adminSheetXML(t, r.body, 1); strings.Count(x, "<row ") != 4 {
		t.Fatalf("issues file: %s", x)
	}
}

// 建连时上报的终端名称记进列表：去掉首尾空白，空的不改，和真实服务一样。
func TestDeviceNameOnConnect(t *testing.T) {
	_, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	l := login(t, srv, "IT0012", protocol.PlatformWindows)
	for _, name := range []string{" PC-9 ", "  ", ""} {
		if f := dial(t, srv).request(protocol.FrameAuth, protocol.WSAuthRequest{Token: l.AccessToken, DeviceID: l.DeviceID, ClientVersion: "1.0.0", DeviceName: name}); !f.OK {
			t.Fatalf("auth = %+v", f)
		}
		r := adminWant[protocol.AdminDeviceListResponse](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/devices?platform=windows", nil), http.StatusOK)
		if len(r.Items) != 1 || r.Items[0].Name != "PC-9" {
			t.Errorf("上报 %q 以后 = %+v", name, r.Items)
		}
	}
}

func TestAdminDevices(t *testing.T) {
	s, srv := newTestServer(t)
	sysL := login(t, srv, "IT0021", protocol.PlatformWeb)
	sys := sysL.AccessToken
	const devices = "/api/v1/admin/devices"
	list := func(query string) protocol.AdminDeviceListResponse {
		t.Helper()
		return adminWant[protocol.AdminDeviceListResponse](t, adminDo(t, srv, sys, http.MethodGet, devices+query, nil), http.StatusOK)
	}

	win := login(t, srv, "IT0012", protocol.PlatformWindows)
	c := authed(t, srv, win)
	web := login(t, srv, "IT0012", protocol.PlatformWeb)
	online := list("")
	if online.Total != 1 || online.Items[0].ID != win.DeviceID || online.Items[0].Username != "IT0012" || !online.Items[0].Online || online.Items[0].LastSeenAt == nil ||
		online.OnlineDevices != 1 || online.OnlineUsers != 1 {
		t.Fatalf("online = %+v", online)
	}
	all := list("?status=all")
	cur := 0
	for _, d := range all.Items {
		if d.Current {
			cur++
			if d.ID != sysL.DeviceID {
				t.Fatalf("current = %+v", d)
			}
		}
	}
	if all.Total != 3 || cur != 1 {
		t.Fatalf("all = %+v", all)
	}
	if p := list("?status=all&user_id=17&platform=web"); p.Total != 1 || p.Items[0].ID != web.DeviceID || p.Items[0].Online {
		t.Fatalf("filtered = %+v", p)
	}
	if p := list("?status=all&q=张&page_size=1&page=2"); p.Total != 2 || len(p.Items) != 1 {
		t.Fatalf("q = %+v", p)
	}
	for _, q := range []string{"?status=bogus", "?platform=mac", "?page_size=101"} {
		apiErr(t, adminDo(t, srv, sys, http.MethodGet, devices+q, nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}

	apiErr(t, adminDo(t, srv, sys, http.MethodPost, devices+"/"+sysL.DeviceID+"/kick", nil), http.StatusConflict, protocol.CodeAdminSelfOperation)
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, devices+"/dv_nope/kick", nil), http.StatusNotFound, protocol.CodeNotFound)
	if r := adminDo(t, srv, sys, http.MethodPost, devices+"/"+win.DeviceID+"/kick", nil); r.status != http.StatusNoContent {
		t.Fatalf("kick: %d %s", r.status, r.body)
	}
	if k := decode[protocol.WSKickedEvent](t, c.read().D); k.Reason != protocol.WSKickDeviceRemoved {
		t.Fatalf("kicked = %+v", k)
	}
	c.expectClose(protocol.WSCloseKicked)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/auth/me", win.AccessToken, "", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, devices+"/"+win.DeviceID+"/kick", nil), http.StatusNotFound, protocol.CodeNotFound)
	if k := adminLogs(s, "admin.device.kick"); len(k) != 2 || k[1].Target != "device:"+win.DeviceID || k[1].Summary != "张伟的 Windows 终端" {
		t.Fatalf("admin.device.kick = %+v", k)
	}

	// 登录失效以后还找得到；浏览器不列。
	if p := list("?status=logged_out"); p.Total != 1 || p.Items[0].ID != win.DeviceID || p.Items[0].Online {
		t.Fatalf("logged out = %+v", p)
	}

	apiErr(t, adminDo(t, srv, sys, http.MethodPost, devices+"/"+web.DeviceID+"/wipe", nil), http.StatusBadRequest, protocol.CodeAdminWipeNotSupported)
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, devices+"/"+sysL.DeviceID+"/wipe", nil), http.StatusConflict, protocol.CodeAdminSelfOperation)
	and := login(t, srv, "IT0012", protocol.PlatformAndroid)
	ca := authed(t, srv, and)
	wipe := func(id string) string {
		t.Helper()
		return adminWant[protocol.AdminDeviceWipeResponse](t, adminDo(t, srv, sys, http.MethodPost, devices+"/"+id+"/wipe", nil), http.StatusAccepted).Wipe
	}
	if w := wipe(and.DeviceID); w != protocol.AdminWipeDelivered {
		t.Fatalf("wipe online = %s", w)
	}
	f := ca.read()
	if ev := decode[protocol.AdminDeviceWipeEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventDeviceWipe || ev.DeviceID != and.DeviceID {
		t.Fatalf("wipe frame = %+v", f)
	}
	ca.expectClose(protocol.WSCloseKicked)
	if w := wipe(and.DeviceID); w != protocol.AdminWipeDelivered {
		t.Fatalf("wipe again = %s", w)
	}
	hm := login(t, srv, "IT0019", protocol.PlatformHarmony)
	if w := wipe(hm.DeviceID); w != protocol.AdminWipePending {
		t.Fatalf("wipe offline = %s", w)
	}
	if again := login(t, srv, "IT0012", protocol.PlatformAndroid); again.DeviceID == and.DeviceID {
		t.Fatal("wiped device id reused")
	}
	wiped := 0
	for _, d := range list("?status=all").Items {
		if d.Wipe != "" {
			wiped++
		}
	}
	if wiped != 2 || len(adminLogs(s, "admin.device.wipe")) != 2 {
		t.Fatalf("wiped = %d", wiped)
	}
	gone := func() string { // 清除送达以前还列着，带着进度
		for _, d := range list("?status=logged_out").Items {
			if d.ID == win.DeviceID {
				return d.Wipe
			}
		}
		return "不在"
	}
	if w := wipe(win.DeviceID); w != protocol.AdminWipePending || gone() != protocol.AdminWipePending {
		t.Fatalf("wipe logged out = %s, %s", w, gone())
	}
	adminLocked(s, func() { s.byName["IT0012"].disabled = true })
	body := protocol.AuthLoginRequest{Username: "IT0012", Password: samplePassword, Device: protocol.AuthLoginDevice{Platform: protocol.PlatformWindows, ID: win.DeviceID}}
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/auth/login", "", "", body), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
	if g := gone(); g != "不在" {
		t.Fatalf("delivered = %s", g)
	}
	if n := len(adminLogs(s, "admin.device.query")); n != 7 { // 第 2 页和参数错误不写
		t.Fatalf("admin.device.query x%d", n)
	}
	dept := adminToken(t, srv, "IT0002")
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, devices, nil), http.StatusForbidden, protocol.CodeForbidden)
}

func TestAdminSettings(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	const loginPath, msgPath = "/api/v1/admin/settings/login", "/api/v1/admin/settings/messages"

	ls := adminWant[protocol.AdminLoginSettingsResponse](t, adminDo(t, srv, sys, http.MethodGet, loginPath, nil), http.StatusOK)
	if len(ls.Settings.DeviceLimits) != 3 || ls.Settings.IPAllowlist == nil || ls.Defaults.Password.MinLength != 8 {
		t.Fatalf("login settings = %+v", ls)
	}
	next := ls.Settings
	next.IPAllowlist = []string{"10.0.0.0/8"}
	e := apiErr(t, adminDo(t, srv, sys, http.MethodPut, loginPath, next), http.StatusConflict, protocol.CodeAdminSelfIPExcluded)
	if e.Details["ip"] != "127.0.0.1" {
		t.Fatalf("self ip = %v", e.Details)
	}
	next.IPAllowlist = []string{"10.0.0.0/8", "127.0.0.1", "10.1.2.3/8", "127.0.0.1/32"} // 后两条只是前两条的另一种写法
	next.Password.MinLength = 16
	if got := adminWant[protocol.AdminLoginSettingsResponse](t, adminDo(t, srv, sys, http.MethodPut, loginPath, next), http.StatusOK); got.Settings.Password.MinLength != 16 ||
		len(got.Settings.IPAllowlist) != 2 {
		t.Fatalf("put login = %+v", got)
	}
	up := adminLogs(s, "admin.settings.update")
	if ch, _ := up[len(up)-1].Detail["changes"].(map[string]any); up[len(up)-1].Target != "settings:login" || ch["password.min_length"] == nil {
		t.Fatalf("settings log = %+v", up[len(up)-1])
	}
	pw := adminWant[protocol.AdminPasswordResetResponse](t, adminDo(t, srv, sys, http.MethodPost, "/api/v1/admin/users/17/reset-password", nil), http.StatusOK)
	if len(pw.InitialPassword) != 16 {
		t.Fatalf("password = %q", pw.InitialPassword)
	}
	bad := next
	bad.Password.MinLength, bad.OnExceed, bad.DeviceLimits, bad.IPAllowlist = 6, "x", nil, []string{"10.0.0.300"}
	f := adminFields(t, apiErr(t, adminDo(t, srv, sys, http.MethodPut, loginPath, bad), http.StatusBadRequest, protocol.CodeInvalidRequest))
	for _, k := range []string{"password.min_length", "on_exceed", "device_limits", "ip_allowlist"} {
		if f[k] == nil {
			t.Fatalf("fields = %v", f)
		}
	}

	ms := adminWant[protocol.AdminMessageSettingsResponse](t, adminDo(t, srv, sys, http.MethodGet, msgPath, nil), http.StatusOK)
	if ms.Settings.RecallWindow != 120 || ms.Settings.Extensions == nil || ms.Defaults.FileRetention.KeepYears != 5 {
		t.Fatalf("message settings = %+v", ms)
	}
	ws := authed(t, srv, login(t, srv, "IT0021", protocol.PlatformAndroid))
	m := ms.Settings
	m.RecallWindow, m.TypeRule, m.Extensions = 300, protocol.AdminTypeRuleWhitelist, []string{"pdf", "docx"}
	if got := adminWant[protocol.AdminMessageSettingsResponse](t, adminDo(t, srv, sys, http.MethodPut, msgPath, m), http.StatusOK); got.Settings.RecallWindow != 300 {
		t.Fatalf("put messages = %+v", got)
	}
	if f := ws.read(); f.T != protocol.FrameEventPush || string(f.D) != `{"kind":"msg_settings","recall_window":300}` {
		t.Fatalf("撤回时限的推送 = %s %s", f.T, f.D)
	}
	m.RecallWindow, m.Extensions, m.AuditLogKeepMonths = 90, []string{}, 3
	f = adminFields(t, apiErr(t, adminDo(t, srv, sys, http.MethodPut, msgPath, m), http.StatusBadRequest, protocol.CodeInvalidRequest))
	if f["recall_window"] == nil || f["extensions"] == nil || f["audit_log_keep_months"] == nil {
		t.Fatalf("fields = %v", f)
	}

	const preview = "/api/v1/admin/retention/preview"
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, preview, nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, preview+"?message_keep_years=31", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	p := adminWant[protocol.AdminRetentionPreview](t, adminDo(t, srv, sys, http.MethodGet, preview+"?message_keep_years=1", nil), http.StatusOK)
	if !p.RunAt.After(time.Now()) || p.MessagesBefore == nil || p.FilesBefore != nil || p.RunAt.Sub(*p.MessagesBefore) < 365*24*time.Hour {
		t.Fatalf("preview = %+v", p)
	}

	dept := adminToken(t, srv, "IT0002")
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, loginPath, nil), http.StatusForbidden, protocol.CodeForbidden)
}
