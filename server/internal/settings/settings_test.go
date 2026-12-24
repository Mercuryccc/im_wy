package settings

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

func TestCheckLogin(t *testing.T) {
	def := auth.DefaultLoginSettings()
	if f := CheckLogin(&def); len(f) != 0 {
		t.Fatalf("默认值不合格：%v", f)
	}
	twice := auth.DefaultLoginSettings()
	twice.IPAllowlist = []string{"10.10.0.0/16", "10.10.3.5/16", "10.0.0.1/32", "10.0.0.1"}
	if f := CheckLogin(&twice); len(f) != 0 || !slices.Equal(twice.IPAllowlist, []string{"10.10.0.0/16", "10.0.0.1"}) {
		t.Errorf("同一段的两种写法应该只留一条：%v %v", twice.IPAllowlist, f)
	}
	twice.IPAllowlist = nil
	if CheckLogin(&twice); twice.IPAllowlist == nil {
		t.Error("空名单应该是 []，不能是 null")
	}
	for _, c := range []struct {
		field, reason string
		change        func(*protocol.AdminLoginSettings)
	}{
		{"ip_allowlist", "invalid", func(v *protocol.AdminLoginSettings) { v.IPAllowlist = []string{"10.0.0.0/33"} }},
		{"ip_allowlist", "invalid", func(v *protocol.AdminLoginSettings) { v.IPAllowlist = []string{"127.0.0.1", "10.0.0.0/08"} }},
		{"ip_allowlist", "too_many", func(v *protocol.AdminLoginSettings) {
			v.IPAllowlist = strings.Fields(strings.Repeat("10.0.0.1 ", 101))
		}},
		{"device_limits", "invalid", func(v *protocol.AdminLoginSettings) { v.DeviceLimits = v.DeviceLimits[:2] }},
		{"device_limits", "out_of_range", func(v *protocol.AdminLoginSettings) { v.DeviceLimits[0].Max = 6 }},
		{"on_exceed", "invalid", func(v *protocol.AdminLoginSettings) { v.OnExceed = "x" }},
		{"password.min_length", "out_of_range", func(v *protocol.AdminLoginSettings) { v.Password.MinLength = 7 }},
		{"password.rules", "invalid", func(v *protocol.AdminLoginSettings) { v.Password.Rules = []string{"digit", "digit"} }},
		{"password.min_char_classes", "out_of_range", func(v *protocol.AdminLoginSettings) { v.Password.Rules = []string{"char_classes"} }},
		{"password.lock_threshold", "out_of_range", func(v *protocol.AdminLoginSettings) { v.Password.LockThreshold = 11 }},
		{"password.lock_duration", "out_of_range", func(v *protocol.AdminLoginSettings) { v.Password.LockDuration = 299 }},
	} {
		v := auth.DefaultLoginSettings()
		c.change(&v)
		if f := CheckLogin(&v); len(f) != 1 || f[c.field] != c.reason {
			t.Errorf("%s：得到 %v，应为 %s", c.field, f, c.reason)
		}
	}
}

func TestCheckMessages(t *testing.T) {
	def := DefaultMessages()
	if f := CheckMessages(&def); len(f) != 0 {
		t.Fatalf("默认值不合格：%v", f)
	}
	for _, c := range []struct {
		field, reason string
		change        func(*protocol.AdminMessageSettings)
	}{
		{"recall_window", "out_of_range", func(v *protocol.AdminMessageSettings) { v.RecallWindow = 90 }},
		{"group_max_members", "out_of_range", func(v *protocol.AdminMessageSettings) { v.GroupMaxMembers = 49 }},
		{"group_max_members", "out_of_range", func(v *protocol.AdminMessageSettings) { v.GroupMaxMembers = 1001 }},
		{"max_file_size", "out_of_range", func(v *protocol.AdminMessageSettings) { v.MaxFileSize = 4<<30 + 1 }},
		{"type_rule", "invalid", func(v *protocol.AdminMessageSettings) { v.TypeRule = "" }},
		{"extensions", "required", func(v *protocol.AdminMessageSettings) { v.TypeRule = "whitelist" }},
		{"extensions", "invalid", func(v *protocol.AdminMessageSettings) { v.Extensions = []string{".exe"} }},
		{"extensions", "invalid", func(v *protocol.AdminMessageSettings) { v.Extensions = []string{"EXE"} }},
		{"dept_space_quota", "out_of_range", func(v *protocol.AdminMessageSettings) { v.DeptSpaceQuota = 0 }},
		{"trash_keep_days", "out_of_range", func(v *protocol.AdminMessageSettings) { v.TrashKeepDays = 366 }},
		{"message_retention.keep_years", "out_of_range", func(v *protocol.AdminMessageSettings) { v.MessageRetention.KeepYears = 0 }},
		{"file_retention.keep_years", "out_of_range", func(v *protocol.AdminMessageSettings) { v.FileRetention.KeepYears = 31 }},
		{"audit_log_keep_months", "out_of_range", func(v *protocol.AdminMessageSettings) { v.AuditLogKeepMonths = 5 }},
	} {
		v := DefaultMessages()
		c.change(&v)
		if f := CheckMessages(&v); len(f) != 1 || f[c.field] != c.reason {
			t.Errorf("%s：得到 %v，应为 %s", c.field, f, c.reason)
		}
	}
	for _, n := range []int{50, 1000} {
		v := DefaultMessages()
		v.GroupMaxMembers = n
		if f := CheckMessages(&v); len(f) != 0 {
			t.Errorf("群成员上限 %d：%v", n, f)
		}
	}
}

func TestStore(t *testing.T) {
	ctx := context.Background()
	s := New(mysqltest.New(t))
	if v, err := s.LoginSettings(ctx); err != nil || !reflect.DeepEqual(v, auth.DefaultLoginSettings()) {
		t.Fatalf("没存过时 = %+v，%v，应为默认值", v, err)
	}
	if v, err := s.SSOSettings(ctx, s.q); err != nil || v.SessionTTL != 28800 || v.IdleTimeout != 7200 || !v.SLOEnabled || !v.WorkbenchLoginEnabled {
		t.Errorf("统一认证默认 = %+v，%v", v, err)
	}
	set := protocol.SSOSettings{SessionTTL: 14400, IdleTimeout: 1800}
	if old, err := s.SetSSO(ctx, 9, set); err != nil || old != defaultSSO() {
		t.Errorf("统一认证的旧值 = %+v，%v", old, err)
	}
	if v, err := s.SSOSettings(ctx, s.q); err != nil || v != set {
		t.Errorf("统一认证 = %+v，%v", v, err)
	}
	next := DefaultMessages()
	next.RecallWindow, next.Extensions = 600, []string{"exe"}
	if old, err := s.SetMessages(ctx, 9, next); err != nil || !reflect.DeepEqual(old, DefaultMessages()) {
		t.Fatalf("第一次保存返回的旧值 = %+v，%v", old, err)
	}
	if old, err := s.SetMessages(ctx, 9, DefaultMessages()); err != nil || !reflect.DeepEqual(old, next) {
		t.Fatalf("第二次保存返回的旧值 = %+v，%v", old, err)
	}
	fields := DefaultFields()
	fields.Items[0].Scope = protocol.AdminFieldScopeSameDept
	fields.Overrides = []protocol.AdminFieldOverride{{UserID: 12, Field: protocol.OrgFieldPhone, Scope: protocol.AdminFieldScopeNobody}}
	if _, err := s.SetFields(ctx, 9, fields); err != nil {
		t.Fatal(err)
	}
	want := org.FieldScopes{Default: map[string]string{"phone": "same_dept", "extension": "all", "office": "all"},
		Overrides: map[int64]map[string]string{12: {"phone": "nobody"}}}
	if got, err := s.FieldScopes(ctx); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("字段可见范围 = %+v，%v", got, err)
	}
}

func TestRetentionCutoff(t *testing.T) {
	at := time.Date(2027, 1, 11, 1, 0, 0, 0, time.Local)
	if got := RetentionCutoff(at.UTC(), 3); !got.Equal(time.Date(2024, 1, 11, 0, 0, 0, 0, time.Local)) {
		t.Errorf("截止时间 = %v", got)
	}
}
