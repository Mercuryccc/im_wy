package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

const (
	importMaxRows = 5000
	// 校验结果的上限：一个单元格可以有 3 万多字，每条问题都照抄就会放大成几百 MB。
	importMaxDepts  = 20    // 一个人最多写几个部门
	importMaxIssues = 20000 // 问题总条数
	quoteMax        = 100   // 问题里引用单元格的原文，最多几个字

	// 问题清单里代替读不出的工号、部门编号，不改就再上传仍然报错。
	refillMark = "（请重新填写）"
)

// quote 是问题里引用的单元格原文，太长时只留开头。
func quote(v string) string {
	if r := []rune(v); len(r) > quoteMax {
		return string(r[:quoteMax]) + "…"
	}
	return v
}

// unreadable 检查按文字读的列（工号、部门编号）：单元格是数字、显示的内容又和读出的不同时返回说明，不能悄悄导入。
func unreadable(r xlsx.Row, col int) string {
	switch {
	case r.Cell(col) == refillMark:
		return "还没有重新填写"
	case slices.Contains(r.Odd, col), slices.Contains(r.Dates, col):
		return "单元格用了日期或特殊的数字格式，读不出显示的内容（读到的是 " + quote(r.Cell(col)) + "），请改成“文本”格式后重新填写"
	}
	return ""
}

const officeCol = 7 // 办公室在「人员」表的位置，从 0 数

// unreadableOffice 检查办公室：像“3-06”这样的会被 Excel 当成日期，不能按读到的值导入。没填的不管。
func unreadableOffice(r xlsx.Row) string {
	if r.Cell(officeCol) == "" {
		return ""
	}
	return unreadable(r, officeCol)
}

// importData 是上传的两个工作表里的数据行，不含表头和示例；存在 user_imports.data，确认写入时再校验一遍。
type importData struct {
	Users []xlsx.Row `json:"users"`
	Depts []xlsx.Row `json:"depts"`
}

func badFile(reason, msg string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeAdminImportBadFile, msg, map[string]any{"reason": reason})
}

// parseImport 读出上传的工作簿。表头要和模板一样，后面多出来的列不管（例如下载的问题清单改好后直接上传）。
func parseImport(raw []byte) (*importData, error) {
	b, err := xlsx.Open(raw)
	if err != nil {
		return nil, readError(err)
	}
	if !b.Has(sheetUsers) {
		return nil, badFile("bad_header", "没有找到「人员」工作表，请用下载的模板填写")
	}
	d := &importData{}
	for _, t := range []struct {
		sheet  string
		header []string
		rows   *[]xlsx.Row
	}{{sheetUsers, userColumns, &d.Users}, {sheetDepts, deptColumns, &d.Depts}} {
		if !b.Has(t.sheet) {
			continue
		}
		rows, err := b.Rows(t.sheet, importMaxRows+100) // 多出来的是表头和示例
		if err != nil {
			return nil, readError(err)
		}
		if len(rows) == 0 && t.sheet == sheetDepts {
			continue
		}
		if t.sheet == sheetUsers && len(rows) > 0 && rows[0].Cell(officeCol) != officeColumn {
			t.header = t.header[:officeCol]
		}
		for i, name := range t.header {
			if len(rows) == 0 || rows[0].Cell(i) != name {
				return nil, badFile("bad_header", "「"+t.sheet+"」表的表头和模板不一致，请用下载的模板填写")
			}
		}
		for _, r := range rows[1:] {
			r.Cells = r.Cells[:min(len(r.Cells), len(t.header))]
			for i := range r.Cells {
				r.Cells[i] = strings.TrimSpace(r.Cells[i])
			}
			if strings.Join(r.Cells, "") != "" && !strings.HasPrefix(r.Cell(0), examplePrefix) {
				*t.rows = append(*t.rows, r)
			}
		}
		if len(*t.rows) > importMaxRows {
			return nil, readError(xlsx.ErrRows)
		}
	}
	return d, nil
}

func readError(err error) error {
	switch {
	case errors.Is(err, xlsx.ErrRows):
		return badFile("too_many_rows", "一次最多导入 5000 行，请分几个文件导入")
	case errors.Is(err, xlsx.ErrTooLarge):
		return badFile("too_large", "文件内容太多，请分几个文件导入")
	}
	return badFile("not_xlsx", "请上传 .xlsx 格式的 Excel 文件")
}

// importPlan 是按现在的组织数据校验的结果。
type importPlan struct {
	issues    []protocol.AdminImportIssue
	depts     []importDept // 要新建的部门，上级在前
	users     []importUser // 可以导入的人员
	errorRows int          // 「人员」表里有错误的行数
	existing  map[string]int64
}

type importDept struct {
	path, parent string // 小写的路径；上级是根部门时 parent 为空
	name, code   string
}

type importUser struct {
	newUser
	row   int
	depts []string // 部门的小写路径，第一个是主部门
	title string
}

// splitPath 整理部门路径，返回各级名称和用来比较的小写路径。
func splitPath(v string) (parts []string, key string) {
	for p := range strings.SplitSeq(v, "/") {
		parts = append(parts, strings.TrimSpace(p))
	}
	return parts, strings.ToLower(strings.Join(parts, "/"))
}

// deptPaths 是现有部门的小写路径（不含根部门的名称）到部门 ID；根部门是空路径。
// 名称里有“/”的部门和它的下级不能用路径表示，不在里面。
func deptPaths(snap *org.Snapshot) map[string]int64 {
	out, path := map[string]int64{}, map[int64]string{}
	for _, id := range snap.LiveDepts() { // 先上级后下级
		d, _ := snap.Dept(id)
		above, ok := path[d.ParentID]
		if d.ParentID != 0 && (!ok || strings.Contains(d.Name, "/")) {
			continue
		}
		if d.ParentID != 0 {
			path[id] = strings.TrimPrefix(above+"/"+strings.ToLower(d.Name), "/")
		} else {
			path[id] = ""
		}
		out[path[id]] = id
	}
	return out
}

// check 按现在的组织数据逐行校验。
func (d *importData) check(ctx context.Context, q *db.Queries, snap *org.Snapshot) (*importPlan, error) {
	if len(snap.LiveDepts()) == 0 { // 部门路径都从根部门往下写，没有它会导入出好几个最上级部门
		return nil, fail(http.StatusConflict, protocol.CodeConflict, "系统里还没有最上级部门，不能导入。请先在服务器上执行 imctl admin create", nil)
	}
	all, err := people(ctx, q, snap, 0)
	if err != nil {
		return nil, err
	}
	pending, err := q.ListPendingUsernames(ctx)
	if err != nil {
		return nil, err
	}
	codes, err := deptCodes(ctx, q)
	if err != nil {
		return nil, err
	}
	p := &importPlan{issues: []protocol.AdminImportIssue{}, existing: deptPaths(snap)}
	known := p.checkDepts(d.Depts, snap, codes)
	depts := p.issues
	p.issues = nil
	p.checkUsers(d.Users, snap, all, pending, known)
	if len(p.issues)+len(depts) > importMaxIssues {
		return nil, badFile("too_large", "文件里的问题太多，请检查各列有没有填错位置，或分几个文件导入")
	}
	p.issues = append(append([]protocol.AdminImportIssue{}, p.issues...), depts...) // 人员表在前
	return p, nil
}

// checkDepts 校验「部门」表，返回写入后会有的全部部门路径。
func (p *importPlan) checkDepts(rows []xlsx.Row, snap *org.Snapshot, codes map[int64]string) map[string]bool {
	known, usedCode := map[string]bool{}, map[string]string{}
	for path := range p.existing {
		known[path] = path != "" // 不能写成根部门
	}
	for id, code := range codes {
		if d, ok := snap.Dept(id); ok && code != "" {
			usedCode[strings.ToLower(code)] = d.Name
		}
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if len(p.issues) > importMaxIssues { // 不再往下查，由 check 报错
			break
		}
		parts, key := splitPath(r.Cell(0))
		code := r.Cell(1)
		n := len(p.issues)
		add := func(column, level, why, msg string) {
			p.issues = append(p.issues, protocol.AdminImportIssue{Sheet: protocol.AdminSheetDepts, Row: r.N, Name: quote(r.Cell(0)), Column: column, Level: level, Code: why, Msg: msg})
		}
		name, parent := parts[len(parts)-1], ""
		if len(parts) > 1 {
			_, parent = splitPath(strings.Join(parts[:len(parts)-1], "/"))
		}
		fields := map[string]string{}
		checkText(fields, "name", name)
		checkCode(fields, code)
		owner, used := usedCode[strings.ToLower(code)]
		switch {
		case r.Cell(0) == "":
			add("部门路径", protocol.AdminIssueError, protocol.AdminIssueRequired, "部门路径不能为空")
		case seen[key]:
			add("部门路径", protocol.AdminIssueError, protocol.AdminIssueDuplicateInFile, "部门“"+quote(r.Cell(0))+"”在文件里重复")
		case known[key]: // 已有的部门直接使用
		case slices.Contains(parts, ""):
			add("部门路径", protocol.AdminIssueError, protocol.AdminIssueInvalid, "部门路径格式不对，下级用“/”，如“信息技术部/运维组”")
		case fields["name"] != "":
			add("部门路径", protocol.AdminIssueError, protocol.AdminIssueTooLong, "部门名称超过 32 字")
		case parent != "" && !known[parent]:
			add("部门路径", protocol.AdminIssueConfirm, protocol.AdminIssueDeptNotFound, "上级部门“"+quote(strings.Join(parts[:len(parts)-1], "/"))+"”不存在，要先建上级部门或写在更前面的行")
		case unreadable(r, 1) != "":
			add("部门编号", protocol.AdminIssueError, protocol.AdminIssueInvalid, unreadable(r, 1))
		case fields["code"] != "":
			add("部门编号", protocol.AdminIssueError, protocol.AdminIssueTooLong, "部门编号超过 32 字")
		case code != "" && used && owner == "":
			add("部门编号", protocol.AdminIssueError, protocol.AdminIssueDuplicateInFile, "部门编号 "+code+" 在文件里重复")
		case code != "" && used:
			add("部门编号", protocol.AdminIssueError, protocol.AdminIssueInvalid, "部门编号 "+code+" 已被“"+owner+"”使用")
		}
		seen[key] = true
		if len(p.issues) > n || known[key] {
			continue
		}
		known[key] = true
		if code != "" {
			usedCode[strings.ToLower(code)] = "" // 空表示文件里前面的行用了
		}
		p.depts = append(p.depts, importDept{path: key, parent: parent, name: name, code: code})
	}
	return known
}

// 字段名（check.go 的检查函数用的）对应的列和说明。
var importFields = []struct{ field, column, tooLong, invalid string }{
	{"display_name", "姓名", "姓名超过 32 字", ""},
	{"employee_no", "工号", "工号超过 32 字", "工号只能含字母、数字、- 和 _"},
	{"phone", "手机号", "", "手机号应为 11 位数字"},
	{"depts", "部门", "", ""},
	{"title", "职务", "职务超过 32 字", ""},
	{"email", "邮箱", "邮箱超过 128 字", "邮箱格式不对"},
	{"joined_on", "入职日期", "", "入职日期格式不对，应为 Excel 日期或 YYYY-MM-DD"},
	{"office", officeColumn, "办公室超过 64 字", ""},
}

func (p *importPlan) checkUsers(rows []xlsx.Row, snap *org.Snapshot, all []*person, pending []string, known map[string]bool) {
	noMsg, emails, phones := map[string]string{}, map[string]bool{}, map[string]bool{}
	for _, no := range pending {
		noMsg[strings.ToLower(no)] = "工号 " + no + " 已有待审核的注册申请"
	}
	for _, u := range all {
		who := u.DisplayName
		if ref := u.primary(); ref != 0 {
			d, _ := snap.Dept(ref)
			who = d.Name + " · " + who
		}
		noMsg[strings.ToLower(u.Username)] = "工号 " + u.Username + " 已存在（" + who + "）"
		emails[strings.ToLower(u.Email.String)], phones[u.Phone] = true, true
	}
	fileNo, fileEmail := map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		if len(p.issues) > importMaxIssues {
			break
		}
		u := importUser{row: r.N, title: r.Cell(4), newUser: newUser{name: r.Cell(0), no: r.Cell(1), phone: r.Cell(2),
			email: normEmail(r.Cell(5)), joinedOn: r.Cell(6), office: r.Cell(officeCol), source: protocol.AdminSourceImport}}
		n, bad := len(p.issues), false
		add := func(column, level, code, msg string) {
			p.issues = append(p.issues, protocol.AdminImportIssue{Sheet: protocol.AdminSheetUsers, Row: r.N, Name: quote(u.name), Column: column, Level: level, Code: code, Msg: msg})
			bad = bad || level == protocol.AdminIssueError
		}
		fields := map[string]string{}
		checkText(fields, "display_name", u.name)
		checkEmployeeNo(fields, u.no)
		checkPhone(fields, u.phone)
		checkText(fields, "title", u.title)
		checkEmail(fields, u.email)
		checkDate(fields, "joined_on", u.joinedOn)
		checkOffice(fields, u.office)
		if r.Cell(3) == "" {
			fields["depts"] = "required"
		}
		odd := unreadable(r, 1)
		if odd != "" { // 不再报字符不对
			delete(fields, "employee_no")
		}
		for _, f := range importFields {
			switch fields[f.field] {
			case "required":
				add(f.column, protocol.AdminIssueError, protocol.AdminIssueRequired, f.column+"不能为空")
			case "too_long":
				add(f.column, protocol.AdminIssueError, protocol.AdminIssueTooLong, f.tooLong)
			case "invalid":
				add(f.column, protocol.AdminIssueError, protocol.AdminIssueInvalid, f.invalid)
			}
		}
		if why := unreadableOffice(r); why != "" {
			add(officeColumn, protocol.AdminIssueError, protocol.AdminIssueInvalid, why)
		}
		no := strings.ToLower(u.no)
		switch {
		case odd != "":
			add("工号", protocol.AdminIssueError, protocol.AdminIssueInvalid, odd)
		case fields["employee_no"] != "": // 格式不对的不再查重复
		case fileNo[no]:
			add("工号", protocol.AdminIssueError, protocol.AdminIssueDuplicateInFile, "工号 "+u.no+" 在文件里重复")
		case noMsg[no] != "":
			add("工号", protocol.AdminIssueError, protocol.AdminIssueEmployeeNoExists, noMsg[no])
		}
		switch {
		case u.email == "", fields["email"] != "":
		case fileEmail[u.email]:
			add("邮箱", protocol.AdminIssueError, protocol.AdminIssueDuplicateInFile, "邮箱 "+u.email+" 在文件里重复")
		case emails[u.email]:
			add("邮箱", protocol.AdminIssueError, protocol.AdminIssueEmailExists, "邮箱 "+u.email+" 已有人使用")
		}
		if fields["phone"] == "" && phones[u.phone] {
			add("手机号", protocol.AdminIssueConfirm, protocol.AdminIssuePhoneExists, "手机号 "+u.phone+" 与已有人员或文件里的其他行相同")
		}
		fileNo[no], fileEmail[u.email], phones[u.phone] = true, true, true
		for path := range strings.SplitSeq(r.Cell(3), "、") {
			_, key := splitPath(path)
			if key == "" { // 多写的顿号
				continue
			}
			if len(u.depts) == importMaxDepts {
				add("部门", protocol.AdminIssueError, protocol.AdminIssueInvalid, fmt.Sprintf("一个人最多写 %d 个部门", importMaxDepts))
				break
			}
			switch {
			case slices.Contains(u.depts, key):
				add("部门", protocol.AdminIssueError, protocol.AdminIssueInvalid, "部门“"+quote(strings.TrimSpace(path))+"”写了两次")
			case !known[key]:
				add("部门", protocol.AdminIssueConfirm, protocol.AdminIssueDeptNotFound, "部门“"+quote(strings.TrimSpace(path))+"”不存在，可先新建部门")
			}
			u.depts = append(u.depts, key)
		}
		if len(u.depts) == 0 && r.Cell(3) != "" {
			add("部门", protocol.AdminIssueError, protocol.AdminIssueInvalid, "部门格式不对，多个部门用“、”分隔")
		}
		switch {
		case bad:
			p.errorRows++
		case len(p.issues) == n:
			p.users = append(p.users, u)
		}
	}
}
