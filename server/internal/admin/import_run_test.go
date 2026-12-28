package admin

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// checked 上传并返回导入 ID。
func (e *env) checked(t *testing.T, users, depts []string) int64 {
	t.Helper()
	s, v := e.upload(t, "名单.xlsx", importFile(users, depts))
	want(t, "上传", s, "201")
	return v.ID
}

// work 像 im-worker 那样写入一次导入。
func (e *env) work(t *testing.T, id int64) {
	t.Helper()
	var tx *sql.Tx
	err := e.svc.runImport(t.Context(), id, func() (_ *sql.Tx, err error) { tx, err = e.conn.BeginTx(t.Context(), nil); return tx, err })
	if err == nil && tx != nil {
		err = tx.Commit()
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (e *env) imported(t *testing.T, id int64) *protocol.AdminImport {
	t.Helper()
	v := &protocol.AdminImport{}
	want(t, "查进度", e.call(t, root, "GET", fmt.Sprint("/import/", id), nil, v), "200")
	return v
}

func TestImportWrite(t *testing.T) {
	e := newEnv(t)
	id := e.checked(t, []string{"甲|N0001|13900000001|后勤处/车队、财务部|司机|A@example.invalid|2026-12-01", "乙|N0002|13900000002|信息技术部/运维组|工程师|||三楼 306",
		"丙|N0003|13900000003|财务部|会计||", "丁|T0009|13900000004|财务部|会计||", "戊|N0005|13900000005|食堂|厨师||"}, []string{"后勤处|D-02", "后勤处/车队|", "财务部|"})
	path := fmt.Sprint("/import/", id)
	var v protocol.AdminImport
	want(t, "确认", e.call(t, root, "POST", path+"/confirm", nil, &v), "202")
	if v.Status != "importing" || v.Result != nil {
		t.Errorf("确认后 = %+v", v)
	}
	if s := e.row(t, "SELECT CONCAT(kind, ' ', queue, ' ', payload) FROM outbox"); s != fmt.Sprintf(`admin.import_users admin.import {"id": %d}`, id) {
		t.Errorf("任务 = %s", s)
	}
	want(t, "又确认一次", e.call(t, root, "POST", path+"/confirm", nil, nil), "410 import_expired")
	other := e.checked(t, []string{"甲|N1001|13910000001|财务部|会计||"}, nil)
	want(t, "另一次正在写入", e.call(t, root, "POST", fmt.Sprint("/import/", other, "/confirm"), nil, nil), fmt.Sprintf(`409 conflict {"import_id":%d}`, id))
	e.logs()

	// 确认之后、写入之前，工号被别人用了的行跳过；原来有问题的行（部门不存在）后来没问题了也不导入。
	e.exec(t, "UPDATE users SET username = 'n0003' WHERE id = ?", liu)
	e.exec(t, "INSERT INTO departments (parent_id, name, path, sort, source, created_at, updated_at) VALUES (1, '食堂', '/', 9, 'manual', ?, ?)", t0, t0)
	e.exec(t, "UPDATE org_state SET seq = seq + 1")
	e.work(t, id)
	r := e.imported(t, id)
	if r.Status != "done" || r.Result == nil || !r.Result.PasswordsAvailable || r.Result.CreatedUsers != 2 || !r.Result.FinishedAt.Equal(t0) ||
		!r.Result.PasswordsExpireAt.Equal(t0.Add(30*time.Minute)) {
		t.Fatalf("写入后 = %+v %+v", r, r.Result)
	}
	// 说清写入时才跳过的是哪一行，原来报告里有的不重复；问题清单里都有。
	if l := r.Result.LateIssues; r.Result.SkippedRows != 3 || len(l) != 1 || l[0].Row != 4 || l[0].Name != "丙" || !strings.HasPrefix(l[0].Msg, "工号 n0003 已存在（") {
		t.Errorf("写入时才跳过的 = %+v", r.Result)
	}
	if w, err := e.svc.ImportIssues(t.Context(), &Actor{UserID: root}, id); err != nil || len(w.sheets[0].Rows) != 4 || w.sheets[0].Rows[1][0] != "丙" || w.sheets[0].Rows[1][9] != "不导入" {
		t.Errorf("问题清单 = %+v %v", w, err)
	}

	var list protocol.AdminUserListResponse
	want(t, "人员", e.call(t, root, "GET", "/users?source=import", nil, &list), "200")
	var got []string
	for _, u := range list.Items {
		s := fmt.Sprint(u.EmployeeNo, u.DisplayName, " ", u.Phone, " ", u.Email, " ", u.JoinedOn, " ", u.Office, " ", u.State)
		for _, m := range u.Depts {
			s += fmt.Sprintf(" %s/%s/%v/%d", e.row(t, fmt.Sprint("SELECT CONCAT(path, name) FROM departments WHERE id = ", m.DeptID)), m.Title, m.Primary, m.Sort)
		}
		got = append(got, s)
	}
	slices.Sort(got)
	hq := e.row(t, "SELECT id FROM departments WHERE name = '后勤处'")
	team := e.row(t, "SELECT id FROM departments WHERE name = '车队'")
	if w := []string{"N0001甲 13900000001 a@example.invalid 2026-12-01  not_activated /1/" + hq + "/" + team + "/车队/司机/true/1 /财务部//false/2",
		"N0002乙 13900000002   三楼 306 not_activated /运维组/工程师/true/2"}; !slices.Equal(got, w) {
		t.Errorf("新人员\n%s，应为\n%s", strings.Join(got, "\n"), strings.Join(w, "\n"))
	}
	if s := e.row(t, "SELECT CONCAT(code, source, sort) FROM departments WHERE name = '后勤处'"); s != "D-02import10" {
		t.Errorf("新部门 = %s", s)
	}
	// 人员、所属关系和涉及的各级部门记的是同一个变更序号。
	if s := e.row(t, `SELECT CONCAT((SELECT COUNT(*) FROM users WHERE org_seq = s.seq), ' ', (SELECT COUNT(*) FROM departments WHERE org_seq = s.seq)) FROM org_state s`); s != "2 6" {
		t.Errorf("变更序号 = %s", s)
	}

	var sealed []byte
	var secrets [][]string
	if err := e.conn.QueryRow("SELECT passwords FROM user_imports WHERE id = ?", id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if plain, err := e.svc.sealer.Open(passwordsAD(id), sealed); err != nil || json.Unmarshal(plain, &secrets) != nil || len(secrets) != 2 || strings.Join(secrets[0][:3], "|") != "甲|N0001|车队" {
		t.Fatalf("初始密码 = %q %v", secrets, err)
	}
	if s := e.login(t, "N0001", secrets[0][3]); s != "ok change" {
		t.Errorf("用初始密码登录 = %s", s)
	}
	e.work(t, id) // 任务重复投递
	if s := e.row(t, "SELECT COUNT(*) FROM users"); s != "10" {
		t.Errorf("重复投递后 %s 人", s)
	}
}

func TestImportConfirmRules(t *testing.T) {
	e := newEnv(t)
	confirm := func(id int64) string {
		return e.call(t, root, "POST", fmt.Sprint("/import/", id, "/confirm"), nil, nil)
	}
	want(t, "不存在", confirm(99), "404 not_found")
	want(t, "没有可导入的行", confirm(e.checked(t, []string{"甲|N0001|139|财务部|会计||"}, []string{"后勤处|"})), "400 invalid_request")
	id := e.checked(t, []string{"甲|N0001|13900000001|财务部|会计||"}, nil)
	e.now = t0.Add(30 * time.Minute)
	want(t, "过期", confirm(id), "410 import_expired")
}

func TestImportFails(t *testing.T) {
	e := newEnv(t)
	run := func() *protocol.AdminImport {
		t.Helper()
		id := e.checked(t, []string{"甲|N0001|13900000001|后勤处|司机||", "乙|N0002|13900000002|后勤处|司机||"}, []string{"后勤处|"})
		want(t, "确认", e.call(t, root, "POST", fmt.Sprint("/import/", id, "/confirm"), nil, nil), "202")
		return &protocol.AdminImport{ID: id}
	}
	before := e.row(t, "SELECT CONCAT((SELECT COUNT(*) FROM users), ' ', (SELECT COUNT(*) FROM departments), ' ', seq) FROM org_state")
	check := func(id int64, msg string) {
		t.Helper()
		e.work(t, id)
		if v := e.imported(t, id); v.Status != "failed" || v.Error != msg || v.Result != nil {
			t.Errorf("失败后 = %+v", v)
		}
		if after := e.row(t, "SELECT CONCAT((SELECT COUNT(*) FROM users), ' ', (SELECT COUNT(*) FROM departments), ' ', seq) FROM org_state"); after != before {
			t.Errorf("应全部撤销：%s，原来 %s", after, before)
		}
	}
	e.exec(t, "ALTER TABLE users ADD CONSTRAINT ck_test CHECK (display_name <> '乙')") // 写到第二个人时出错
	check(run().ID, "写入时出错，已全部撤销，请重新上传")
	e.exec(t, "ALTER TABLE users DROP CHECK ck_test")
	// 以前存的邮箱是全角的，数据库认为和文件里的相同：说清是哪一行。
	id := e.checked(t, []string{"甲|N0001|13900000001|财务部|会计||", "乙|N0002|13900000002|财务部|会计|jose@example.invalid|"}, nil)
	e.exec(t, "UPDATE users SET email = 'ｊosé@example.invalid' WHERE id = ?", liu)
	want(t, "确认", e.call(t, root, "POST", fmt.Sprint("/import/", id, "/confirm"), nil, nil), "202")
	check(id, "「人员」表第 3 行：邮箱已被其他人员使用。已全部撤销，请改好后重新上传")
	id = run().ID
	e.exec(t, "DELETE FROM user_roles WHERE user_id = ?", root)
	e.work(t, id)
	if s := e.row(t, fmt.Sprint("SELECT CONCAT(status, error) FROM user_imports WHERE id = ", id)); s != "failed确认导入的人已经不是系统管理员，没有写入" {
		t.Errorf("确认的人被撤销角色后 = %s", s)
	}
}

// 「部门」表里上传时有问题的行，写入前问题消失了（别人建好了上级部门）也不新建，和确认时看到的报告一致。
func TestImportSkipsReportedDepts(t *testing.T) {
	e := newEnv(t)
	id := e.checked(t, []string{"甲|N0001|13900000001|财务部|会计||"}, []string{"后勤处/车队|", "采购处|"})
	if v := e.imported(t, id); v.NewDepts != 1 || len(v.Issues) != 1 {
		t.Fatalf("报告 = %+v", v)
	}
	want(t, "建上级部门", e.call(t, root, "POST", "/depts", protocol.AdminDeptCreateRequest{Name: "后勤处", ParentID: 1}, nil), "201")
	want(t, "确认", e.call(t, root, "POST", fmt.Sprint("/import/", id, "/confirm"), nil, nil), "202")
	e.work(t, id)
	if r := e.imported(t, id); r.Result == nil || r.Result.CreatedDepts != 1 || r.Result.CreatedUsers != 1 || r.Result.LateIssues != nil {
		t.Errorf("写入后 = %+v", r.Result)
	}
	if n := e.row(t, "SELECT COUNT(*) FROM departments WHERE name = '车队'"); n != "0" {
		t.Errorf("建了 %s 个车队", n)
	}
}

// 写入前部门编号被占用了：部门没有新建，写到它的人也跳过，两处都说明；一个人也没有新建时没有初始密码。
func TestImportLateDept(t *testing.T) {
	e := newEnv(t)
	id := e.checked(t, []string{"甲|N0001|13900000001|后勤处|司机||"}, []string{"后勤处|D-02"})
	want(t, "占用编号", e.call(t, root, "POST", "/depts", protocol.AdminDeptCreateRequest{Name: "采购处", Code: "D-02", ParentID: 1}, nil), "201")
	want(t, "确认", e.call(t, root, "POST", fmt.Sprint("/import/", id, "/confirm"), nil, nil), "202")
	e.work(t, id)
	r := e.imported(t, id)
	if r.Result == nil || r.Result.CreatedUsers != 0 || r.Result.CreatedDepts != 0 || r.Result.SkippedRows != 1 || r.Result.PasswordsAvailable || len(r.Result.LateIssues) != 2 {
		t.Fatalf("写入后 = %+v", r.Result)
	}
	if u, d := r.Result.LateIssues[0], r.Result.LateIssues[1]; u.Sheet != "users" || u.Code != protocol.AdminIssueDeptNotFound || d.Sheet != "depts" || d.Msg != "部门编号 D-02 已被“采购处”使用" {
		t.Errorf("写入时的问题 = %+v", r.Result.LateIssues)
	}
}
