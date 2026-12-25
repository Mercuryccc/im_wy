package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// upload 上传导入文件；失败时返回错误码。
func (e *env) upload(t *testing.T, name string, raw []byte) (string, *protocol.AdminImport) {
	t.Helper()
	var buf bytes.Buffer
	m := multipart.NewWriter(&buf)
	w, err := m.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(raw)
	_ = m.Close()
	req := httptest.NewRequest("POST", prefix+"/import", &buf)
	req.Header.Set("Content-Type", m.FormDataContentType())
	s, rec := e.send(t, root, req)
	v := &protocol.AdminImport{}
	if rec.Code < 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
			t.Fatal(err)
		}
	}
	return s, v
}

func TestImportUpload(t *testing.T) {
	e := newEnv(t)
	for name, c := range map[string]struct {
		file string
		raw  []byte
		want string
	}{
		"扩展名不对":    {"a.xls", importFile(nil, nil), `400 import_bad_file {"reason":"not_xlsx"}`},
		"不是 xlsx":  {"a.xlsx", []byte("x"), `400 import_bad_file {"reason":"not_xlsx"}`},
		"超过 10 MB": {"a.xlsx", make([]byte, 10<<20+1), `400 import_bad_file {"reason":"too_large"}`},
		"请求体太大":    {"a.xlsx", make([]byte, 12<<20), "413 payload_too_large"},
	} {
		s, _ := e.upload(t, c.file, c.raw)
		want(t, name, s, c.want)
	}
	want(t, "没有文件", e.call(t, root, "POST", "/import", nil, nil), `400 invalid_request {"fields":{"file":"required"}}`)
	e.logs()

	s, v := e.upload(t, "名单.xlsx", importFile([]string{"示例|", "甲|N0001|13900000001|后勤处|司机||", "乙|T0009|13900000002|后勤处|厨师||", "丙|N0003|13700000009|食堂|厨师||2026-12-01"},
		[]string{"后勤处|", "没有的部门/食堂|"}))
	want(t, "上传", s, "201")
	if v.FileName != "名单.xlsx" || v.FileSize == 0 || v.Status != "checked" || fmt.Sprint(v.DeptRows, v.NewDepts, v.UserRows, v.OKRows, v.ErrorRows, v.ConfirmRows) != "2 1 3 1 1 1" ||
		len(v.Issues) != 4 || v.Result != nil || !v.CreatedAt.Equal(t0) || !v.ExpiresAt.Equal(t0.Add(30*time.Minute)) {
		t.Errorf("导入对象 = %+v", v)
	}
	if n := e.row(t, "SELECT COUNT(*) FROM users"); n != "8" {
		t.Errorf("上传不该写入人员：%s", n)
	}
	if a := e.audits; len(a) != 1 || a[0].Action != "admin.import.upload" || a[0].Target != fmt.Sprint("import:", v.ID) || a[0].TargetLabel != "名单.xlsx" ||
		fmt.Sprint(a[0].Detail) != "map[confirm_rows:1 error_rows:1 file_name:名单.xlsx ok_rows:1 user_rows:3]" {
		t.Errorf("日志 = %+v", a)
	}
	path := fmt.Sprint("/import/", v.ID)
	name, rows := e.download(t, root, "GET", path+"/issues", nil, "人员")
	if name != "导入问题清单.xlsx" || !slices.Equal(rows, []string{"姓名|工号|手机号|部门|职务|邮箱|入职日期|办公室|问题|处理",
		"乙|T0009|13900000002|后勤处|厨师||||工号 T0009 已存在（运维组 · 王强）|不导入",
		"丙|N0003|13700000009|食堂|厨师||2026-12-01||手机号 13700000009 与已有人员或文件里的其他行相同；部门“食堂”不存在，可先新建部门|已跳过（需确认）"}) {
		t.Errorf("问题清单 %s\n%s", name, strings.Join(rows, "\n"))
	}
	if _, rows = e.download(t, root, "GET", path+"/issues", nil, "部门"); len(rows) != 2 || !strings.HasPrefix(rows[1], "没有的部门/食堂||上级部门") {
		t.Errorf("部门的问题 = %q", rows)
	}
	if a := e.audits[1]; a.Action != "admin.import.issues_download" || a.Detail["count"] != 3 {
		t.Errorf("日志 = %+v", a)
	}
	e.now = t0.Add(30 * time.Minute)
	var got protocol.AdminImport
	want(t, "过期", e.call(t, root, "GET", path, nil, &got), "200")
	if got.Status != "expired" || len(got.Issues) != 4 {
		t.Errorf("过期后 = %+v", got)
	}
	want(t, "不存在", e.call(t, root, "GET", "/import/99", nil, nil), "404 not_found")
	s, _ = e.download(t, root, "GET", "/import/99/issues", nil, "")
	want(t, "不存在的问题清单", s, "404 not_found")
}

// 验收：500 人的导入文件能出校验报告，错误行指出列和原因。
func TestImport500(t *testing.T) {
	e := newEnv(t)
	var lines []string
	for i := range 500 {
		phone := fmt.Sprintf("139%08d", i)
		if i%100 == 99 {
			phone = "139"
		}
		lines = append(lines, fmt.Sprintf("员工%d|N%04d|%s|信息技术部/运维组|工程师|n%d@example.invalid|2026-12-01", i, i, phone, i))
	}
	start := time.Now()
	s, v := e.upload(t, "500.xlsx", importFile(lines, nil))
	t.Logf("校验 500 行用时 %s", time.Since(start))
	want(t, "上传", s, "201")
	if v.UserRows != 500 || v.OKRows != 495 || v.ErrorRows != 5 || len(v.Issues) != 5 ||
		v.Issues[0] != (protocol.AdminImportIssue{Sheet: "users", Row: 101, Name: "员工99", Column: "手机号", Level: "error", Code: "invalid", Msg: "手机号应为 11 位数字"}) {
		t.Errorf("报告：%d 行，可导入 %d，错误 %d，问题 %+v", v.UserRows, v.OKRows, v.ErrorRows, v.Issues)
	}
}
