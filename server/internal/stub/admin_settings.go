package stub

// 管理后台 · 系统参数：docs/api/http/admin.md「登录限制与密码策略」「消息与文件设置」的接口桩。
// 设置只存在本模块里，只影响本模块（新建、重置密码时的初始密码长度和是否强制改密）；登录、上传等别的模块不读它。

import (
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"im/server/internal/protocol"
)

const (
	adminIPAllowMax   = 100
	adminExtMax       = 200
	adminRetentionMax = 30
)

func adminLoginDefaults() protocol.AdminLoginSettings {
	return protocol.AdminLoginSettings{
		IPAllowlist: []string{},
		DeviceLimits: []protocol.AuthDeviceLimit{{Class: protocol.AuthDeviceClassWindows, Max: 1},
			{Class: protocol.AuthDeviceClassWeb, Max: 1}, {Class: protocol.AuthDeviceClassMobile, Max: 1}},
		OnExceed: protocol.AuthOnExceedKickOldest,
		Password: protocol.AdminPasswordPolicy{MinLength: 8,
			Rules:         []string{protocol.AuthPwRuleUpperLower, protocol.AuthPwRuleDigit, protocol.AuthPwRuleNotUsername},
			LockThreshold: 5, LockDuration: 900, ForceChangeAfterReset: true},
	}
}

func adminMessageDefaults() protocol.AdminMessageSettings {
	return protocol.AdminMessageSettings{
		RecallWindow: 120, GroupMaxMembers: 500, MaxFileSize: 4 << 30, TypeRule: protocol.AdminTypeRuleBlacklist,
		Extensions: []string{}, DeptSpaceQuota: 200 << 30, GroupSpaceQuota: 20 << 30, PersonalSpaceQuota: 5 << 30,
		TrashKeepDays: 30, MessageRetention: protocol.AdminRetention{KeepYears: 3},
		FileRetention: protocol.AdminRetention{KeepYears: 5},
	}
}

// adminFlatten 把嵌套对象展开成“a.b”形式的键。
func adminFlatten(prefix string, m map[string]any, out map[string]any) {
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			adminFlatten(prefix+k+".", sub, out)
			continue
		}
		out[prefix+k] = v
	}
}

// adminDiff 是设置修改日志的 changes：{字段: [旧值, 新值]}，只列有变化的字段。
func adminDiff(before, after any) map[string]any {
	a, b := map[string]any{}, map[string]any{}
	adminFlatten("", details(before), a)
	adminFlatten("", details(after), b)
	out := map[string]any{}
	for k, v := range b {
		if !reflect.DeepEqual(a[k], v) {
			out[k] = []any{a[k], v}
		}
	}
	for k, v := range a {
		if _, ok := b[k]; !ok {
			out[k] = []any{v, nil}
		}
	}
	return out
}

// adminIPAllowed 判断 ip 是否在允许的网段里。
func adminIPAllowed(ip string, list []string) bool {
	addr := net.ParseIP(ip)
	for _, item := range list {
		if _, n, err := net.ParseCIDR(item); err == nil {
			if addr != nil && n.Contains(addr) {
				return true
			}
		} else if a := net.ParseIP(item); a != nil && a.Equal(addr) {
			return true
		}
	}
	return false
}

func (s *Server) adminGetLoginSettings(_ *adminReq) (int, any, *apiError) {
	return http.StatusOK, protocol.AdminLoginSettingsResponse{Settings: s.adminDB().login, Defaults: adminLoginDefaults()}, nil
}

func (s *Server) adminPutLoginSettings(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminLoginSettings
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	if req.IPAllowlist == nil {
		req.IPAllowlist = []string{}
	}
	if len(req.IPAllowlist) > adminIPAllowMax {
		fields["ip_allowlist"] = "too_many"
	}
	for i, item := range req.IPAllowlist {
		item = strings.TrimSpace(item)
		req.IPAllowlist[i] = item
		if _, _, err := net.ParseCIDR(item); err != nil && net.ParseIP(item) == nil {
			fields["ip_allowlist"] = "invalid"
		}
	}
	classes := []string{protocol.AuthDeviceClassWindows, protocol.AuthDeviceClassWeb, protocol.AuthDeviceClassMobile}
	var seen []string
	for _, l := range req.DeviceLimits {
		switch {
		case !slices.Contains(classes, l.Class) || slices.Contains(seen, l.Class):
			fields["device_limits"] = "invalid"
		case l.Max < 1 || l.Max > 5:
			fields["device_limits"] = "out_of_range"
		}
		seen = append(seen, l.Class)
	}
	if len(seen) != len(classes) {
		fields["device_limits"] = "invalid" // windows、web、mobile 各一项
	}
	if req.OnExceed != protocol.AuthOnExceedKickOldest && req.OnExceed != protocol.AuthOnExceedReject {
		fields["on_exceed"] = "invalid"
	}
	pw := &req.Password
	if pw.MinLength < 8 || pw.MinLength > 32 {
		fields["password.min_length"] = "out_of_range"
	}
	rules := []string{protocol.AuthPwRuleUpperLower, protocol.AuthPwRuleDigit, protocol.AuthPwRuleCharClasses, protocol.AuthPwRuleNotUsername}
	if pw.Rules == nil {
		pw.Rules = []string{}
	}
	for i, rule := range pw.Rules {
		if !slices.Contains(rules, rule) || slices.Contains(pw.Rules[:i], rule) {
			fields["password.rules"] = "invalid"
		}
	}
	if slices.Contains(pw.Rules, protocol.AuthPwRuleCharClasses) {
		if pw.MinCharClasses < 2 || pw.MinCharClasses > 4 {
			fields["password.min_char_classes"] = "out_of_range"
		}
	} else {
		pw.MinCharClasses = 0
	}
	if pw.LockThreshold < 3 || pw.LockThreshold > 10 {
		fields["password.lock_threshold"] = "out_of_range"
	}
	if pw.LockDuration < 300 || pw.LockDuration > 86400 {
		fields["password.lock_duration"] = "out_of_range"
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	if ip := r.c.ClientIP(); len(req.IPAllowlist) > 0 && !adminIPAllowed(ip, req.IPAllowlist) {
		return 0, nil, fail(http.StatusConflict, protocol.CodeAdminSelfIPExcluded, "保存后你当前的 IP 将不能再登录",
			map[string]any{"ip": ip})
	}
	st := s.adminDB()
	changes := adminDiff(st.login, req)
	st.login = req
	s.adminLog(r, "admin.settings.update", "settings:login", "登录限制与密码策略", "修改登录限制与密码策略",
		map[string]any{"changes": changes})
	return http.StatusOK, protocol.AdminLoginSettingsResponse{Settings: st.login, Defaults: adminLoginDefaults()}, nil
}

func (s *Server) adminGetMessageSettings(_ *adminReq) (int, any, *apiError) {
	return http.StatusOK, protocol.AdminMessageSettingsResponse{Settings: s.adminDB().messages, Defaults: adminMessageDefaults()}, nil
}

func (s *Server) adminPutMessageSettings(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminMessageSettings
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	if req.RecallWindow < 60 || req.RecallWindow > 86400 || req.RecallWindow%60 != 0 {
		fields["recall_window"] = "out_of_range"
	}
	if req.GroupMaxMembers < 50 || req.GroupMaxMembers > 1000 {
		fields["group_max_members"] = "out_of_range"
	}
	if req.MaxFileSize < 1<<20 || req.MaxFileSize > 4<<30 {
		fields["max_file_size"] = "out_of_range"
	}
	if req.TypeRule != protocol.AdminTypeRuleBlacklist && req.TypeRule != protocol.AdminTypeRuleWhitelist {
		fields["type_rule"] = "invalid"
	}
	if req.Extensions == nil {
		req.Extensions = []string{}
	}
	switch {
	case len(req.Extensions) > adminExtMax:
		fields["extensions"] = "too_many"
	case req.TypeRule == protocol.AdminTypeRuleWhitelist && len(req.Extensions) == 0:
		fields["extensions"] = "required" // 白名单至少 1 个
	}
	for i, ext := range req.Extensions {
		if ext == "" || ext != strings.ToLower(ext) || strings.ContainsAny(ext, ". /\\") || slices.Contains(req.Extensions[:i], ext) {
			fields["extensions"] = "invalid" // 小写、不带点、不重复
		}
	}
	for key, v := range map[string]int64{"dept_space_quota": req.DeptSpaceQuota, "group_space_quota": req.GroupSpaceQuota,
		"personal_space_quota": req.PersonalSpaceQuota} {
		if v <= 0 {
			fields[key] = "out_of_range"
		}
	}
	if req.TrashKeepDays < 1 || req.TrashKeepDays > 365 {
		fields["trash_keep_days"] = "out_of_range"
	}
	for key, v := range map[string]int{"message_retention.keep_years": req.MessageRetention.KeepYears,
		"file_retention.keep_years": req.FileRetention.KeepYears} {
		if v < 1 || v > adminRetentionMax {
			fields[key] = "out_of_range"
		}
	}
	if req.AuditLogKeepMonths != 0 && req.AuditLogKeepMonths < 6 {
		fields["audit_log_keep_months"] = "out_of_range" // 0 表示不清理，否则不少于 6
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	st := s.adminDB()
	changes := adminDiff(st.messages, req)
	st.messages = req
	s.adminLog(r, "admin.settings.update", "settings:messages", "消息与文件设置", "修改消息与文件设置",
		map[string]any{"changes": changes})
	return http.StatusOK, protocol.AdminMessageSettingsResponse{Settings: st.messages, Defaults: adminMessageDefaults()}, nil
}

func (s *Server) adminRetentionPreview(r *adminReq) (int, any, *apiError) {
	var q protocol.AdminRetentionPreviewRequest
	if e := adminQuery(r.c, &q); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	if q.MessageKeepYears == 0 && q.FileKeepYears == 0 {
		fields["message_keep_years"] = "required" // 两项至少给一项
	}
	for key, v := range map[string]int{"message_keep_years": q.MessageKeepYears, "file_keep_years": q.FileKeepYears} {
		if v < 0 || v > adminRetentionMax {
			fields[key] = "out_of_range"
		}
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	// 每天 01:00（服务器时区）清理一次。
	now := s.now().In(time.Local)
	run := time.Date(now.Year(), now.Month(), now.Day(), 1, 0, 0, 0, time.Local)
	if !run.After(now) {
		run = run.AddDate(0, 0, 1)
	}
	resp := protocol.AdminRetentionPreview{RunAt: run.UTC()}
	if q.MessageKeepYears > 0 {
		t := run.AddDate(-q.MessageKeepYears, 0, 0).UTC()
		resp.MessagesBefore = &t
	}
	if q.FileKeepYears > 0 {
		t := run.AddDate(-q.FileKeepYears, 0, 0).UTC()
		resp.FilesBefore = &t
	}
	resp.MessageCount, resp.FileCount, resp.FileBytes = s.adminRetentionCount(resp.MessagesBefore, resp.FilesBefore)
	return http.StatusOK, resp, nil
}

// adminRetentionCount 按截止时间数消息和聊天文件（用途 chat、open），供保留期预估。
func (s *Server) adminRetentionCount(msgBefore, fileBefore *time.Time) (int64, int64, int64) {
	var msgs, files, bytes int64
	if msgBefore != nil {
		for _, c := range s.convs {
			for _, m := range c.msgs {
				if m.CreatedAt.Before(*msgBefore) {
					msgs++
				}
			}
		}
	}
	if fileBefore != nil {
		for _, f := range s.files {
			p := f.info.Purpose
			if (p == protocol.FilePurposeChat || p == protocol.FilePurposeOpen) && f.info.CreatedAt.Before(*fileBefore) {
				files++
				bytes += f.info.Size
			}
		}
	}
	return msgs, files, bytes
}
