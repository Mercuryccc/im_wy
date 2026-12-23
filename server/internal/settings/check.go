package settings

import (
	"net"
	"slices"
	"strings"

	"im/server/internal/protocol"
)

// 取值范围（docs/api/http/admin.md「登录限制与密码策略」「消息与文件设置」）。
const (
	ipAllowMax   = 100
	extensionMax = 200
	// GroupMaxLimit 是群成员上限最多能设多大。
	GroupMaxLimit = 1000
	// RetentionMaxYears 是保留期限最多几年。
	RetentionMaxYears = 30
	quotaMax          = 1 << 50 // 空间默认容量最多 1 PB，防止加减时溢出
)

// CheckLogin 整理并检查登录限制与密码策略，返回不合格的字段和原因；没有时为空。
func CheckLogin(v *protocol.AdminLoginSettings) map[string]string {
	fields := map[string]string{}
	if v.IPAllowlist == nil {
		v.IPAllowlist = []string{}
	}
	if len(v.IPAllowlist) > ipAllowMax {
		fields["ip_allowlist"] = "too_many"
	}
	for i, item := range v.IPAllowlist {
		item = strings.TrimSpace(item)
		v.IPAllowlist[i] = item
		if _, _, err := net.ParseCIDR(item); err != nil && net.ParseIP(item) == nil {
			fields["ip_allowlist"] = "invalid"
		}
	}
	classes := []string{protocol.AuthDeviceClassWindows, protocol.AuthDeviceClassWeb, protocol.AuthDeviceClassMobile}
	var seen []string
	for _, l := range v.DeviceLimits {
		switch {
		case !slices.Contains(classes, l.Class) || slices.Contains(seen, l.Class):
			fields["device_limits"] = "invalid"
		case l.Max < 1 || l.Max > 5:
			fields["device_limits"] = "out_of_range"
		}
		seen = append(seen, l.Class)
	}
	if len(seen) != len(classes) {
		fields["device_limits"] = "invalid" // 三类终端各一项
	}
	if v.OnExceed != protocol.AuthOnExceedKickOldest && v.OnExceed != protocol.AuthOnExceedReject {
		fields["on_exceed"] = "invalid"
	}
	checkPassword(&v.Password, fields)
	return fields
}

func checkPassword(p *protocol.AdminPasswordPolicy, fields map[string]string) {
	between(fields, "password.min_length", p.MinLength, 8, 32)
	rules := []string{protocol.AuthPwRuleUpperLower, protocol.AuthPwRuleDigit, protocol.AuthPwRuleCharClasses, protocol.AuthPwRuleNotUsername}
	if p.Rules == nil {
		p.Rules = []string{}
	}
	for i, r := range p.Rules {
		if !slices.Contains(rules, r) || slices.Contains(p.Rules[:i], r) {
			fields["password.rules"] = "invalid"
		}
	}
	if slices.Contains(p.Rules, protocol.AuthPwRuleCharClasses) {
		between(fields, "password.min_char_classes", p.MinCharClasses, 2, 4)
	} else {
		p.MinCharClasses = 0
	}
	between(fields, "password.lock_threshold", p.LockThreshold, 3, 10)
	between(fields, "password.lock_duration", p.LockDuration, 300, 86400)
}

// CheckMessages 整理并检查消息与文件设置，返回不合格的字段和原因；没有时为空。
func CheckMessages(v *protocol.AdminMessageSettings) map[string]string {
	fields := map[string]string{}
	between(fields, "recall_window", v.RecallWindow, 60, 86400)
	if v.RecallWindow%60 != 0 {
		fields["recall_window"] = "out_of_range"
	}
	between(fields, "group_max_members", v.GroupMaxMembers, 50, GroupMaxLimit)
	between(fields, "max_file_size", v.MaxFileSize, 1<<20, 4<<30)
	if v.TypeRule != protocol.AdminTypeRuleBlacklist && v.TypeRule != protocol.AdminTypeRuleWhitelist {
		fields["type_rule"] = "invalid"
	}
	if v.Extensions == nil {
		v.Extensions = []string{}
	}
	switch {
	case len(v.Extensions) > extensionMax:
		fields["extensions"] = "too_many"
	case v.TypeRule == protocol.AdminTypeRuleWhitelist && len(v.Extensions) == 0:
		fields["extensions"] = "required"
	}
	for i, ext := range v.Extensions {
		if ext == "" || ext != strings.ToLower(ext) || strings.ContainsAny(ext, ". /\\") || slices.Contains(v.Extensions[:i], ext) {
			fields["extensions"] = "invalid"
		}
	}
	between(fields, "dept_space_quota", v.DeptSpaceQuota, 1, quotaMax)
	between(fields, "group_space_quota", v.GroupSpaceQuota, 1, quotaMax)
	between(fields, "personal_space_quota", v.PersonalSpaceQuota, 1, quotaMax)
	between(fields, "trash_keep_days", v.TrashKeepDays, 1, 365)
	between(fields, "message_retention.keep_years", v.MessageRetention.KeepYears, 1, RetentionMaxYears)
	between(fields, "file_retention.keep_years", v.FileRetention.KeepYears, 1, RetentionMaxYears)
	if v.AuditLogKeepMonths != 0 && v.AuditLogKeepMonths < 6 { // 0 表示不清理
		fields["audit_log_keep_months"] = "out_of_range"
	}
	return fields
}

func between[T int | int64](fields map[string]string, name string, v, lo, hi T) {
	if v < lo || v > hi {
		fields[name] = "out_of_range"
	}
}
