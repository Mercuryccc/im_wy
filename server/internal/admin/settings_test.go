package admin

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

func TestLoginSettings(t *testing.T) {
	e := newEnv(t)
	var resp protocol.AdminLoginSettingsResponse
	want(t, "读", e.call(t, root, "GET", "/settings/login", nil, &resp), "200")
	if !reflect.DeepEqual(resp.Settings, auth.DefaultLoginSettings()) || !reflect.DeepEqual(resp.Defaults, resp.Settings) {
		t.Errorf("默认值 = %+v", resp)
	}
	e.wantLogs(t, "读设置不写日志")

	v := resp.Settings
	v.Password.MinLength = 4
	want(t, "密码太短", e.call(t, root, "PUT", "/settings/login", v, nil),
		`400 invalid_request {"fields":{"password.min_length":"out_of_range"}}`)
	v.Password.MinLength = 10
	v.IPAllowlist = []string{"192.0.3.0/24"}
	want(t, "把自己锁在外面", e.call(t, root, "PUT", "/settings/login", v, nil), `409 self_ip_excluded {"ip":"192.0.2.1"}`)
	v.IPAllowlist = []string{"192.0.2.0/024"}
	want(t, "登录时不认的写法", e.call(t, root, "PUT", "/settings/login", v, nil), `400 invalid_request {"fields":{"ip_allowlist":"invalid"}}`)
	e.wantLogs(t, "失败不写日志")

	v.IPAllowlist = []string{"::ffff:192.0.2.7/120"} // 存成 192.0.2.0/24；httptest 的来源地址是 192.0.2.1
	want(t, "保存", e.call(t, root, "PUT", "/settings/login", v, &resp), "200")
	if resp.Settings.Password.MinLength != 10 || resp.Settings.IPAllowlist[0] != "192.0.2.0/24" {
		t.Errorf("保存后 = %+v", resp.Settings)
	}
	if len(e.audits) != 1 || e.audits[0].Role != "sysadmin" || e.audits[0].Target != "settings:login" ||
		!reflect.DeepEqual(e.audits[0].Detail["changes"], map[string]any{
			"ip_allowlist":        []any{[]any{}, []any{"192.0.2.0/24"}},
			"password.min_length": []any{8.0, 10.0},
		}) {
		t.Errorf("日志 = %+v", e.audits)
	}
}

func TestMessageSettings(t *testing.T) {
	e := newEnv(t)
	v := settings.DefaultMessages()
	for _, n := range []int{49, 1001} {
		v.GroupMaxMembers = n
		want(t, "群成员上限", e.call(t, root, "PUT", "/settings/messages", v, nil),
			`400 invalid_request {"fields":{"group_max_members":"out_of_range"}}`)
	}
	v.GroupMaxMembers = 1000
	var resp protocol.AdminMessageSettingsResponse
	want(t, "保存", e.call(t, root, "PUT", "/settings/messages", v, nil), "200")
	e.wantLogs(t, "保存", "admin.settings.update settings:messages")
	if len(e.frames) != 0 {
		t.Errorf("没有改撤回时限也通知了：%v", e.frames)
	}
	v.RecallWindow = 300
	want(t, "改撤回时限", e.call(t, root, "PUT", "/settings/messages", v, nil), "200")
	if !slices.Equal(e.frames, []string{"recall_window"}) {
		t.Errorf("改撤回时限的通知 = %v", e.frames)
	}
	want(t, "读", e.call(t, root, "GET", "/settings/messages", nil, &resp), "200")
	if resp.Settings.GroupMaxMembers != 1000 || resp.Defaults.GroupMaxMembers != 500 {
		t.Errorf("读到 %+v", resp)
	}
}

func TestRetentionPreview(t *testing.T) {
	e := newEnv(t)
	for path, code := range map[string]string{
		"": `400 invalid_request {"fields":{"message_keep_years":"required"}}`,
		"?message_keep_years=31&file_keep_years=-1": `400 invalid_request {"fields":{"file_keep_years":"out_of_range","message_keep_years":"out_of_range"}}`,
		"?message_keep_years=x":                     `400 invalid_request {"fields":{"query":"invalid"}}`,
	} {
		want(t, path, e.call(t, root, "GET", "/retention/preview"+path, nil, nil), code)
	}
	e.now = time.Date(2027, 1, 10, 2, 0, 0, 0, time.Local) // 下一次清理是 11 日 01:00
	cutoff := time.Date(2024, 1, 11, 0, 0, 0, 0, time.Local)
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (UNHEX(REPEAT('01', 16)), 100, 'x', ?)", t0)
	for i, at := range []time.Time{cutoff.Add(-time.Millisecond), cutoff.Add(-time.Hour), cutoff} {
		e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, kind, content, content_text, hlc, created_at)
			VALUES (1, ?, UNHEX(REPEAT(LPAD(?, 2, '0'), 16)), 'user', 'text', '{}', '', 0, ?)`, i+1, i+1, at.UTC())
		for _, p := range []string{"chat", "open", "space"} {
			e.exec(t, `INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, created_at)
				VALUES (UNHEX(REPEAT('01', 16)), 'a', 'text/plain', 'user', 1, ?, ?)`, p, at.UTC())
		}
	}
	var got protocol.AdminRetentionPreview
	want(t, "预估", e.call(t, root, "GET", "/retention/preview?message_keep_years=3", nil, &got), "200")
	if !got.RunAt.Equal(time.Date(2027, 1, 11, 1, 0, 0, 0, time.Local)) || got.MessagesBefore == nil || !got.MessagesBefore.Equal(cutoff) ||
		got.MessageCount != 2 || got.FilesBefore != nil || got.FileCount != 0 {
		t.Errorf("消息预估 = %+v", got)
	}
	want(t, "预估", e.call(t, root, "GET", "/retention/preview?file_keep_years=3", nil, &got), "200")
	if got.FileCount != 4 || got.FileBytes != 400 {
		t.Errorf("文件预估 = %+v", got)
	}
}
