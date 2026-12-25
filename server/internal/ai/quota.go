package ai

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 调用记录和每人每天的额度（docs/api/http/ai.md「额度」）。

// zone 是额度清零用的时区：单位在同一时区，北京时间 0 点清零。
var zone = time.FixedZone("UTC+8", 8*3600)

// quotaTTL 是 Redis 里计数的过期时间。过期后按调用记录重算，偶尔少加的一次因此不会一直错下去。
const quotaTTL = 10 * time.Minute

// 调用记录的结果；featureTest 是后台测试连接，不算进额度。
const (
	usageOK      = "ok"
	usageStopped = "stopped"
	usageError   = "error"
	usageBlocked = "blocked"
	featureTest  = "test"
)

// Counter 是放在 Redis 里的计数，由 kv.Client 实现。
type Counter interface {
	Get(ctx context.Context, key string) (value string, ok bool, err error)
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	AddExisting(ctx context.Context, key string, delta int64) error
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.In(zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, zone).UTC()
}

func dayKey(what string, uid int64, day time.Time) string {
	return fmt.Sprintf("ai_%s:%d:%s", what, uid, day.In(zone).Format("20060102"))
}

// quota 是 uid 今天的额度。
func (s *Service) quota(ctx context.Context, uid, limit int64) (protocol.AIQuota, error) {
	day := dayStart(s.now())
	v := protocol.AIQuota{DailyLimit: limit, ResetsAt: day.Add(24 * time.Hour)}
	used, err := s.usedSince(ctx, uid, day)
	if v.Used, v.UsedPct = used, 100; used < limit {
		v.UsedPct = int(used * 100 / limit)
	}
	return v, err
}

// usedSince 是 uid 在 day 这一天用掉的 token：先看 Redis，没有或连不上时从调用记录算。
func (s *Service) usedSince(ctx context.Context, uid int64, day time.Time) (int64, error) {
	key := dayKey("tokens", uid, day)
	raw, ok, err := s.KV.Get(ctx, key)
	if err != nil {
		s.Log.WarnContext(ctx, "读不到 AI 额度的计数，从调用记录算", "err", err)
	} else if n, err := strconv.ParseInt(raw, 10, 64); ok && err == nil {
		return n, nil
	}
	n, err := s.q.AITokensSince(ctx, db.AITokensSinceParams{UserID: uid, Since: day})
	if err != nil {
		return 0, err
	}
	_, _ = s.KV.SetNX(ctx, key, strconv.FormatInt(n, 10), quotaTTL) // 没存上时下次再算
	return n, nil
}

// noteHit 查今天的额度，已经用完时记一次触达上限，每人每天一次。每次调用完都查：用完以后界面就不让再问了，等到被拒绝才记会漏掉大多数人。
func (s *Service) noteHit(ctx context.Context, uid, limit int64, feature string) (protocol.AIQuota, error) {
	v, err := s.quota(ctx, uid, limit)
	if err != nil || v.Used < limit {
		return v, err
	}
	if first, err := s.KV.SetNX(ctx, dayKey("quota_hit", uid, dayStart(s.now())), "1", 24*time.Hour); first || err != nil {
		s.record(ctx, usage{uid: uid, feature: feature, status: usageBlocked, quotaHit: true})
	}
	return v, nil
}

// checkQuota 在今天的额度用完时返回 ai_quota_exceeded。
func (s *Service) checkQuota(ctx context.Context, uid, limit int64, feature string) error {
	v, err := s.noteHit(ctx, uid, limit, feature)
	if err != nil || v.Used < limit {
		return err
	}
	return fail(http.StatusTooManyRequests, protocol.CodeAIQuotaExceeded, reasonMsg[protocol.AIReasonQuotaExceeded],
		map[string]any{"daily_limit": limit, "used": v.Used, "resets_at": v.ResetsAt})
}

// reasonMsg 是用不了 AI 时给用户看的提示。
var reasonMsg = map[string]string{
	protocol.AIReasonNotConfigured: "AI 助手暂不可用：单位还没有配置可用的模型，请联系管理员。",
	protocol.AIReasonNotAllowed:    "AI 助手暂不可用：这项功能还没有对你所在的部门开放。",
	protocol.AIReasonProviderDown:  "AI 服务暂时不可用，请稍后再试；聊天不受影响。",
	protocol.AIReasonQuotaExceeded: "今天的 AI 额度已用完，明天 0 点恢复。",
}

// usage 是一条调用记录。
type usage struct {
	id       int64 // 发往公网的在发出以前就写了，见 keep
	uid      int64
	feature  string
	model    ref
	public   bool
	tokens   tokens
	status   string
	quotaHit bool
	ttft     time.Duration // 没有收到片段为 0
	latency  time.Duration
	answer   string // 发往公网的回答全文，还没有换回占位符
}

func (u usage) row(now time.Time) db.InsertAIUsageParams {
	return db.InsertAIUsageParams{UserID: u.uid, Feature: u.feature, ProviderID: u.model.provider, Model: u.model.model, TokensIn: u.tokens.in, TokensOut: u.tokens.out,
		IsPublic: u.public, Status: u.status, QuotaHit: u.quotaHit, TtftMs: int32(u.ttft.Milliseconds()), LatencyMs: int32(u.latency.Milliseconds()), CreatedAt: now} //nolint:gosec // 一次调用最多几分钟
}

// record 写一条调用记录，再加到今天的计数上。请求已经取消时照样写；写不上只记日志，不影响回答。
func (s *Service) record(ctx context.Context, u usage) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := s.now()
	if u.status != usageBlocked { // 当场就失败的也不能是 0：发往公网的耗时为 0 表示还没有结束，见 RecentAICalls
		u.latency = max(u.latency, time.Millisecond)
	}
	var err error
	if u.id != 0 {
		err = s.kept(ctx, u, now)
	} else {
		_, err = s.q.InsertAIUsage(ctx, u.row(now))
	}
	if err != nil {
		s.Log.ErrorContext(ctx, "没有写上 AI 调用记录", "user_id", u.uid, "feature", u.feature, "err", err)
		return
	}
	if n := u.tokens.in + u.tokens.out; n > 0 && u.feature != featureTest {
		if err := s.KV.AddExisting(ctx, dayKey("tokens", u.uid, dayStart(now)), n); err != nil {
			s.Log.WarnContext(ctx, "没有加上 AI 额度的计数，几分钟后会按调用记录重算", "err", err)
		}
	}
}
