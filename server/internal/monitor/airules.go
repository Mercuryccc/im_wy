package monitor

import (
	"context"
	"fmt"
	"time"

	"im/server/internal/ai"
	"im/server/internal/protocol"
)

// AI 的三条告警（docs/api/http/monitor.md「告警规则」）。

const (
	aiQueueMax    = 20
	aiQueueChecks = int(5 * time.Minute / refreshEvery)
)

// AI 是 AI 助手的状态，由 ai.Service 实现。
type AI interface {
	Watch(ctx context.Context) (*ai.Watch, error)
}

func (s *Service) aiChecks(ctx context.Context, r *round, now time.Time) {
	if s.AI == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, s.partTimeout)
	defer cancel()
	w, err := s.AI.Watch(ctx)
	if s.note(ctx, "AI 的告警", err); err != nil {
		for _, kind := range []string{protocol.MonitorAlertAIQueueBacklog, protocol.MonitorAlertAIProvidersDown, protocol.MonitorAlertAIKBBacklog} {
			r.skipAll(kind)
		}
		return
	}
	if len(w.Features) == 0 { // 没有配置任何模型
		return
	}
	r.checks = append(r.checks, check{kind: protocol.MonitorAlertAIQueueBacklog, tone: toneOf(w.QueueLen > aiQueueMax, false), fire: aiQueueChecks, clear: 2,
		title: fmt.Sprintf("AI 有 %d 人在排队", w.QueueLen), detail: "已经持续 5 分钟以上；请查看模型服务是不是变慢了，或者在“AI 模型与路由”调大并发上限、增加备选模型"})
	for _, f := range w.Features {
		if f.Unknown { // 刚启动或改了提供方，成功一次才算恢复
			r.skip[alertKey{protocol.MonitorAlertAIProvidersDown, f.Feature}] = true
			continue
		}
		r.checks = append(r.checks, check{kind: protocol.MonitorAlertAIProvidersDown, subject: f.Feature, tone: toneOf(false, f.Down),
			title: "AI 的“" + f.Label + "”用不了", detail: "首选和备选模型都不可用，或者内网模型不可用、只有开放了公网的部门还能用；聊天不受影响。请在“AI 模型与路由”查看提供方是不是停用了，并测试连接，连接成功后自动恢复"})
	}
	if s.Index != nil && !w.Oldest.IsZero() {
		wait := now.Sub(w.Oldest)
		r.checks = append(r.checks, check{kind: protocol.MonitorAlertAIKBBacklog, tone: toneOf(wait > backlogMax, false),
			title: fmt.Sprintf("知识库索引积压 %d 分钟", int(wait.Minutes())), detail: "新的文件暂时问不到；请查看 im-worker、Gotenberg 和 Elasticsearch 是否在运行"})
	}
}
