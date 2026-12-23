package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// KeepMonthsMin 是操作日志最少保留的月数（《网络安全法》对网络日志的留存要求），设置里也不能低于它。
const KeepMonthsMin = 6

// Prune 删掉 months 个月以前的操作日志，给 imctl audit prune 用，数据库连接要用有删除权限的单独账号。
//
// 先校验整条链，断了就不删，免得毁掉证据；再把被删的最后一条记进 anchors.log，之后的校验从它接上；最后才删。
// 中途断开时重新执行会接着删。最新一条总是留着，新日志才接得上。返回删除的条数。
func (c *Chain) Prune(ctx context.Context, months int, osUser, host string, progress func(pct int)) (int64, error) {
	if months < KeepMonthsMin {
		return 0, fmt.Errorf("操作日志至少保留 %d 个月，当前要求只留 %d 个月", KeepMonthsMin, months)
	}
	before := monthsAgo(c.now(), months)
	res, err := c.Verify(ctx, progress)
	if err != nil {
		return 0, fmt.Errorf("清理前校验哈希链：%w", err)
	}
	if res.Reason != "" {
		c.report(ctx, res)
		return 0, errors.New("哈希链断裂，没有清理：" + res.Msg())
	}
	first, err := c.q.FirstAuditLogSince(ctx, before)
	if errors.Is(err, sql.ErrNoRows) {
		first = res.latest.ID
	} else if err != nil {
		return 0, err
	}
	all, err := c.anchors.load()
	if err != nil {
		return 0, err
	}
	pruned, _ := split(all)
	to := first - 1
	if to > pruned.LogID {
		rows, err := c.q.AuditLogBatch(ctx, db.AuditLogBatchParams{AfterID: to - 1, ToID: to, Limit: 1})
		if err != nil {
			return 0, err
		} else if len(rows) == 0 {
			return 0, fmt.Errorf("第 %d 条日志不在了", to)
		}
		if err := c.anchors.add(anchor{At: c.now(), LogID: to, Hash: rows[0].Hash, Pruned: true}); err != nil {
			return 0, err
		}
	} else {
		to = pruned.LogID // 没有新到期的；上次没删完的接着删
	}
	var total int64
	for {
		n, err := c.q.DeleteAuditLogsTo(ctx, to)
		total += n
		if err != nil {
			return total, fmt.Errorf("删除过期的操作日志：%w", err)
		}
		if n == 0 {
			break
		}
	}
	if total > 0 {
		c.audit.Record(ctx, auth.AuditEntry{Action: "ops.audit_prune", Role: protocol.AuditActorOps,
			Summary: fmt.Sprintf("清理 %s 以前的操作日志 %d 条", before.Format(time.DateOnly), total),
			Detail: map[string]any{"host": host, "os_user": osUser, "ok": true,
				"detail": map[string]any{"to_id": to, "deleted": total, "before": before}}})
	}
	return total, nil
}

// monthsAgo 是 t 往前 n 个月；那个月没有这一天时取月末，只会多留、不会少留。
func monthsAgo(t time.Time, n int) time.Time {
	out := t.AddDate(0, -n, 0)
	if out.Day() != t.Day() {
		out = out.AddDate(0, 0, -out.Day())
	}
	return out
}
