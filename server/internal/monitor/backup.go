package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 备份记录和运维事件（docs/api/http/monitor.md「备份」「运维接口」）：都由服务器上的 imctl 上报，后台只读，网页上不能执行。

const (
	backupPage    = 20
	backupPageMax = 100
	logLines      = 100
	logBytes      = 60_000 // log_tail 是 TEXT，最多 65535 字节
	clockSkew     = time.Minute
	eventDetail   = 4096 // 运维事件的补充说明，JSON 的字节数
)

// BackupCommands 是备份页上的命令提示，只读展示。
var BackupCommands = []protocol.MonitorCommandHint{
	{Label: "立即备份", Command: "imctl backup"},
	{Label: "从备份恢复", Command: "imctl restore <snapshot_id>", Note: "会丢失快照之后的数据，先看恢复说明"},
	{Label: "升级", Command: "imctl upgrade <离线包>", Note: "升级前自动完整备份"},
	{Label: "回滚到上一版本", Command: "imctl rollback"},
}

// RestoreGuide 是备份页上的恢复说明（Markdown）。
const RestoreGuide = `## 从备份恢复

恢复只能在主节点上用 imctl 执行，网页上不能恢复。

1. 在备份记录里选定要恢复的那次成功备份，记下它的快照 ID（snapshot_id）。
2. 登录主节点，执行 ` + "`imctl restore <snapshot_id>`" + `，按提示输入恢复密钥；没有恢复密钥无法恢复。
3. 恢复前 imctl 会自动对当前数据做一次“恢复前”备份，恢复出了问题可以用它回到恢复前的状态。
4. 恢复完成后执行 ` + "`imctl search reindex`" + ` 重建搜索索引；重建期间搜索可能不全。

注意：恢复会丢失快照之后的全部数据（消息、文件、设置和操作日志），快照之后的备份记录也会消失，由 imctl 补登本次恢复和恢复前备份的记录。`

var backupKinds = map[string]string{protocol.MonitorBackupScheduled: "每日自动备份", protocol.MonitorBackupManual: "手动备份",
	protocol.MonitorBackupPreUpgrade: "升级前备份", protocol.MonitorBackupPreRestore: "恢复前备份"}

// backupStatus 是备份的几种状态，结束了的为 true。
var backupStatus = map[string]bool{protocol.MonitorBackupRunning: false, protocol.MonitorBackupSucceeded: true, protocol.MonitorBackupFailed: true}

func notFound(msg string) *Error {
	return &Error{Status: http.StatusNotFound, Body: protocol.Error{Code: protocol.CodeNotFound, Msg: msg}}
}

func backupView(b db.Backup) *protocol.MonitorBackup {
	return &protocol.MonitorBackup{ID: b.ID, Kind: b.Kind, Status: b.Status, Host: b.Host, CreatedAt: b.CreatedAt, StartedAt: b.StartedAt, FinishedAt: timePtr(b.FinishedAt),
		Progress: int(b.Progress), Phase: b.Phase, SnapshotID: b.SnapshotID, AddedBytes: b.AddedBytes, TotalBytes: b.TotalBytes, Verified: b.Verified, Error: b.Error, LogTail: b.LogTail}
}

// StartBackup 登记一次开始的备份。没等到响应再登记一次的，返回原来那条。
func (s *Service) StartBackup(ctx context.Context, r protocol.MonitorBackupStartRequest) (*protocol.MonitorBackup, error) {
	now, c := s.Now().UTC(), checker{}
	at := now
	if r.StartedAt != nil {
		at = r.StartedAt.UTC()
	}
	at = at.Truncate(time.Millisecond)
	c.ok("kind", backupKinds[r.Kind] != "")
	c.text("host", r.Host, 1, 64)
	c.ok("started_at", at.Year() >= 2000 && !at.After(now.Add(clockSkew)))
	if c.err != nil {
		return nil, c.err
	}
	var b db.Backup
	var lost []db.Backup
	err := s.inTx(ctx, func(q *db.Queries) error {
		id, err := q.InsertBackup(ctx, db.InsertBackupParams{Kind: r.Kind, Host: r.Host, CreatedAt: now, StartedAt: at})
		if err != nil {
			return err
		}
		// 更早的还写着“进行中”：两次备份不会同时做，是 imctl 被打断了，没有来得及回写
		if lost, err = q.LockRunningBackupsBefore(ctx, at); err != nil {
			return err
		}
		for i := range lost {
			lost[i].Status, lost[i].Error, lost[i].FinishedAt = protocol.MonitorBackupFailed, "没有收到结果，可能中途被打断", nullTime(now)
			if err := saveBackup(ctx, q, lost[i]); err != nil {
				return err
			}
		}
		b, err = q.GetBackup(ctx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, l := range lost {
		s.recordBackup(ctx, l)
	}
	return backupView(b), nil
}

// UpdateBackup 回写进度和结果，只改出现的字段；已经结束的不能再改。
func (s *Service) UpdateBackup(ctx context.Context, id int64, r protocol.MonitorBackupReport) (*protocol.MonitorBackup, error) {
	now, c := s.Now().UTC(), checker{}
	var b db.Backup
	err := s.inTx(ctx, func(q *db.Queries) (err error) {
		if b, err = q.LockBackup(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return notFound("备份记录不存在")
		} else if err != nil {
			return err
		}
		if b.Status != protocol.MonitorBackupRunning {
			return &Error{Status: http.StatusConflict, Body: protocol.Error{Code: protocol.CodeConflict, Msg: "这次备份已经结束"}}
		}
		progress := int(b.Progress)
		set(&b.Status, r.Status)
		set(&progress, r.Progress)
		set(&b.Phase, r.Phase)
		set(&b.SnapshotID, r.SnapshotID)
		set(&b.AddedBytes, r.AddedBytes)
		set(&b.TotalBytes, r.TotalBytes)
		set(&b.Verified, r.Verified)
		if r.Error != nil {
			b.Error = cut500(*r.Error)
		}
		if r.LogTail != nil {
			b.LogTail = tail(*r.LogTail)
		}
		ended, known := backupStatus[b.Status]
		c.ok("status", known)
		c.ok("progress", progress >= 0 && progress <= 100)
		c.text("phase", b.Phase, 0, 64)
		c.text("snapshot_id", b.SnapshotID, 0, 64)
		c.ok("added_bytes", b.AddedBytes >= 0)
		c.ok("total_bytes", b.TotalBytes >= 0)
		if ended {
			at := now
			set(&at, r.FinishedAt)
			c.ok("finished_at", !at.Before(b.StartedAt) && !at.After(now.Add(clockSkew)))
			b.FinishedAt = nullTime(at.UTC().Truncate(time.Millisecond))
		}
		if b.Status == protocol.MonitorBackupSucceeded {
			progress, b.Error = 100, ""
		}
		if c.err != nil {
			return c.err
		}
		b.Progress = int32(progress) //nolint:gosec // 0–100
		return saveBackup(ctx, q, b)
	})
	if err != nil {
		return nil, err
	}
	if b.FinishedAt.Valid {
		s.recordBackup(ctx, b)
	}
	return backupView(b), nil
}

// set 在 v 不为空时把它赋给 to。
func set[T any](to, v *T) {
	if v != nil {
		*to = *v
	}
}

func cut500(v string) string {
	r := []rune(strings.TrimSpace(v))
	return string(r[:min(len(r), 500)])
}

// tail 留下日志的最后 100 行，再多也不超过 logBytes。
func tail(v string) string {
	lines := strings.Split(strings.TrimRight(v, "\r\n"), "\n")
	v = strings.Join(lines[max(len(lines)-logLines, 0):], "\n")
	return strings.ToValidUTF8(v[max(len(v)-logBytes, 0):], "")
}

// saveBackup 写回一条记录；已经结束的记进最近事件。
func saveBackup(ctx context.Context, q *db.Queries, b db.Backup) error {
	err := q.SaveBackup(ctx, db.SaveBackupParams{Status: b.Status, FinishedAt: b.FinishedAt, Progress: b.Progress, Phase: b.Phase, SnapshotID: b.SnapshotID,
		AddedBytes: b.AddedBytes, TotalBytes: b.TotalBytes, Verified: b.Verified, Error: b.Error, LogTail: b.LogTail, ID: b.ID})
	if err != nil || !b.FinishedAt.Valid {
		return err
	}
	tone, title, detail := protocol.ToneOK, backupTitle(b), "新增 "+sizeText(b.AddedBytes)
	switch {
	case b.Status == protocol.MonitorBackupFailed:
		tone, detail = protocol.ToneBad, b.Error
	case b.Verified:
		detail += "，已校验"
	default:
		tone, detail = protocol.ToneWarn, detail+"，没有校验"
	}
	_, err = q.InsertMonitorEvent(ctx, db.InsertMonitorEventParams{At: b.FinishedAt.Time, Source: protocol.MonitorEventBackup, Tone: tone, Title: title, Detail: detail,
		Ref: sql.NullString{String: fmt.Sprintf("backup:%d", b.ID), Valid: true}})
	return err
}

func backupTitle(b db.Backup) string {
	if b.Status == protocol.MonitorBackupFailed {
		return backupKinds[b.Kind] + "失败"
	}
	return backupKinds[b.Kind] + "完成"
}

// recordBackup 给结束了的备份写操作日志。
func (s *Service) recordBackup(ctx context.Context, b db.Backup) {
	s.Auditor.Record(ctx, auth.AuditEntry{Action: "ops.backup", Role: protocol.AuditActorOps, Target: fmt.Sprintf("backup:%d", b.ID), Summary: backupTitle(b),
		Detail: map[string]any{"kind": b.Kind, "status": b.Status, "host": b.Host, "snapshot_id": b.SnapshotID, "added_bytes": b.AddedBytes, "error": b.Error}})
}

func sizeText(n int64) string {
	v, unit := float64(n), "B"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if v < 1024 {
			break
		}
		v, unit = v/1024, u
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " " + unit
}

// Backups 是备份记录，按开始时间从新到旧。
func (s *Service) Backups(ctx context.Context, r protocol.MonitorBackupListRequest) (*protocol.MonitorBackupListResponse, error) {
	if r.Limit == 0 {
		r.Limit = backupPage
	}
	from, limit, err := window(r.Cursor, r.Limit)
	if err != nil {
		return nil, err
	} else if limit > backupPageMax {
		return nil, invalid("limit", "out_of_range")
	}
	rows, err := s.q.PageBackups(ctx, db.PageBackupsParams{CursorAt: from.time(), CursorID: from.ID, Limit: int32(limit) + 1}) //nolint:gosec // 不超过 backupPageMax
	if err != nil {
		return nil, err
	}
	rows, next := cut(rows, limit, func(b db.PageBackupsRow) position { return after(b.StartedAt, b.ID) })
	out := &protocol.MonitorBackupListResponse{Items: make([]protocol.MonitorBackup, 0, len(rows)), NextCursor: next, RestoreGuide: RestoreGuide, Commands: BackupCommands}
	for _, b := range rows {
		out.Items = append(out.Items, *backupView(db.Backup(b)))
	}
	cluster, err := s.loadCluster(ctx)
	if err != nil || cluster == nil {
		return out, err
	}
	out.Policy = &cluster.report.Backup
	for _, hm := range out.Policy.Times {
		if at, ok := task.NextRun(task.Job{At: hm}, s.Now()); ok && (out.NextRunAt == nil || at.Before(*out.NextRunAt)) {
			at = at.UTC()
			out.NextRunAt = &at
		}
	}
	return out, nil
}

// Backup 是一条备份记录，带日志。
func (s *Service) Backup(ctx context.Context, id int64) (*protocol.MonitorBackup, error) {
	b, err := s.q.GetBackup(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("备份记录不存在")
	} else if err != nil {
		return nil, err
	}
	return backupView(b), nil
}

// lastBackup 把最近一次已结束的备份填进概览。
func (s *Service) lastBackup(ctx context.Context, v *protocol.MonitorOverview) error {
	b, err := s.q.LastBackup(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	b.LogTail = ""
	v.LastBackup = backupView(b)
	return nil
}

// opsSources 是各种运维事件归在最近事件的哪一类。
var opsSources = map[string]string{protocol.MonitorOpsUnlock: protocol.MonitorEventCluster, protocol.MonitorOpsJoin: protocol.MonitorEventCluster,
	protocol.MonitorOpsLeave: protocol.MonitorEventCluster, protocol.MonitorOpsSwitchover: protocol.MonitorEventCluster, protocol.MonitorOpsFailover: protocol.MonitorEventCluster,
	protocol.MonitorOpsFencing: protocol.MonitorEventCluster, protocol.MonitorOpsUpgrade: protocol.MonitorEventOps, protocol.MonitorOpsRollback: protocol.MonitorEventOps,
	protocol.MonitorOpsRestore: protocol.MonitorEventOps, protocol.MonitorOpsAuditPrune: protocol.MonitorEventOps}

// OpsEvent 记下 imctl 做过的一次运维操作：写最近事件和操作日志。补发时重复的（类型、主机、时间都相同）只记一次。
func (s *Service) OpsEvent(ctx context.Context, e protocol.MonitorOpsEvent) error {
	detail, err := json.Marshal(e.Detail)
	c, source := checker{}, opsSources[e.Kind]
	c.ok("kind", source != "")
	c.text("host", e.Host, 1, 64)
	c.text("os_user", e.OSUser, 0, 64)
	c.ok("at", e.At.Year() >= 2000 && !e.At.After(s.Now().Add(clockSkew)))
	c.text("summary", e.Summary, 1, 180)
	c.ok("detail", err == nil && len(detail) <= eventDetail)
	if c.err != nil {
		return c.err
	}
	at := e.At.UTC().Truncate(time.Millisecond)
	tone, title, where := protocol.ToneOK, e.Summary, "在 "+e.Host+" 上"
	switch {
	case !e.OK:
		tone, title = protocol.ToneBad, title+"（失败）"
	case e.Kind == protocol.MonitorOpsFailover, e.Kind == protocol.MonitorOpsFencing: // 成功了也说明刚出过故障
		tone = protocol.ToneWarn
	}
	if e.OSUser != "" {
		where += "执行（系统账号 " + e.OSUser + "）"
	} else {
		where += "自动执行"
	}
	n, err := s.q.InsertMonitorEvent(ctx, db.InsertMonitorEventParams{At: at, Source: source, Tone: tone, Title: title, Detail: where,
		Ref: sql.NullString{String: fmt.Sprintf("ops:%s:%s:%d", e.Kind, e.Host, at.UnixMilli()), Valid: true}})
	if err != nil || n == 0 || e.Kind == protocol.MonitorOpsAuditPrune { // 清理操作日志的那条由 imctl 自己写过了
		return err
	}
	s.Auditor.Record(ctx, auth.AuditEntry{Action: "ops." + e.Kind, Role: protocol.AuditActorOps, Summary: title,
		Detail: map[string]any{"host": e.Host, "os_user": e.OSUser, "ok": e.OK, "at": at, "detail": e.Detail}})
	return nil
}
