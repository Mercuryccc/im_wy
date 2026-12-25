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

// proven 报告提供方是不是连续失败以后还没有成功过（broken），和启动或改了提供方以后成功过没有。
// 暂停一会儿后会再试，试成功以前 down 也可能是 false。
func (p *pool) proven(id int64) (broken, worked bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	return l.fails >= downAfter, l.worked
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
		m.Failing, _ = s.pool.proven(p.ID)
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
	Down           bool // 至少有一部分人用不了，因为提供方停用了或者连续失败
	Unknown        bool // 没有坏，但是启动或改了提供方以后还没有成功过，不知道能不能用
}

// 首选和备选里看最好的那个。
const (
	watchNone = iota // 没有要看的：没有配置，或者是没有开放的公网模型
	watchDown
	watchUnsure // 还没有成功过
	watchGood
)

// watched 看 r 的首选和备选现在怎么样；open 是公网模型有没有对要看的人开放。
func (s *Service) watched(c *catalog, r route, open bool) int {
	best := watchNone
	for _, m := range []ref{r.primary, r.fallback} {
		p := c.provider(m)
		if p == nil || p.isPublic() && !open {
			continue
		}
		state := watchUnsure
		if broken, worked := s.pool.proven(p.ID); broken || !p.facts.Enabled {
			state = watchDown
		} else if worked {
			state = watchGood
		}
		best = max(best, state)
	}
	return best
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
		r := c.routes[f]
		if c.provider(r.primary) != nil || c.provider(r.fallback) != nil {
			some, all := c.opened(r) // 只对一部分人开放时，他们和别人分开看
			a, b := s.watched(c, r, some), s.watched(c, r, all)
			down := a == watchDown || b == watchDown
			w.Features = append(w.Features, WatchedFeature{f, featureNames[f], down, !down && (a == watchUnsure || b == watchUnsure)})
		}
	}
	_, w.Oldest, err = s.backlog(ctx)
	return w, err
}
