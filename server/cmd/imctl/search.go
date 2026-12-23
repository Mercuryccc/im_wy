package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/config"
	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
	"im/server/internal/search"
	"im/server/internal/task"
)

// searchCmd 是 imctl search <子命令>，目前只有 reindex：触发全量重建搜索索引，并显示进度直到完成。
// 重建在 im-worker 里做，这里中途退出（Ctrl+C）不影响它；正在重建时再执行一次，是接着看那一次的进度。
func searchCmd(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] != "reindex" {
		return errors.New("用法：imctl search reindex")
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	if cfg.MySQLDSN == "" {
		return errors.New("没有设置 IM_MYSQL_DSN（MySQL 地址）")
	}
	conn, err := mysql.Open(ctx, cfg.MySQLDSN)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return reindex(ctx, conn, audit.New(conn, nil), os.Stdout, 2*time.Second)
}

// reindex 发起重建时写一条操作日志，记下是谁执行的；结果由 im-worker 另写一条，两条的 run_id 相同。
func reindex(ctx context.Context, conn *sql.DB, log auth.Auditor, out io.Writer, every time.Duration) error {
	q := db.New(conn)
	id, err := q.RunningJob(ctx, protocol.MonitorJobSearchReindex)
	switch {
	case err == nil:
		_, _ = fmt.Fprintf(out, "已经在重建（运行记录 %d），下面是它的进度\n", id)
	case !errors.Is(err, sql.ErrNoRows):
		return err
	default:
		reg := task.NewRegistry()
		search.NewIndexer(conn, nil, nil, nil, nil).RegisterTasks(reg) // 只用来登记任务，不在这里执行
		if id, err = task.TriggerJob(ctx, conn, reg, protocol.MonitorJobSearchReindex, protocol.MonitorTriggerImctl, 0, time.Now()); err != nil {
			return err
		}
		osUser, host := whoami()
		log.Record(ctx, auth.AuditEntry{Action: "search.reindex.run", Role: protocol.AuditActorOps, Summary: "发起重建搜索索引",
			Detail: map[string]any{"run_id": id, "os_user": osUser, "host": host}})
		_, _ = fmt.Fprintf(out, "已开始重建搜索索引（运行记录 %d）；期间搜索照常可用，按 Ctrl+C 只是不再显示进度\n", id)
	}
	last := int32(-1)
	for {
		r, err := q.GetJobRun(ctx, id)
		if err != nil {
			return err
		}
		switch r.Status {
		case protocol.MonitorRunRunning:
			if p := r.Progress.Int32; r.Progress.Valid && p != last {
				last = p
				_, _ = fmt.Fprintf(out, "%d%%\n", p)
			}
		case protocol.MonitorRunFailed:
			return errors.New("重建失败，搜索仍用旧索引：" + r.Error)
		default:
			_, _ = fmt.Fprintf(out, "完成：%s，用时 %s\n", r.Summary, r.FinishedAt.Time.Sub(r.StartedAt).Round(time.Second))
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}
