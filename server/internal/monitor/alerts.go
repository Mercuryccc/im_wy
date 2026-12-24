package monitor

import (
	"context"
	"crypto/rand"
	"database/sql"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// alertsKeep 是恢复后的告警保留多久。
const alertsKeep = 180 * 24 * time.Hour

// CleanupAlerts 每天删除过期的告警，由 im-worker 的调度器执行。
func CleanupAlerts(conn *sql.DB) task.Cleanup {
	return func(ctx context.Context, now time.Time) (int64, error) {
		return db.New(conn).DeleteAlertsBefore(ctx, nullTime(now.Add(-alertsKeep)))
	}
}

// check 是对一个对象判断一次的结果。
type check struct {
	kind, subject string
	tone          string // 告警的严重程度；空是正常
	title, detail string
	fire, clear   int // 连续几次不正常才告警、连续几次正常才算恢复；0 按 1 次算
}

// round 是一轮判断。
type round struct {
	checks []check
	skip   map[alertKey]bool // 这一轮没法判断的：已经在告警的保持原样
}

type alertKey struct{ kind, subject string }

// anySubject 在 round.skip 里表示这类告警的全部对象。
const anySubject = "*"

func (r round) skipAll(kind string) { r.skip[alertKey{kind, anySubject}] = true }

func (r round) skipped(k alertKey) bool { return r.skip[k] || r.skip[alertKey{k.kind, anySubject}] }

// track 是一个对象的状态。
type track struct {
	last         check // 最近一次不正常的结果
	bad, ok      int   // 连续几次不正常、连续几次正常
	firing       bool
	id           int64 // 告警表里的行，还没写进去时为 0
	since, seen  time.Time
	resolvedAt   time.Time
	needsClosing bool // 恢复了，还没写进表里
}

// tracker 记着各对象连续几次不正常，决定什么时候开始告警、什么时候恢复。只在一个协程里用。
type tracker struct {
	q      *db.Queries
	loaded bool // 已经从表里读出上次没恢复的
	tracks map[alertKey]*track
}

// step 处理一轮判断，把变化写进告警表。写失败时返回错误，下一轮接着写：MySQL 停着时发生的，恢复后补记。
func (t *tracker) step(ctx context.Context, r round, now time.Time) error {
	if t.tracks == nil {
		t.tracks = map[alertKey]*track{}
	}
	var failed error
	if !t.loaded {
		failed = t.load(ctx)
	}
	checked := map[alertKey]bool{}
	for _, c := range r.checks {
		k := alertKey{c.kind, c.subject}
		if r.skipped(k) {
			continue
		}
		checked[k] = true
		tr := t.tracks[k]
		if tr == nil {
			if c.tone == "" {
				continue
			}
			tr = &track{}
			t.tracks[k] = tr
		}
		tr.update(c, now)
	}
	for k, tr := range t.tracks { // 这一轮没有出现的就是正常了，例如死信都处理了
		if !checked[k] && !r.skipped(k) {
			tr.update(check{fire: tr.last.fire, clear: tr.last.clear}, now)
		}
	}
	if failed != nil { // 不知道表里有没有同一个告警，先不写，免得记成两条
		return failed
	}
	return t.save(ctx)
}

func (tr *track) update(c check, now time.Time) {
	if c.tone == "" {
		tr.bad = 0
		if tr.ok++; tr.firing && !tr.needsClosing && tr.ok >= max(c.clear, 1) {
			tr.needsClosing, tr.resolvedAt = true, now
		}
		return
	}
	if tr.bad++; tr.bad == 1 && !tr.firing {
		tr.since = now
	}
	tr.ok, tr.last, tr.seen = 0, c, now
	if tr.bad >= max(c.fire, 1) {
		tr.firing, tr.needsClosing = true, false // 恢复还没写进表里又不正常的，接着算同一次
	}
}

// load 读出表里没有恢复的告警，im-server 重启后接着算；MySQL 停着时先在内存里算，恢复后再对上。
func (t *tracker) load(ctx context.Context) error {
	rows, err := t.q.FiringAlerts(ctx)
	if err != nil {
		return err
	}
	t.loaded = true
	for _, a := range rows {
		k := alertKey{a.Kind, a.Subject}
		tr := t.tracks[k]
		if tr == nil {
			tr = &track{firing: true, seen: a.LastSeenAt, last: check{kind: a.Kind, subject: a.Subject, tone: a.Tone, title: a.Title, detail: a.Detail}}
			t.tracks[k] = tr
		}
		tr.id, tr.since, tr.firing = a.ID, a.FiredAt, true
	}
	return nil
}

// save 把开始、变化和恢复写进表里，不再需要的记录去掉。
func (t *tracker) save(ctx context.Context) error {
	for k, tr := range t.tracks {
		if !tr.firing {
			if tr.bad == 0 {
				delete(t.tracks, k)
			}
			continue
		}
		status, resolved := protocol.MonitorAlertFiring, sql.NullTime{}
		if tr.needsClosing {
			status, resolved = protocol.MonitorAlertResolved, nullTime(tr.resolvedAt.UTC())
		}
		c := tr.last
		var err error
		if tr.id == 0 {
			tr.id, err = t.q.InsertAlert(ctx, db.InsertAlertParams{Kind: k.kind, Subject: k.subject, Tone: c.tone, Title: c.title, Detail: c.detail, Nonce: rand.Text(),
				Status: status, FiredAt: tr.since.UTC(), LastSeenAt: tr.seen.UTC(), ResolvedAt: resolved})
		} else {
			err = t.q.UpdateAlert(ctx, db.UpdateAlertParams{Tone: c.tone, Title: c.title, Detail: c.detail, Status: status, LastSeenAt: tr.seen.UTC(), ResolvedAt: resolved, ID: tr.id})
		}
		if err != nil {
			t.loaded = false // 可能其实写进去了，只是没等到结果：下一轮先从表里重新读，免得同一个告警写成两行
			return err
		}
		if tr.needsClosing {
			delete(t.tracks, k)
		}
	}
	return nil
}
