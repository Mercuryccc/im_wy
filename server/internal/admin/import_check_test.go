package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// importFile 拼一个导入文件；每行的单元格用“|”隔开。
func importFile(users, depts []string) []byte {
	cells := func(header []string, lines []string) [][]string {
		rows := [][]string{header}
		for _, l := range lines {
			rows = append(rows, strings.Split(l, "|"))
		}
		return rows
	}
	return xlsx.Write(xlsx.Sheet{Name: "人员", Rows: cells(userColumns, users)}, xlsx.Sheet{Name: "部门", Rows: cells(deptColumns, depts)})
}

func (e *env) plan(t *testing.T, users, depts []string) *importPlan {
	t.Helper()
	d, err := parseImport(importFile(users, depts))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := e.org.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.check(context.Background(), e.svc.q, snap)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImportCheckUsers(t *testing.T) {
	e := newEnv(t)
	e.reg(t, "R0001", "pending", 3, t0)
	e.exec(t, "UPDATE users SET email = 'li@example.invalid' WHERE id = ?", li)
	long := strings.Repeat("长", 33)
	p := e.plan(t, []string{
		"示例：张三|IT0100|13800000100|信息技术部|工程师||",
		"甲|N0001|13900000001|信息技术部/运维组、 财务部 |工程师|A@Example.invalid|2026-12-01", // 第 3 行：可以导入
		"||||||", // 空行不算
		"|||||bad|2026/13/1",
		long + "|N 1|139|财务部|" + long + "||",
		"乙|n0001|13900000002|财务部|会计|a@example.invalid|",
		"丙|t0009|13900000003|财务部|会计|LI@example.invalid|",
		"丁|R0001|13900000004|财务部、财务部|会计||",
		"戊|N0002|13700000009|财务部|会计||",
		"己|N0003|13900000001|后勤处、|后勤||",
		"庚|N0004|13900000005|本单位/财务部|会计||",
		"辛|N0005|13900000006|、|会计||",
		"壬|N0006|13900000007|信息技术部 / 运维组、|工程师||2026-12-01| 三楼 306 |多出来的列不管", // 可以导入
		"癸|N0007|13900000008|财务部|会计|||" + strings.Repeat("楼", 65),
	}, nil)
	var got []string
	for _, i := range p.issues {
		got = append(got, fmt.Sprintf("%s %d %s %s %s %s：%s", i.Sheet, i.Row, i.Name, i.Column, i.Level, i.Code, i.Msg))
	}
	want := []string{
		"users 5  姓名 error required：姓名不能为空", "users 5  工号 error required：工号不能为空", "users 5  手机号 error required：手机号不能为空",
		"users 5  部门 error required：部门不能为空", "users 5  职务 error required：职务不能为空", "users 5  邮箱 error invalid：邮箱格式不对",
		"users 5  入职日期 error invalid：入职日期格式不对，应为 Excel 日期或 YYYY-MM-DD",
		"users 6 " + long + " 姓名 error too_long：姓名超过 32 字", "users 6 " + long + " 工号 error invalid：工号只能含字母、数字、- 和 _",
		"users 6 " + long + " 手机号 error invalid：手机号应为 11 位数字", "users 6 " + long + " 职务 error too_long：职务超过 32 字",
		"users 7 乙 工号 error duplicate_in_file：工号 n0001 在文件里重复", "users 7 乙 邮箱 error duplicate_in_file：邮箱 a@example.invalid 在文件里重复",
		"users 8 丙 工号 error employee_no_exists：工号 T0009 已存在（运维组 · 王强）", "users 8 丙 邮箱 error email_exists：邮箱 li@example.invalid 已有人使用",
		"users 9 丁 工号 error employee_no_exists：工号 R0001 已有待审核的注册申请", "users 9 丁 部门 error invalid：部门“财务部”写了两次",
		"users 10 戊 手机号 confirm phone_exists：手机号 13700000009 与已有人员或文件里的其他行相同",
		"users 11 己 手机号 confirm phone_exists：手机号 13900000001 与已有人员或文件里的其他行相同", "users 11 己 部门 confirm dept_not_found：部门“后勤处”不存在，可先新建部门",
		"users 12 庚 部门 confirm dept_not_found：部门“本单位/财务部”不存在，可先新建部门",
		"users 13 辛 部门 error invalid：部门格式不对，多个部门用“、”分隔",
		"users 15 癸 办公室 error too_long：办公室超过 64 字",
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("问题 =\n%s\n应为\n%s", g, w)
	}
	if len(p.users) != 2 || p.errorRows != 7 || p.users[1].office != "三楼 306" || p.users[0].row != 3 || fmt.Sprint(p.users[0].depts) != "[信息技术部/运维组 财务部]" ||
		p.users[0].email != "a@example.invalid" || p.users[0].joinedOn != "2026-12-01" || p.users[1].no != "N0006" {
		t.Errorf("可以导入 %+v，错误 %d 行", p.users, p.errorRows)
	}
}

func TestImportCheckDepts(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "UPDATE departments SET code = 'D-01' WHERE id = 4")
	e.exec(t, "UPDATE departments SET name = '采购/仓库' WHERE id = 32")
	e.exec(t, "UPDATE org_state SET seq = seq + 1")
	p := e.plan(t, []string{"甲|N0001|13900000001|后勤处/车队|司机||", "乙|N0002|13900000002|后勤处/食堂/后厨|厨师||"}, []string{
		"示例：信息技术部/运维组|D-1",
		"财务部|D-99", // 已有的直接使用，编号不看
		"后勤处|D-02",
		"后勤处/ 车队|",
		"后勤处|",
		"|D-03",
		"后勤处//食堂|",
		"后勤处/食堂/后厨|",
		"信息技术部/" + strings.Repeat("长", 33) + "|",
		"信息技术部/开发组|d-02",
		"信息技术部/测试组|d-01",
		"信息技术部/安全组|" + strings.Repeat("长", 33),
		"后勤处/食堂|",
		"采购/仓库|",
	})
	var got []string
	for _, i := range p.issues {
		got = append(got, fmt.Sprintf("%s %d %s %s %s", i.Sheet, i.Row, i.Column, i.Level, i.Code))
	}
	if g, w := strings.Join(got, "\n"), strings.Join([]string{"users 3 部门 confirm dept_not_found", "depts 6 部门路径 error duplicate_in_file", "depts 7 部门路径 error required",
		"depts 8 部门路径 error invalid", "depts 9 部门路径 confirm dept_not_found", "depts 10 部门路径 error too_long", "depts 11 部门编号 error duplicate_in_file",
		"depts 12 部门编号 error invalid", "depts 13 部门编号 error too_long", "depts 15 部门路径 confirm dept_not_found"}, "\n"); g != w {
		t.Errorf("问题 =\n%s\n应为\n%s", g, w)
	}
	// 名称里有“、”的部门在「部门」表里照样认得出，不会再建一个同名的。
	e.exec(t, "INSERT INTO departments (parent_id, name, path, sort, source, created_at, updated_at) VALUES (1, '安全、环保部', '/', 9, 'manual', ?, ?)", t0, t0)
	e.exec(t, "UPDATE org_state SET seq = seq + 1")
	if q := e.plan(t, nil, []string{"安全、环保部|", "安全、环保部/环保组|"}); len(q.issues) != 0 || len(q.depts) != 1 || q.depts[0].path != "安全、环保部/环保组" {
		t.Errorf("名称里有顿号 = %+v %v", q.depts, q.issues)
	}
	if s := fmt.Sprintf("%+v", p.depts); s != "[{path:后勤处 parent: name:后勤处 code:D-02} {path:后勤处/车队 parent:后勤处 name:车队 code:} {path:后勤处/食堂 parent:后勤处 name:食堂 code:}]" {
		t.Errorf("要新建的部门 = %s", s)
	}
}

// 一格能写 3 万多字：校验结果里引用的原文、每人的部门数和问题总数都有上限，几 KB 的文件不会放大成几百 MB。
func TestImportIssuesBounded(t *testing.T) {
	e := newEnv(t)
	long := strings.Repeat("a", 32000)
	many := strings.TrimSuffix(strings.Repeat("a、", 16000), "、")
	p := e.plan(t, []string{long + "|" + long + "|" + long + "|" + many + "|" + long + "|" + long + "|" + long, "甲|N0001|13900000001|" + long + "|会计||",
		"乙|N0002|13900000002|" + strings.TrimSuffix(strings.Repeat("财务部、", 20), "、") + "|会计||"}, []string{long + "/" + long[:9] + "|" + long, long + "|", long + "|"})
	raw, err := json.Marshal(p.issues)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 20<<10 || p.issues[len(p.issues)-5].Msg != "部门“财务部”写了两次" || p.errorRows != 2 {
		t.Errorf("%d 条问题，JSON 共 %d 字节，%d 行有错误", len(p.issues), len(raw), p.errorRows)
	}
	if !slices.ContainsFunc(p.issues, func(i protocol.AdminImportIssue) bool {
		return i.Row == 2 && i.Msg == "一个人最多写 20 个部门"
	}) {
		t.Errorf("没有提示部门太多")
	}
	// 每行都有很多问题。
	bad := make([]string, 3000)
	for i := range bad {
		bad[i] = "||||||x"
	}
	d, err := parseImport(importFile(bad, nil))
	if err != nil {
		t.Fatal(err)
	}
	for i := range d.Users {
		d.Users[i].Cells[3] = "甲、乙、丙"
	}
	snap, err := e.org.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var fe *Error
	if _, err := d.check(t.Context(), e.svc.q, snap); !errors.As(err, &fe) || fe.Body.Details["reason"] != "too_large" {
		t.Errorf("问题太多 = %v", err)
	}
}

// 工号、部门编号是数字而且用了特殊格式时，读出的和 Excel 里看到的不同，不能悄悄导入。
func TestImportOddNumbers(t *testing.T) {
	e := newEnv(t)
	d, err := parseImport(importFile([]string{"甲|12|13900000001|财务部|会计||", "乙|13|13900000002|财务部|会计||",
		"丙|2026-03-12|13900000003|财务部|会计||2026-12-01", "丁|14|13900000004|财务部|会计|||2026-03-06"}, []string{"后勤处|12"}))
	if err != nil {
		t.Fatal(err)
	}
	d.Users[0].Odd, d.Users[1].Odd, d.Users[2].Dates, d.Depts[0].Odd, d.Users[3].Dates = []int{1}, []int{2, 7}, []int{1, 6}, []int{1}, []int{7} // 手机号带分隔的格式不影响
	raw, err := json.Marshal(d)                                                                                                                 // 存进数据库再校验时还在
	if err == nil {
		err = json.Unmarshal(raw, &d)
	}
	snap, e2 := e.org.Snapshot(t.Context())
	if err = errors.Join(err, e2); err != nil {
		t.Fatal(err)
	}
	p, err := d.check(t.Context(), e.svc.q, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.users) != 1 || p.users[0].no != "13" || len(p.issues) != 4 || p.issues[0].Column != "工号" || p.issues[0].Code != "invalid" ||
		!strings.Contains(p.issues[1].Msg, "读到的是 2026-03-12") || p.issues[2].Column != "办公室" || p.issues[3].Column != "部门编号" {
		t.Errorf("%+v %+v", p.users, p.issues)
	}
	// 问题清单里这几格不写读到的数值，没有改就再上传，仍然报错。
	issues, err := json.Marshal(p.issues)
	if err != nil {
		t.Fatal(err)
	}
	id := e.exec(t, `INSERT INTO user_imports (file_name, file_size, status, dept_rows, new_depts, user_rows, ok_rows, error_rows, confirm_rows, data, issues, created_by, created_at, expires_at)
		VALUES ('a.xlsx', 1, 'checked', 1, 0, 3, 1, 2, 0, ?, ?, ?, ?, ?)`, raw, issues, root, t0, t0)
	w, err := e.svc.ImportIssues(t.Context(), &Actor{UserID: root}, id)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = parseImport(xlsx.Write(w.sheets...)); err != nil || len(d.Users) != 3 || len(d.Depts) != 1 {
		t.Fatalf("问题清单 = %+v %v", d, err)
	}
	if p, err = d.check(t.Context(), e.svc.q, snap); err != nil || len(p.users) != 0 || len(p.issues) != 4 || p.issues[0].Msg != "还没有重新填写" || p.issues[2].Msg != "还没有重新填写" || p.issues[3].Msg != "还没有重新填写" {
		t.Errorf("原样上传问题清单 = %+v %v", p, err)
	}
}

// 以前下载的模板没有“办公室”这一列，照样能导入，第 8 列当作多出来的不管。
func TestImportOldTemplate(t *testing.T) {
	d, err := parseImport(xlsx.Write(xlsx.Sheet{Name: "人员", Rows: [][]string{append(slices.Clone(userColumns[:7]), "备注"),
		{"甲", "N0001", "13900000001", "财务部", "会计", "", "", "不是办公室"}}}))
	if err != nil || len(d.Users) != 1 || d.Users[0].Cell(4) != "会计" || d.Users[0].Cell(officeCol) != "" {
		t.Errorf("%+v %v", d, err)
	}
}

func TestParseImport(t *testing.T) {
	many := make([]string, 5001)
	for i := range many {
		many[i] = "甲"
	}
	for name, c := range map[string]struct {
		raw  []byte
		want string
	}{
		"不是 xlsx":  {[]byte("姓名,工号"), "not_xlsx"},
		"没有人员表":    {xlsx.Write(xlsx.Sheet{Name: "部门", Rows: [][]string{deptColumns}}), "bad_header"},
		"人员表是空的":   {xlsx.Write(xlsx.Sheet{Name: "人员"}), "bad_header"},
		"人员表头不对":   {xlsx.Write(xlsx.Sheet{Name: "人员", Rows: [][]string{{"工号", "姓名"}}}), "bad_header"},
		"部门表头不对":   {xlsx.Write(xlsx.Sheet{Name: "人员", Rows: [][]string{userColumns}}, xlsx.Sheet{Name: "部门", Rows: [][]string{{"部门"}}}), "bad_header"},
		"5001 行":   {importFile(many, nil), "too_many_rows"},
		"6000 行":   {importFile(append(many, many[:999]...), nil), "too_many_rows"},
		"5000 行":   {importFile(append([]string{"示例"}, many[:5000]...), nil), ""},
		"没有部门表也可以": {xlsx.Write(xlsx.Sheet{Name: "人员", Rows: [][]string{userColumns}}), ""},
	} {
		got := ""
		var e *Error
		if _, err := parseImport(c.raw); errors.As(err, &e) {
			got = fmt.Sprint(e.Body.Details["reason"])
		}
		if got != c.want {
			t.Errorf("%s = %s，应为 %s", name, got, c.want)
		}
	}
}
