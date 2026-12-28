package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// Excel 导入人员和部门（docs/api/http/admin.md「Excel 导入」）：上传时在请求里校验（import_check.go），
// 确认后由 im-worker 写入（import_run.go）。

const (
	sheetUsers = "人员"
	sheetDepts = "部门"
	// 以它开头的行是模板里的示例，不导入。
	examplePrefix = "示例"
	// 「人员」表的最后一列，后来加的：以前下载的模板没有它，照样能导入。
	officeColumn = "办公室"

	importFileMax = 10 << 20
	importTTL     = 30 * time.Minute // 校验结果、初始密码清单的有效期
)

// 两个工作表的表头。
var (
	userColumns = []string{"姓名", "工号", "手机号", "部门", "职务", "邮箱", "入职日期", officeColumn}
	deptColumns = []string{"部门路径", "部门编号"}
)

func (h *Handler) importTemplate(*gin.Context, *Actor) (int, any, error) {
	return http.StatusOK, &workbook{"人员导入模板.xlsx", []xlsx.Sheet{
		{Name: sheetUsers, Dates: []int{6}, Rows: [][]string{userColumns,
			{examplePrefix + "：张三", "IT0100", "13800000100", "信息技术部/运维组、综合办公室", "运维工程师", "zhangsan@example.com", "2026-12-01", "三楼 306"}}},
		{Name: sheetDepts, Rows: [][]string{deptColumns, {examplePrefix + "：信息技术部/运维组", "D-010201"}}},
	}}, nil
}

func importTarget(id int64) string { return "import:" + strconv.FormatInt(id, 10) }

func (h *Handler) uploadImport(c *gin.Context, a *Actor) (int, any, error) {
	httpapi.BodyWithin(httpapi.UploadTimeout)(c)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, importFileMax+1<<20) // 表单里除文件外的部分不到 1 MB
	fh, err := c.FormFile("file")
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return 0, nil, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "文件超过 10 MB", nil)
	case err != nil:
		return 0, nil, invalid("file", "required")
	case fh.Size > importFileMax:
		return 0, nil, badFile("too_large", "文件超过 10 MB")
	case !strings.HasSuffix(strings.ToLower(fh.Filename), ".xlsx"):
		return 0, nil, readError(xlsx.ErrFormat)
	}
	f, err := fh.Open()
	if err != nil {
		return 0, nil, err
	}
	raw, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return 0, nil, err
	}
	v, err := h.svc.CheckImport(c.Request.Context(), a, fh.Filename, raw)
	return http.StatusCreated, v, err
}

// CheckImport 校验上传的文件并存下结果，不写入任何人员和部门。
func (s *Service) CheckImport(ctx context.Context, a *Actor, name string, raw []byte) (*protocol.AdminImport, error) {
	d, err := parseImport(raw)
	if err != nil {
		return nil, err
	}
	p, err := d.check(ctx, s.q, a.snap)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	issues, err := json.Marshal(p.issues)
	if err != nil {
		return nil, err
	}
	if r := []rune(name); len(r) > 255 {
		name = string(r[:255])
	}
	now := s.now()
	row := db.InsertImportParams{FileName: name, FileSize: int64(len(raw)), DeptRows: int32(len(d.Depts)), NewDepts: int32(len(p.depts)), //nolint:gosec // 行数不超过 importMaxRows
		UserRows: int32(len(d.Users)), OkRows: int32(len(p.users)), ErrorRows: int32(p.errorRows), //nolint:gosec // 同上
		ConfirmRows: int32(len(d.Users) - len(p.users) - p.errorRows), Data: data, Issues: issues, //nolint:gosec // 同上
		CreatedBy: a.UserID, CreatedAt: now, ExpiresAt: now.Add(importTTL)}
	id, err := s.q.InsertImport(ctx, row)
	if err != nil {
		return nil, err
	}
	s.record(ctx, a, entry{action: "admin.import.upload", target: importTarget(id), label: name,
		summary: fmt.Sprintf("上传导入文件 %s：%d 行可导入，%d 行有错误，%d 行需确认", name, row.OkRows, row.ErrorRows, row.ConfirmRows),
		detail:  map[string]any{"file_name": name, "user_rows": row.UserRows, "ok_rows": row.OkRows, "error_rows": row.ErrorRows, "confirm_rows": row.ConfirmRows}})
	return s.importView(ctx, s.q, id)
}

func (h *Handler) getImport(c *gin.Context, _ *Actor) (int, any, error) {
	v, err := h.svc.importView(c.Request.Context(), h.svc.q, pathID(c, "import_id"))
	return http.StatusOK, v, err
}

// importView 是导入对象；校验后 30 分钟没有确认的算 expired。
func (s *Service) importView(ctx context.Context, q *db.Queries, id int64) (*protocol.AdminImport, error) {
	r, err := q.GetImport(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("导入记录不存在")
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	v := &protocol.AdminImport{ID: r.ID, FileName: r.FileName, FileSize: r.FileSize, Status: r.Status, DeptRows: int(r.DeptRows), NewDepts: int(r.NewDepts),
		UserRows: int(r.UserRows), OKRows: int(r.OkRows), ErrorRows: int(r.ErrorRows), ConfirmRows: int(r.ConfirmRows), Error: r.Error,
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt}
	if v.Status == protocol.AdminImportChecked && !now.Before(v.ExpiresAt) {
		v.Status = protocol.AdminImportExpired
	}
	if err := errors.Join(json.Unmarshal(r.Issues, &v.Issues), json.Unmarshal(r.Result, &v.Result)); err != nil {
		return nil, fmt.Errorf("导入 %d 的记录格式不对：%w", id, err)
	}
	if v.Result != nil {
		v.Result.PasswordsExpireAt = timePtr(r.PasswordsExpireAt)
		v.Result.PasswordsAvailable = r.HasPasswords && now.Before(r.PasswordsExpireAt.Time)
	}
	return v, nil
}

func (s *Service) importData(ctx context.Context, q *db.Queries, id int64) (*importData, error) {
	raw, err := q.GetImportData(ctx, id)
	if err != nil {
		return nil, err
	}
	d := &importData{}
	return d, json.Unmarshal(raw, d)
}

func (h *Handler) importIssues(c *gin.Context, a *Actor) (int, any, error) {
	w, err := h.svc.ImportIssues(c.Request.Context(), a, pathID(c, "import_id"))
	return http.StatusOK, w, err
}

// ImportIssues 是问题清单：有问题的原始行（写入以后，包括写入时才跳过的），末尾加“问题”“处理”两列。「部门」表有问题时才有第二个工作表。
func (s *Service) ImportIssues(ctx context.Context, a *Actor, id int64) (*workbook, error) {
	v, err := s.importView(ctx, s.q, id)
	if err != nil {
		return nil, err
	}
	d, err := s.importData(ctx, s.q, id)
	if err != nil {
		return nil, err
	}
	type rowOf struct {
		sheet string
		row   int
	}
	issues := map[rowOf][]protocol.AdminImportIssue{}
	all := v.Issues
	if v.Result != nil {
		all = append(all, v.Result.LateIssues...)
	}
	for _, i := range all {
		issues[rowOf{i.Sheet, i.Row}] = append(issues[rowOf{i.Sheet, i.Row}], i)
	}
	count := 0
	sheet := func(kind string, header []string, rows []xlsx.Row) [][]string {
		out := [][]string{append(slices.Clone(header), "问题", "处理")}
		for _, r := range rows {
			var msgs []string
			action := "已跳过（需确认）"
			for _, i := range issues[rowOf{kind, r.N}] {
				msgs = append(msgs, i.Msg)
				if i.Level == protocol.AdminIssueError {
					action = "不导入"
				}
			}
			if len(msgs) == 0 {
				continue
			}
			line := make([]string, len(header), len(header)+2)
			copy(line, r.Cells)
			if unreadable(r, 1) != "" { // 第 2 列是工号或部门编号，写成读到的数值再上传就通过了
				line[1] = refillMark
			}
			if unreadableOffice(r) != "" {
				line[officeCol] = refillMark
			}
			out = append(out, append(line, strings.Join(msgs, "；"), action))
			count++
		}
		return out
	}
	w := &workbook{"导入问题清单.xlsx", []xlsx.Sheet{{Name: sheetUsers, Dates: []int{6}, Rows: sheet(protocol.AdminSheetUsers, userColumns, d.Users)}}}
	if rows := sheet(protocol.AdminSheetDepts, deptColumns, d.Depts); len(rows) > 1 {
		w.sheets = append(w.sheets, xlsx.Sheet{Name: sheetDepts, Rows: rows})
	}
	s.record(ctx, a, entry{action: "admin.import.issues_download", target: importTarget(id), label: v.FileName, summary: "下载导入问题清单",
		detail: map[string]any{"count": count}})
	return w, nil
}
