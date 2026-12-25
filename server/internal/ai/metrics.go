package ai

import (
	"context"
	"slices"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 模型服务指标和告警用的状态（docs/api/http/ai.md「模型服务指标」「告警」）。

// metricsWindow 是首字延迟和失败率统计最近多久的调用。
const metricsWindow = 15 * time.Minute

// load 是一个提供方进行中的请求数和排队的人数。
func (p *pool) load(id int64) (busy, queued int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	return l.busy, len(l.queue)
}

// broken 报告提供方连续失败以后还没有成功过。暂停一会儿后会再试，试成功以前 down 也可能是 false。
func (p *pool) broken(id int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lane(id).fails >= downAfter
}

// recent 是最近一批调用的首字延迟和失败数。
type recent struct {
	ttft          []int32
	calls, failed int64
}

func (r *recent) add(c db.RecentAICallsRow) {
	if r.calls++; c.Status == usageError {
		r.failed++
	}
	if c.TtftMs > 0 {
		r.ttft = append(r.ttft, c.TtftMs)
	}
}

// p95 是首字延迟从小到大排在 95% 的那一个，没有时为 0。
func (r *recent) p95() int {
	if len(r.ttft) == 0 {
		return 0
	}
	slices.Sort(r.ttft)
	return int(r.ttft[(len(r.ttft)*95+99)/100-1])
}

func (r *recent) failRate() float64 {
	if r.calls == 0 {
		return 0
	}
	return float64(r.failed) / float64(r.calls)
}

// Metrics 是模型服务现在的情况。
func (s *Service) Metrics(ctx context.Context) (*protocol.AIMetrics, error) {
	now := s.now()
	v := &protocol.AIMetrics{At: now, WindowS: int(metricsWindow / time.Second), Providers: []protocol.AIProviderMetrics{}}
	pub, err := s.Settings.AIPublic(ctx, s.q)
	if err != nil {
		return nil, err
	}
	v.PublicEnabled = pub.Enabled
	list, err := s.q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	calls, err := s.q.RecentAICalls(ctx, now.Add(-metricsWindow))
	if err != nil {
		return nil, err
	}
	today, err := s.q.AIUsageGroups(ctx, db.AIUsageGroupsParams{Since: dayStart(now), Ending: now.Add(time.Millisecond)})
	if err != nil {
		return nil, err
	}
	for _, g := range today {
		if g.IsPublic {
			v.PublicRequestsToday += g.Requests
		}
	}
	if v.KBBacklog, _, err = s.backlog(ctx); err != nil {
		return nil, err
	}

	all, each := &recent{}, map[int64]*recent{}
	for _, p := range list {
		each[p.ID] = &recent{}
	}
	for _, c := range calls {
		if all.add(c); each[c.ProviderID] != nil { // 提供方可能刚删掉
			each[c.ProviderID].add(c)
		}
	}
	v.TTFTP95MS, v.FailRate = all.p95(), all.failRate()
	for _, p := range list {
		r := each[p.ID]
		_, down := s.pool.health(p.ID)
		m := protocol.AIProviderMetrics{ID: p.ID, Name: p.Name, Kind: p.Kind, Status: status(&p, pub.Enabled, down), MaxConcurrency: int(p.MaxConcurrency),
			TTFTP95MS: r.p95(), FailRate: r.failRate(), Requests: r.calls}
		m.InFlight, m.QueueLen = s.pool.load(p.ID)
		v.InFlight += m.InFlight
		v.QueueLen += m.QueueLen
		v.Providers = append(v.Providers, m)
	}
	return v, nil
}

// backlog 是还没进知识库的文件数和其中最早的入队时间。
func (s *Service) backlog(ctx context.Context) (n int64, oldest time.Time, err error) {
	rows, err := s.q.IndexJobCounts(ctx)
	for _, r := range rows {
		if r.Status == protocol.AIKBPending {
			n, oldest = r.N, r.Oldest
		}
	}
	return n, oldest, err
}

// Watch 是判断告警用的状态。
type Watch struct {
	QueueLen int
	Features []WatchedFeature // 配置了模型的能力，一项都没有时不用告警
	Oldest   time.Time        // 最早一个还没进知识库的文件的入队时间，没有时为零值
}

// WatchedFeature 是一项能力的首选和备选现在能不能用。
type WatchedFeature struct {
	Feature, Label string
	Down           bool // 都不能用，至少一个是停用了或者连续失败
}

// Watch 由运行监控定期取来判断告警。
func (s *Service) Watch(ctx context.Context) (*Watch, error) {
	c, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	w := &Watch{}
	for id := range c.providers {
		_, n := s.pool.load(id)
		w.QueueLen += n
	}
	for _, f := range features {
		r, usable, down := c.routes[f], false, false
		for _, m := range []ref{r.primary, r.fallback} {
			switch p := c.provider(m); {
			case p == nil:
			case !p.facts.Enabled || s.pool.broken(p.ID):
				down = true
			case !p.isPublic() || c.public && r.allowPublic:
				usable = true
			}
		}
		if c.provider(r.primary) != nil || c.provider(r.fallback) != nil {
			w.Features = append(w.Features, WatchedFeature{f, featureNames[f], down && !usable})
		}
	}
	_, w.Oldest, err = s.backlog(ctx)
	return w, err
}
