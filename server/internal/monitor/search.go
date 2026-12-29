package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/search"
	"im/server/internal/task"
)

// Index 是搜索索引，由 search.Index 实现。
type Index interface {
	Status(ctx context.Context) (protocol.MonitorSearch, []protocol.MonitorSearchIndex, error)
}

// Meter 统计任务队列，由 task.Meter 实现。
type Meter interface {
	Queues(ctx context.Context, queues []task.QueueConfig, now time.Time) ([]task.QueueStat, error)
}

// searchStatus 是搜索的总体状态和全部索引；没有配置 Elasticsearch 时按连不上算。
func (s *Service) searchStatus(ctx context.Context) (protocol.MonitorSearch, []protocol.MonitorSearchIndex, error) {
	if s.Index == nil {
		return protocol.MonitorSearch{Health: protocol.MonitorESUnavailable}, []protocol.MonitorSearchIndex{}, nil
	}
	return s.Index.Status(ctx)
}

// SearchStatus 是搜索索引、最近一次对账和重建的状态。
func (s *Service) SearchStatus(ctx context.Context) (*protocol.MonitorSearchStatus, error) {
	st := &protocol.MonitorSearchStatus{ReconcileItems: []protocol.MonitorReconcileItem{}}
	var err error
	if st.Search, st.Indices, err = s.searchStatus(ctx); err != nil {
		return nil, err
	}
	qctx, cancel := context.WithTimeout(ctx, s.partTimeout)
	defer cancel()
	stats, err := s.Meter.Queues(qctx, []task.QueueConfig{{Name: search.QueueIndex}, {Name: search.QueueText}}, s.Now())
	if err != nil { // RabbitMQ 或 Redis 停着：别的照常显示
		s.Log.WarnContext(ctx, "统计搜索索引的延迟失败", "err", err)
	}
	for _, q := range stats {
		st.Search.LagSeconds = max(st.Search.LagSeconds, int64(q.Unfinished/time.Second))
	}
	last, err := s.lastRuns(ctx)
	if err != nil {
		return nil, err
	}
	st.LastReindex, st.LastReconcile = last[protocol.MonitorJobSearchReindex], last[protocol.MonitorJobSearchReconcile]
	if r := st.LastReconcile; r != nil { // 逐索引的结果单独给，正在对账时还没有
		raw, err := json.Marshal(r.Stats["items"])
		if err == nil && string(raw) != "null" {
			err = json.Unmarshal(raw, &st.ReconcileItems)
		}
		if err != nil {
			return nil, fmt.Errorf("对账结果：%w", err)
		}
	}
	return st, nil
}
