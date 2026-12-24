package sso

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// jobSessions 是清理任务的 kind。
const jobSessions = "sso_sessions"

// keepExpired 是会话到期后记录再留多久：退出通知失败后，重发还要用到里面的票据。
const keepExpired = 7 * 24 * time.Hour

// Cleaner 每天删除过期的单点登录会话，在 im-worker 里运行。它们早就不能用了，删除只为腾出地方，不发退出通知。
type Cleaner struct {
	q     *db.Queries
	audit auth.Auditor
	now   func() time.Time
}

// NewCleaner 返回 Cleaner。
func NewCleaner(conn *sql.DB, log auth.Auditor) *Cleaner {
	return &Cleaner{q: db.New(conn), audit: log, now: time.Now}
}

// RegisterTasks 登记定时任务。
func (c *Cleaner) RegisterTasks(reg *task.Registry) {
	reg.AddJob(task.Job{Kind: jobSessions, Label: "清理过期的单点登录会话", At: "05:00", Run: c.run})
}

func (c *Cleaner) run(ctx context.Context, _ *task.JobRun) (task.Result, error) {
	var total int64
	before := c.now().UTC().Add(-keepExpired)
	for {
		n, err := c.q.DeleteExpiredSSOSessions(ctx, before)
		total += n
		if err != nil {
			return task.Result{}, err
		}
		if n == 0 {
			break
		}
	}
	summary := fmt.Sprintf("清理过期的单点登录会话 %d 个", total)
	if total > 0 {
		c.audit.Record(ctx, auth.AuditEntry{Action: "sso.session.cleanup", Role: protocol.AuditActorSystem, Summary: summary, Detail: map[string]any{"sessions_deleted": total}})
	}
	return task.Result{Summary: summary, Stats: map[string]any{"sessions_deleted": total}}, nil
}
