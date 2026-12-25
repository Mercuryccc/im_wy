package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// 导入完成之后：通知在线终端、补记操作日志，初始密码清单下载一次。

const (
	importStuck = 2 * time.Hour
	importPoll  = time.Second // 有导入正在写入时多久查一次
	importIdle  = time.Minute
)

// RunImports 在 im-server 里一直运行到 ctx 结束：导入完成后通知在线终端、补记操作日志；到期的初始密码清单清空；
// 一直没有写完的（例如任务进了死信）标为失败，免得挡住后面的导入。
func (s *Service) RunImports(ctx context.Context) {
	for {
		busy, err := s.finishImports(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "检查导入进度失败", "err", err)
		}
		wait := importIdle
		if busy {
			wait = importPoll
		}
		select {
		case <-ctx.Done():
			return
		case <-s.importWake:
		case <-time.After(wait):
		}
	}
}

// finishImports 做一轮检查，返回还有没有正在写入的导入。
func (s *Service) finishImports(ctx context.Context) (busy bool, err error) {
	now := s.now()
	if err := errors.Join(s.q.ClearExpiredImportPasswords(ctx, nullTime(now)),
		s.q.FailStuckImports(ctx, db.FailStuckImportsParams{Error: "等待写入的时间太长，已作废，请重新上传", ConfirmedAt: nullTime(now.Add(-importStuck))})); err != nil {
		return false, err
	}
	// 先看有没有正在写的，再找写完的：反过来的话，恰好在两次查询之间写完的两边都看不到，要等 importIdle 才通知
	if _, err = s.q.GetRunningImport(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	busy = err == nil
	list, err := s.q.ListFinishedImports(ctx)
	if err != nil {
		return false, err
	}
	for _, r := range list {
		e := entry{action: "admin.import.confirm", target: importTarget(r.ID), label: r.FileName, summary: "导入失败：" + r.Error, detail: map[string]any{"error": r.Error}}
		if r.Status == protocol.AdminImportDone {
			var res protocol.AdminImportResult
			if err := json.Unmarshal(r.Result, &res); err != nil {
				return false, err
			}
			e.summary = fmt.Sprintf("导入完成：新建 %d 个部门、%d 人，跳过 %d 行", res.CreatedDepts, res.CreatedUsers, res.SkippedRows)
			e.detail = map[string]any{"created_depts": res.CreatedDepts, "created_users": res.CreatedUsers, "skipped_rows": res.SkippedRows}
			s.notifier.OrgChanged(ctx)
			s.groups.DeptsChanged()
		}
		s.record(ctx, &Actor{UserID: r.ConfirmedBy.Int64, IP: r.ConfirmedIp, sysadmin: true}, e)
		if err := s.q.SetImportLogged(ctx, db.SetImportLoggedParams{LoggedAt: nullTime(now), ID: r.ID}); err != nil {
			return false, err
		}
	}
	return busy, nil
}

func (h *Handler) importPasswords(c *gin.Context, a *Actor) (int, any, error) {
	w, err := h.svc.ImportPasswords(c.Request.Context(), a, pathID(c, "import_id"))
	return http.StatusOK, w, err
}

// ImportPasswords 取出初始密码清单：只能取一次，取出后库里就没有了。
func (s *Service) ImportPasswords(ctx context.Context, a *Actor, id int64) (*workbook, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	r, err := q.LockImportPasswords(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("导入记录不存在")
	}
	if err != nil {
		return nil, err
	}
	if !r.Passwords.Valid || !s.now().Before(r.PasswordsExpireAt.Time) {
		return nil, fail(http.StatusGone, protocol.CodeAdminPasswordsUnavailable, "初始密码清单已下载过或已过期", nil)
	}
	plain, err := s.sealer.Open(passwordsAD(id), []byte(r.Passwords.String))
	if err != nil {
		return nil, err
	}
	rows := [][]string{}
	if err := json.Unmarshal(plain, &rows); err != nil {
		return nil, err
	}
	if err := q.ClearImportPasswords(ctx, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交事务：%w", err)
	}
	s.record(ctx, a, entry{action: "admin.import.passwords_download", target: importTarget(id), label: r.FileName,
		summary: fmt.Sprintf("下载 %d 个新账号的初始密码", len(rows)), detail: map[string]any{"count": len(rows)}})
	return &workbook{fmt.Sprintf("初始密码-%d.xlsx", id), []xlsx.Sheet{{Name: "初始密码", Rows: append([][]string{{"姓名", "工号", "主部门", "初始密码"}}, rows...)}}}, nil
}
