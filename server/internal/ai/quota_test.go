package ai

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestQuota(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	const limit = 1000
	used := func(want int64, pct int) {
		t.Helper()
		if v, err := e.svc.quota(ctx, li, limit); err != nil || v.Used != want || v.UsedPct != pct || v.DailyLimit != limit || !v.ResetsAt.Equal(time.Date(2027, 1, 11, 16, 0, 0, 0, time.UTC)) {
			t.Errorf("额度 = %+v %v，应为 %d", v, err, want)
		}
	}
	call := func(in, out int64, feature string) {
		e.svc.record(ctx, usage{uid: li, feature: feature, model: ref{3, "m"}, tokens: tokens{in, out}, status: usageOK})
	}
	call(100, 20, "chat") // 还没有计数：不加，下面从调用记录算出来
	used(120, 12)
	call(300, 80, "summary")
	call(5000, 0, featureTest) // 测试连接不算
	used(500, 50)
	e.kv.m = map[string]int64{} // Redis 重启，计数丢了
	used(500, 50)
	e.kv.down = true
	call(100, 0, "kb")
	used(600, 60)
	e.kv.down = false

	if err := e.svc.checkQuota(ctx, li, limit, "chat"); err != nil {
		t.Errorf("没有用完 = %v", err)
	}
	e.usage(t)
	call(990, 20, "chat")
	e.kv.m = map[string]int64{}
	for range 2 {
		err := e.svc.checkQuota(ctx, li, limit, "writing")
		var x *Error
		if !errors.As(err, &x) || x.Status != 429 || x.Body.Code != protocol.CodeAIQuotaExceeded {
			t.Fatalf("用完了 = %v", err)
		}
		if d, _ := json.Marshal(x.Body.Details); string(d) != `{"daily_limit":1000,"resets_at":"2027-01-11T16:00:00Z","used":1010}` {
			t.Errorf("details = %s", d)
		}
	}
	if err := e.svc.checkQuota(ctx, wang, limit, "chat"); err != nil { // 各人算各人的
		t.Errorf("别人 = %v", err)
	}
	var ms int
	if err := e.conn.QueryRow("SELECT latency_ms FROM ai_usage WHERE status = 'blocked'").Scan(&ms); err != nil || ms != 0 {
		t.Errorf("被拒绝的没有调用模型，耗时 = %d %v", ms, err)
	}
	if got, want := e.usage(t), []string{"21 chat 3:m 990+20 ok", "21 writing 0: 0+0 blocked 上限"}; !slices.Equal(got, want) { // 每人每天只记一次触达上限
		t.Errorf("调用记录 = %q", got)
	}
}

// 北京时间 0 点清零。
func TestDayStart(t *testing.T) {
	for in, want := range map[string]string{"2027-01-11T15:59:59Z": "2027-01-10T16:00:00Z", "2027-01-11T16:00:00Z": "2027-01-11T16:00:00Z", "2027-01-12T02:00:00Z": "2027-01-11T16:00:00Z"} {
		at, _ := time.Parse(time.RFC3339, in)
		if got := dayStart(at).Format(time.RFC3339); got != want {
			t.Errorf("%s 那天从 %s 开始，应为 %s", in, got, want)
		}
	}
}
