package stub

// 管理后台 · Excel 导入：docs/api/http/admin.md「Excel 导入」的接口桩。
// 不解析上传的 Excel：只检查扩展名、文件头和大小，校验报告用一份固定的模拟「人员」表（18 行），
// 按当前数据逐行校验；确认后过 importDelay 把可以导入的行建成人员。下载的模板、问题清单、初始密码是接口桩生成的真 xlsx。

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/protocol"
)

const (
	adminImportMaxBytes = 10 << 20
	adminImportTTL      = 30 * time.Minute // 校验结果、初始密码清单的有效期
)

// adminImport 是一次导入。
type adminImport struct {
	info    protocol.AdminImport
	rows    [][]string // 模拟的「人员」表数据行：姓名、工号、手机号、部门、职务、邮箱、入职日期、办公室；第 i 行是 Excel 第 i+2 行
	ok      []bool     // 上传时校验通过的行
	pw      [][]string // 新账号的初始密码：姓名、工号、主部门、初始密码；下载一次后清空
	pwTaken bool
}

var adminImportNames = []string{"陈晨", "杨帆", "黄磊", "赵敏", "周杰", "吴迪", "徐静", "孙浩",
	"胡军", "朱琳", "高峰", "林涛", "何欣", "郭强", "马丽", "罗斌"}

// adminImportRows 生成模拟的「人员」表：Excel 第 9 行的工号 IT0012 已存在（错误），第 16 行的部门“后勤处”不存在（需确认），
// 其余 16 行可以导入；工号、手机号、邮箱按导入 ID 生成，每次导入都不重复。
func adminImportRows(id int64) [][]string {
	var rows [][]string
	n := 0
	for row := 2; row <= 19; row++ {
		switch row {
		case 9:
			rows = append(rows, []string{"张伟", "IT0012", "13700008812", "信息技术部/运维组", "运维工程师", "", "", ""})
		case 16:
			rows = append(rows, []string{"刘芳", fmt.Sprintf("IM%d99", id), fmt.Sprintf("199%04d9999", id%10000), "后勤处", "后勤专员", "", "", ""})
		default:
			dept, title := "信息技术部/运维组", "运维工程师"
			if n%2 == 1 {
				dept, title = "信息技术部/网络与安全组", "网络工程师"
			}
			no := fmt.Sprintf("IM%d%02d", id, n+1)
			rows = append(rows, []string{adminImportNames[n], no, fmt.Sprintf("199%04d%04d", id%10000, n+1), dept, title,
				strings.ToLower(no) + "@corp.local", "2026-12-01", "三楼 306"})
			n++
		}
	}
	return rows
}

// adminDeptByPath 按“信息技术部/运维组”这样的路径（不写根部门）找部门。
func (s *Server) adminDeptByPath(path string) *dept {
	var cur *dept
	for _, d := range s.depts {
		if d.parentID == 0 {
			cur = d
		}
	}
	for _, part := range strings.Split(path, "/") {
		if cur == nil {
			return nil
		}
		var next *dept
		for _, d := range s.depts {
			if d.parentID == cur.id && d.name == strings.TrimSpace(part) {
				next = d
			}
		}
		cur = next
	}
	return cur
}

// adminImportCheck 按当前数据逐行校验，返回问题（按行号排列）和每行是否可以导入。
func (s *Server) adminImportCheck(rows [][]string) ([]protocol.AdminImportIssue, []bool) {
	issues := []protocol.AdminImportIssue{}
	ok := make([]bool, len(rows))
	seenNo, seenEmail, seenPhone := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, row := range rows {
		name, no, phone, depts, title, email, joined := row[0], row[1], row[2], row[3], row[4], row[5], row[6]
		bad, confirm := false, false
		add := func(column, level, code, msg string) {
			issues = append(issues, protocol.AdminImportIssue{Sheet: protocol.AdminSheetUsers, Row: i + 2, Name: name,
				Column: column, Level: level, Code: code, Msg: msg})
			if level == protocol.AdminIssueError {
				bad = true
			} else {
				confirm = true
			}
		}
		for j, col := range []string{"姓名", "工号", "手机号", "部门", "职务"} {
			if strings.TrimSpace(row[j]) == "" {
				add(col, protocol.AdminIssueError, protocol.AdminIssueRequired, col+"不能为空")
			}
		}
		switch {
		case utf8.RuneCountInString(name) > adminNameMax:
			add("姓名", protocol.AdminIssueError, protocol.AdminIssueTooLong, "姓名超过 32 字")
		case no != "" && !adminEmployeeNoRe.MatchString(no):
			add("工号", protocol.AdminIssueError, protocol.AdminIssueInvalid, "工号只能含字母、数字、- 和 _")
		case phone != "" && !adminPhoneRe.MatchString(phone):
			add("手机号", protocol.AdminIssueError, protocol.AdminIssueInvalid, "手机号应为 11 位数字")
		case email != "" && !adminEmailRe.MatchString(email):
			add("邮箱", protocol.AdminIssueError, protocol.AdminIssueInvalid, "邮箱格式不对")
		case joined != "" && func() bool { _, err := time.Parse(time.DateOnly, joined); return err != nil }():
			add("入职日期", protocol.AdminIssueError, protocol.AdminIssueInvalid, "入职日期格式不对")
		}
		lowerNo := strings.ToLower(no)
		switch {
		case no == "":
		case seenNo[lowerNo]:
			add("工号", protocol.AdminIssueError, protocol.AdminIssueDuplicateInFile, "工号 "+no+" 在文件里重复")
		case s.adminUsernameTaken(no, 0):
			msg := "工号 " + no + " 已有待审核的注册申请"
			for _, u := range s.users {
				if strings.EqualFold(u.username, no) {
					msg = fmt.Sprintf("工号 %s 已存在（%s · %s）", no, s.deptRef(primaryDept(u)).Name, u.name)
				}
			}
			add("工号", protocol.AdminIssueError, protocol.AdminIssueEmployeeNoExists, msg)
		}
		seenNo[lowerNo] = true
		switch {
		case email == "":
		case seenEmail[email]:
			add("邮箱", protocol.AdminIssueError, protocol.AdminIssueDuplicateInFile, "邮箱 "+email+" 在文件里重复")
		case s.adminEmailOwner(email, 0) != nil:
			add("邮箱", protocol.AdminIssueError, protocol.AdminIssueEmailExists, "邮箱 "+email+" 已有人使用")
		}
		seenEmail[email] = true
		if phone != "" && (seenPhone[phone] || s.adminPhoneOwner(phone, 0) != nil) {
			add("手机号", protocol.AdminIssueConfirm, protocol.AdminIssuePhoneExists, "手机号 "+phone+" 与已有人员相同")
		}
		seenPhone[phone] = true
		for _, path := range strings.Split(depts, "、") {
			if path != "" && s.adminDeptByPath(path) == nil {
				add("部门", protocol.AdminIssueConfirm, protocol.AdminIssueDeptNotFound, "部门“"+path+"”不存在，可先新建部门")
			}
		}
		_ = title
		ok[i] = !bad && !confirm
	}
	return issues, ok
}

func adminImportBadFile(reason, msg string) *apiError {
	return fail(http.StatusBadRequest, protocol.CodeAdminImportBadFile, msg, map[string]any{"reason": reason})
}

func (s *Server) adminImportTemplate(_ *adminReq) (int, any, *apiError) {
	users := [][]string{{"姓名", "工号", "手机号", "部门", "职务", "邮箱", "入职日期", "办公室"},
		{"示例：张三", "IT0100", "13800000100", "信息技术部/运维组、综合办公室", "运维工程师", "zhangsan@corp.local", "2026-12-01", "三楼 306"}}
	depts := [][]string{{"部门路径", "部门编号"}, {"示例：信息技术部/运维组", "D-010201"}}
	return http.StatusOK, &adminDownload{name: "人员导入模板.xlsx", mime: adminXLSXMime,
		data: adminXLSX([]adminSheet{{name: "人员", rows: users}, {name: "部门", rows: depts}})}, nil
}

func (s *Server) adminImportUpload(r *adminReq) (int, any, *apiError) {
	fh, err := r.c.FormFile("file")
	if err != nil {
		return 0, nil, badField("file", "required")
	}
	if fh.Size > adminImportMaxBytes {
		return 0, nil, adminImportBadFile("too_large", "文件超过 10 MB")
	}
	f, err := fh.Open()
	if err != nil {
		return 0, nil, badField("file", "unreadable")
	}
	head := make([]byte, 4)
	n, _ := io.ReadFull(f, head)
	_ = f.Close()
	if !strings.HasSuffix(strings.ToLower(fh.Filename), ".xlsx") || !bytes.Equal(head[:n], []byte("PK\x03\x04")) {
		return 0, nil, adminImportBadFile("not_xlsx", "请上传 .xlsx 格式的 Excel 文件")
	}
	id := s.newID()
	now := s.now().UTC().Truncate(time.Millisecond)
	rows := adminImportRows(id)
	issues, ok := s.adminImportCheck(rows)
	info := protocol.AdminImport{ID: id, FileName: fh.Filename, FileSize: fh.Size, Status: protocol.AdminImportChecked,
		UserRows: len(rows), Issues: issues, CreatedAt: now, ExpiresAt: now.Add(adminImportTTL)}
	for i := range rows {
		switch {
		case ok[i]:
			info.OKRows++
		case slices.ContainsFunc(issues, func(x protocol.AdminImportIssue) bool { return x.Row == i+2 && x.Level == protocol.AdminIssueError }):
			info.ErrorRows++
		default:
			info.ConfirmRows++
		}
	}
	s.adminDB().imports[id] = &adminImport{info: info, rows: rows, ok: ok}
	s.adminLog(r, "admin.import.upload", fmt.Sprintf("import:%d", id), fh.Filename,
		fmt.Sprintf("上传导入文件 %s：%d 行可导入，%d 行有错误，%d 行需确认", fh.Filename, info.OKRows, info.ErrorRows, info.ConfirmRows),
		map[string]any{"file_name": fh.Filename, "user_rows": info.UserRows, "ok_rows": info.OKRows,
			"error_rows": info.ErrorRows, "confirm_rows": info.ConfirmRows})
	return http.StatusCreated, s.adminImportView(s.adminDB().imports[id]), nil
}

// adminImportView 是导入对象；校验后 30 分钟没确认的改为 expired，初始密码清单过期或已下载的标为不可下载。
func (s *Server) adminImportView(imp *adminImport) protocol.AdminImport {
	now := s.now()
	if imp.info.Status == protocol.AdminImportChecked && now.After(imp.info.ExpiresAt) {
		imp.info.Status = protocol.AdminImportExpired
	}
	v := imp.info
	v.Issues = append([]protocol.AdminImportIssue{}, imp.info.Issues...)
	if imp.info.Result != nil {
		res := *imp.info.Result
		res.PasswordsAvailable = s.adminPasswordsAvailable(imp)
		v.Result = &res
	}
	return v
}

func (s *Server) adminPasswordsAvailable(imp *adminImport) bool {
	res := imp.info.Result
	return imp.info.Status == protocol.AdminImportDone && res != nil && res.PasswordsExpireAt != nil &&
		!imp.pwTaken && len(imp.pw) > 0 && s.now().Before(*res.PasswordsExpireAt)
}

func (s *Server) adminFindImport(r *adminReq) (*adminImport, *apiError) {
	id, e := pathID(r.c, "import_id")
	if e != nil {
		return nil, e
	}
	imp := s.adminDB().imports[id]
	if imp == nil {
		return nil, notFoundMsg("导入记录不存在")
	}
	return imp, nil
}

func (s *Server) adminGetImport(r *adminReq) (int, any, *apiError) {
	imp, e := s.adminFindImport(r)
	if e != nil {
		return 0, nil, e
	}
	return http.StatusOK, s.adminImportView(imp), nil
}

func (s *Server) adminImportIssues(r *adminReq) (int, any, *apiError) {
	imp, e := s.adminFindImport(r)
	if e != nil {
		return 0, nil, e
	}
	out := [][]string{{"姓名", "工号", "手机号", "部门", "职务", "邮箱", "入职日期", "办公室", "问题", "处理"}}
	for i, row := range imp.rows {
		var msgs []string
		action := "已跳过（需确认）"
		all := imp.info.Issues
		if imp.info.Result != nil {
			all = slices.Concat(all, imp.info.Result.LateIssues)
		}
		for _, is := range all {
			if is.Row == i+2 {
				msgs = append(msgs, is.Msg)
				if is.Level == protocol.AdminIssueError {
					action = "不导入"
				}
			}
		}
		if len(msgs) > 0 {
			out = append(out, append(slices.Clone(row), strings.Join(msgs, "；"), action))
		}
	}
	s.adminLog(r, "admin.import.issues_download", fmt.Sprintf("import:%d", imp.info.ID), imp.info.FileName,
		"下载导入问题清单", map[string]any{"count": len(out) - 1})
	return http.StatusOK, &adminDownload{name: "导入问题清单.xlsx", mime: adminXLSXMime,
		data: adminXLSX([]adminSheet{{name: "人员", rows: out}})}, nil
}

func (s *Server) adminImportConfirm(r *adminReq) (int, any, *apiError) {
	imp, e := s.adminFindImport(r)
	if e != nil {
		return 0, nil, e
	}
	st := s.adminDB()
	if s.adminImportView(imp).Status != protocol.AdminImportChecked {
		return 0, nil, fail(http.StatusGone, protocol.CodeAdminImportExpired, "校验结果已过期或已经导入，请重新上传", nil)
	}
	for id, other := range st.imports {
		if other.info.Status == protocol.AdminImportImporting {
			return 0, nil, fail(http.StatusConflict, protocol.CodeConflict, "另一次导入正在写入，请稍后再试",
				map[string]any{"import_id": id})
		}
	}
	if imp.info.OKRows == 0 {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "没有可导入的行", nil)
	}
	imp.info.Status = protocol.AdminImportImporting
	target := fmt.Sprintf("import:%d", imp.info.ID)
	s.adminLog(r, "admin.import.confirm", target, imp.info.FileName, "确认导入 "+imp.info.FileName,
		map[string]any{"ok_rows": imp.info.OKRows})
	done := auditInput{role: r.role(), actorID: r.u.id, actorName: r.u.name, action: "admin.import.confirm",
		target: target, targetLabel: imp.info.FileName, ip: r.c.ClientIP()}
	time.AfterFunc(st.importDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.adminImportFinish(imp, done)
	})
	return http.StatusAccepted, s.adminImportView(imp), nil
}

// adminImportFinish 写入可以导入的行：按写入时的数据重新校验，被别人占用了工号、邮箱的行跳过。调用方持有 mu。
func (s *Server) adminImportFinish(imp *adminImport, log auditInput) {
	st := s.adminDB()
	now := s.now().UTC().Truncate(time.Millisecond)
	issues, ok := s.adminImportCheck(imp.rows)
	late := slices.DeleteFunc(issues, func(i protocol.AdminImportIssue) bool { return !imp.ok[i.Row-2] })
	created, skipped := 0, imp.info.ErrorRows+imp.info.ConfirmRows
	for i, row := range imp.rows {
		if !imp.ok[i] {
			continue
		}
		if !ok[i] {
			skipped++
			continue
		}
		var depts []protocol.OrgMembership
		for j, path := range strings.Split(row[3], "、") {
			d := s.adminDeptByPath(path)
			m := protocol.OrgMembership{DeptID: d.id, Primary: j == 0, Sort: s.adminLastSort(d.id, 0)}
			if j == 0 {
				m.Title = row[4]
			}
			depts = append(depts, m)
		}
		pw := s.adminNewPassword()
		u := &user{id: s.newID(), username: row[1], name: row[0], password: pw, mustChange: st.login.Password.ForceChangeAfterReset,
			roles: []protocol.AuthRole{}, depts: depts, phone: row[2], office: row[7], createdAt: now}
		s.users[u.id], s.byName[u.username] = u, u
		st.meta[u.id] = &adminUserMeta{source: protocol.AdminSourceImport, email: row[5], joinedOn: row[6]}
		s.adminDropRejectedReg(u.username)
		s.adminApplyFieldScopes(u)
		s.adminSyncGroups(u)
		imp.pw = append(imp.pw, []string{u.name, u.username, s.deptRef(depts[0].DeptID).Name, pw})
		created++
	}
	expire := now.Add(adminImportTTL)
	imp.info.Status = protocol.AdminImportDone
	imp.info.Result = &protocol.AdminImportResult{CreatedUsers: created, SkippedRows: skipped, LateIssues: late, FinishedAt: now,
		PasswordsAvailable: created > 0, PasswordsExpireAt: &expire}
	if created > 0 {
		s.orgPushChanged()
	}
	log.summary = fmt.Sprintf("导入完成：新建 %d 人，跳过 %d 行", created, skipped)
	log.detail = map[string]any{"created_depts": 0, "created_users": created, "skipped_rows": skipped}
	s.auditWrite(log)
}

func (s *Server) adminImportPasswords(r *adminReq) (int, any, *apiError) {
	imp, e := s.adminFindImport(r)
	if e != nil {
		return 0, nil, e
	}
	if !s.adminPasswordsAvailable(imp) {
		return 0, nil, fail(http.StatusGone, protocol.CodeAdminPasswordsUnavailable, "初始密码清单已下载过或已过期", nil)
	}
	rows := append([][]string{{"姓名", "工号", "主部门", "初始密码"}}, imp.pw...)
	count := len(imp.pw)
	imp.pw, imp.pwTaken = nil, true
	s.adminLog(r, "admin.import.passwords_download", fmt.Sprintf("import:%d", imp.info.ID), imp.info.FileName,
		fmt.Sprintf("下载 %d 个新账号的初始密码", count), map[string]any{"count": count})
	return http.StatusOK, &adminDownload{name: fmt.Sprintf("初始密码-%d.xlsx", imp.info.ID), mime: adminXLSXMime,
		data: adminXLSX([]adminSheet{{name: "初始密码", rows: rows}})}, nil
}

// ---- xlsx ----

// adminSheet 是 xlsx 里的一个工作表，单元格都是文字。
type adminSheet struct {
	name string
	rows [][]string
}

func adminXMLEscape(v string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(v))
	return b.String()
}

// adminXLSX 生成只含文字单元格（inlineStr）的最小 xlsx，Excel、WPS 都能打开。
func adminXLSX(sheets []adminSheet) []byte {
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	const ns = `http://schemas.openxmlformats.org/`
	var types, list, rels strings.Builder
	bodies := make([]string, len(sheets))
	for i, sh := range sheets {
		n := i + 1
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&list, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, adminXMLEscape(sh.name), n, n)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="%sofficeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, n, ns, n)
		var b strings.Builder
		b.WriteString(head + `<worksheet xmlns="` + ns + `spreadsheetml/2006/main"><sheetData>`)
		for ri, row := range sh.rows {
			fmt.Fprintf(&b, `<row r="%d">`, ri+1)
			for _, cell := range row {
				b.WriteString(`<c t="inlineStr"><is><t xml:space="preserve">` + adminXMLEscape(cell) + `</t></is></c>`)
			}
			b.WriteString(`</row>`)
		}
		b.WriteString(`</sheetData></worksheet>`)
		bodies[i] = b.String()
	}
	files := []struct{ name, body string }{
		{"[Content_Types].xml", head + `<Types xmlns="` + ns + `package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			types.String() + `</Types>`},
		{"_rels/.rels", head + `<Relationships xmlns="` + ns + `package/2006/relationships">` +
			`<Relationship Id="rId1" Type="` + ns + `officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", head + `<workbook xmlns="` + ns + `spreadsheetml/2006/main" xmlns:r="` + ns +
			`officeDocument/2006/relationships"><sheets>` + list.String() + `</sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", head + `<Relationships xmlns="` + ns + `package/2006/relationships">` + rels.String() + `</Relationships>`},
	}
	for i, body := range bodies {
		files = append(files, struct{ name, body string }{fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), body})
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			panic(err) // 写内存不会出错
		}
		_, _ = io.WriteString(w, f.body)
	}
	_ = zw.Close()
	return buf.Bytes()
}
