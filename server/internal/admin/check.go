package admin

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/auth"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

const (
	nameMax   = 32 // 姓名、职务、部门名称、禁用原因的最大字数
	emailMax  = 128
	officeMax = 64
)

var (
	phoneRe = regexp.MustCompile(`^[0-9]{11}$`)
	emailRe = regexp.MustCompile(`^[!-?A-~]+@[!-?A-~]+\.[!-?A-~]+$`) // 只能是英文字母、数字和符号：数据库比较时不区分重音和全半角
)

// 请求字段的格式检查：不合格时把原因写进 fields，取值见 docs/api/README.md「错误」。

// checkDate 检查 YYYY-MM-DD；空表示不填。
func checkDate(fields map[string]string, key, v string) {
	if v == "" {
		return
	}
	if _, err := time.Parse(time.DateOnly, v); err != nil {
		fields[key] = "invalid"
	}
}

// checkText 检查必填的短文本。
func checkText(fields map[string]string, key, v string) {
	switch {
	case v == "":
		fields[key] = "required"
	case utf8.RuneCountInString(v) > nameMax:
		fields[key] = "too_long"
	}
}

func checkEmployeeNo(fields map[string]string, v string) {
	if reason := auth.CheckUsername(v); reason != "" {
		fields["employee_no"] = reason
	}
}

func checkPhone(fields map[string]string, v string) {
	switch {
	case v == "":
		fields["phone"] = "required"
	case !phoneRe.MatchString(v):
		fields["phone"] = "invalid"
	}
}

// checkEmail 检查邮箱；空表示不填。
func checkEmail(fields map[string]string, v string) {
	switch {
	case v == "":
	case utf8.RuneCountInString(v) > emailMax:
		fields["email"] = "too_long"
	case !emailRe.MatchString(v):
		fields["email"] = "invalid"
	}
}

// checkOffice 检查办公室；空表示不填。
func checkOffice(fields map[string]string, v string) {
	if utf8.RuneCountInString(v) > officeMax {
		fields["office"] = "too_long"
	}
}

func normEmail(v string) string { return strings.ToLower(strings.TrimSpace(v)) }

// checkDepts 检查并整理所属部门：主部门排到最前，没填排序的排在该部门最后（self 这个人自己不算）。
// 不合格时返回原因。
func checkDepts(snap *org.Snapshot, list []protocol.OrgMembership, self int64) (out []protocol.OrgMembership, reason string) {
	if len(list) == 0 {
		return nil, "required"
	}
	seen, primaries := map[int64]bool{}, 0
	for _, m := range list {
		m.Title = strings.TrimSpace(m.Title)
		switch {
		case !snap.Live(m.DeptID):
			return nil, "dept_not_found"
		case seen[m.DeptID]:
			return nil, "duplicate"
		case m.Primary && m.Title == "":
			return nil, "title_required"
		case utf8.RuneCountInString(m.Title) > nameMax:
			return nil, "title_too_long"
		case m.Sort > org.SortMax:
			return nil, "sort_out_of_range"
		case m.Sort <= 0:
			m.Sort = snap.LastSort(m.DeptID, self)
		}
		seen[m.DeptID] = true
		if m.Primary {
			primaries++
			out = append([]protocol.OrgMembership{m}, out...)
		} else {
			out = append(out, m)
		}
	}
	if primaries != 1 {
		return nil, "primary_count"
	}
	return out, ""
}
