package monitor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/ai"
	"im/server/internal/health"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

type fakeAI struct {
	w   ai.Watch
	err error
}

func (f *fakeAI) Watch(context.Context) (*ai.Watch, error) { return &f.w, f.err }

// 人为制造三种条件，系统管理员收到通知；恢复时再通知一次。
func TestAIAlerts(t *testing.T) {
	e := newEnv(t)
	ctx, f := t.Context(), &fakeAI{}
	e.exec(t, "INSERT INTO user_roles (user_id, role, created_at) VALUES (9, 'sysadmin', ?)", t0)
	e.svc.AI, e.svc.Health, e.svc.Sender = f, health.New(), im.NewAppSender(im.NewStore(e.conn), nil)
	e.svc.Redis = fakeRedis{keys: map[string]string{}}
	now := t0
	// look 检查 n 次，返回最后一次正在告警的。
	look := func(n int) (got []string) {
		t.Helper()
		for range n {
			now = now.Add(refreshEvery)
			v := &protocol.MonitorOverview{Search: protocol.MonitorSearch{Health: "green"}}
			if err := e.svc.alert(ctx, v, now); err != nil {
				t.Fatal(err)
			}
			got = nil
			for _, a := range v.Alerts {
				got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %s", a.Kind, a.Tone, a.Subject)))
			}
		}
		slices.Sort(got)
		return got
	}
	want := func(what string, n int, want ...string) {
		t.Helper()
		if got := look(n); !slices.Equal(got, want) {
			t.Errorf("%s = %q，应为 %q", what, got, want)
		}
	}
	const queue, chat, kb = "ai_queue_backlog warn", "ai_providers_down bad chat", "ai_kb_backlog warn"

	f.w = ai.Watch{QueueLen: 21, Oldest: now.Add(-time.Hour)}
	want("没有配置模型时不判断", 11)
	f.w = ai.Watch{QueueLen: 20, Oldest: now.Add(-5 * time.Minute), Features: []ai.WatchedFeature{{Feature: "chat", Label: "对话助手"}, {Feature: "kb", Label: "知识库问答"}}}
	want("都没有超过", 9)
	f.w.QueueLen, f.w.Features[0].Down, f.w.Oldest = 21, true, now.Add(refreshEvery-10*time.Minute-time.Millisecond)
	want("排队还不到 5 分钟", 1, kb, chat)
	want("排队还不到 5 分钟", 8, kb, chat)
	want("持续了 5 分钟", 1, kb, chat, queue)
	f.w.Features[0].Down, f.w.Features[0].Unknown, f.w.Features[1].Unknown = false, true, true
	want("刚重启，不知道能不能用：在告警的保持，没有的不报", 3, kb, chat, queue)
	f.w.Features[0].Unknown, f.w.Features[1].Unknown = false, false
	f.w.Features[0].Down = true
	f.err = errors.New("查不到")
	want("不知道的保持原样", 3, kb, chat, queue)
	f.err, f.w.QueueLen, f.w.Features[0].Down, f.w.Oldest = nil, 20, false, time.Time{}
	want("排队要连续两次正常", 1, queue)
	want("都恢复了", 1)

	got, _ := e.cards(t, 9)
	slices.Sort(got)
	list := []string{"严重 AI 的“对话助手”用不了", "已恢复 已恢复：AI 有 21 人在排队", "已恢复 已恢复：AI 的“对话助手”用不了", "已恢复 已恢复：知识库索引积压 16 分钟", "警告 AI 有 21 人在排队", "警告 知识库索引积压 10 分钟"}
	if !slices.Equal(got, list) {
		t.Errorf("通知 = %q", got)
	}

	f.w.Oldest = now.Add(-time.Hour)
	e.svc.Index = nil
	want("没有接搜索服务时不看知识库", 1)
}
