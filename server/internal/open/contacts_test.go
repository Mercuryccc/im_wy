package open

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

const reader = `{"name":"通讯录同步","scopes":["contact:read","msg:send"],"visible_scope":%s,"ip_allowlist":["10.10.2.15"]}`

func (e *env) get(t *testing.T, path, token string) string {
	t.Helper()
	return strings.TrimSpace(e.open(t, "GET", "/contacts/"+path, token, "", 200, "", nil).Body.String())
}

func TestContacts(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at) VALUES (1, 'admin', '系统管理员', 'x', 'active', 'builtin', ?, ?)", t0, t0)
	_, it := e.register(t, fmt.Sprintf(reader, `{"dept_ids":[3]}`))
	const wangIT = `{"user_id":9,"name":"王强","employee_no":"IT0009","depts":[{"id":32,"name":"运维组","is_primary":true}]}` // 财务部不在可见范围内，不列
	const liIT = `{"user_id":21,"name":"李娜","employee_no":"IT0002","depts":[{"id":3,"name":"信息技术部","is_primary":true}]}`
	for path, want := range map[string]string{
		"departments":                    `{"items":[{"id":3,"name":"信息技术部","parent_id":1,"sort":0},{"id":32,"name":"运维组","parent_id":3,"sort":0}]}`,
		"users":                          `{"items":[` + wangIT + `,` + liIT + `]}`,
		"users?limit=1":                  `{"items":[` + wangIT + `],"next_cursor":"9"}`,
		"users?limit=1&cursor=9":         `{"items":[` + liIT + `]}`,
		"users?dept_id=3":                `{"items":[` + liIT + `]}`,
		"users?dept_id=3&recursive=true": `{"items":[` + wangIT + `,` + liIT + `]}`,
		"users/9":                        wangIT,
	} {
		if got := e.get(t, path, it); got != want {
			t.Errorf("%s = %s，应为 %s", path, got, want)
		}
	}
	e.audits = nil
	e.get(t, "users?dept_id=3", it)
	if l := e.audits[0]; l.Action != "open.contact.read" || l.Target != "dept:3" || l.TargetLabel != "信息技术部" || l.Detail["count"] != 1 || l.Summary != "读取通讯录 · 人员" {
		t.Errorf("操作日志 = %+v", l)
	}
	for _, path := range []string{"users/35", "users/99", "users/1", "users/x", "users?dept_id=4", "users?dept_id=0"} {
		e.open(t, "GET", "/contacts/"+path, it, "", 404, "not_found", nil)
	}
	for _, path := range []string{"users?dept_id=x", "users?limit=0", "users?limit=201", "users?cursor=x", "users?cursor=-1", "users?dept_id=3&recursive=maybe"} {
		e.open(t, "GET", "/contacts/"+path, it, "", 400, "invalid_request", nil)
	}

	// 全部人员：不含停用的人和内置管理员；单独授权的人不带出部门。
	_, all := e.register(t, strings.Replace(fmt.Sprintf(reader, `{"all":true}`), "通讯录同步", "全部", 1))
	if got := e.get(t, "users", all); strings.Count(got, "user_id") != 2 || !strings.Contains(got, `{"id":4,"name":"财务部","is_primary":false}`) {
		t.Errorf("全部人员 = %s", got)
	}
	if got := e.get(t, "departments", all); strings.Count(got, `"id"`) != 4 || !strings.Contains(got, `{"id":1,"name":"本单位","parent_id":null,"sort":0}`) {
		t.Errorf("全部部门 = %s", got)
	}
	e.sendTo(t, all, "a", `{"type":"user","id":1}`, "text", hello, 403, "receiver_not_allowed")
	_, one := e.register(t, strings.Replace(fmt.Sprintf(reader, `{"user_ids":[9]}`), "通讯录同步", "一个人", 1))
	if got := e.get(t, "users", one); got != `{"items":[{"user_id":9,"name":"王强","employee_no":"IT0009","depts":[]}]}` {
		t.Errorf("单独授权 = %s", got)
	}
	if got := e.get(t, "departments", one); got != `{"items":[]}` {
		t.Errorf("单独授权的部门 = %s", got)
	}

	// 「人员隐藏」规则：通讯录里没有，仍能给他发消息；停用规则后恢复。
	hide := e.exec(t, `INSERT INTO visibility_rules (kind, subject, scope, enabled, created_at, updated_at) VALUES ('user_hidden', '[9]', '{"dept_ids": [3], "user_ids": []}', TRUE, ?, ?)`, t0, t0)
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1) ON DUPLICATE KEY UPDATE seq = seq + 1")
	e.open(t, "GET", "/contacts/users/9", it, "", 404, "not_found", nil)
	if got := e.get(t, "users", it); got != `{"items":[`+liIT+`]}` {
		t.Errorf("隐藏后 = %s", got)
	}
	e.sendTo(t, it, "b", toWang, "text", hello, 201, "")
	e.exec(t, "UPDATE visibility_rules SET enabled = FALSE WHERE id = ?", hide)
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1) ON DUPLICATE KEY UPDATE seq = seq + 1")
	e.get(t, "users/9", it)
}

func TestContactResolve(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, fmt.Sprintf(reader, `{"dept_ids":[32],"user_ids":[35]}`))
	e.audits = nil
	resolve := func(kind string, values ...string) string {
		t.Helper()
		raw, _ := json.Marshal(protocol.OpenResolveRequest{IDType: kind, Values: values})
		var got protocol.OpenResolveResponse
		e.open(t, "POST", "/contacts/users/resolve", token, string(raw), 200, "", &got)
		s := ""
		for i, it := range got.Items {
			if it.Value != values[i] {
				t.Errorf("第 %d 个 = %q，应为 %q", i, it.Value, values[i])
			}
			if it.UserID == nil {
				s += "- "
			} else {
				s += fmt.Sprint(*it.UserID, " ")
			}
		}
		return s
	}
	for _, c := range []struct{ got, want string }{
		{resolve("employee_no", "IT0009", "it0009", "IT0002", "IT0035", "", "IT0009"), "9 - - - - 9 "}, // 大小写不同的、不在范围内的、停用的都没有
		{resolve("mobile", "+86 138-0000-0009", "13800000009", "", "138"), "9 9 - - "},
		{resolve("email", "Wang.Qiang@Example.local", " wang.qiang@example.local ", "li.na@example.local", ""), "9 9 - - "},
	} {
		if c.got != c.want {
			t.Errorf("换算 = %s，应为 %s", c.got, c.want)
		}
	}
	if l := e.audits[1]; l.Action != "open.contact.resolve" || l.Detail["id_type"] != "mobile" || l.Detail["count"] != 4 || l.Detail["found"] != 2 {
		t.Errorf("操作日志 = %+v", l)
	}
	if raw, _ := json.Marshal(e.audits); strings.Contains(string(raw), "0009") || strings.Contains(string(raw), "example.local") {
		t.Errorf("操作日志里有手机号或邮箱：%s", raw)
	}
	many := `{"id_type":"email","values":["a"` + strings.Repeat(`,"a"`, 100) + `]}`
	for _, body := range []string{`{"id_type":"name","values":["a"]}`, `{"id_type":"email","values":[]}`, many} {
		e.open(t, "POST", "/contacts/users/resolve", token, body, 400, "invalid_request", nil)
	}
}
