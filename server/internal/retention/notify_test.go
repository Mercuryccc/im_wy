package retention

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"im/server/internal/protocol"
)

// fakeGateway 记下推送：设备（全部在线终端写“全部”）和内容。
type fakeGateway []string

func (g *fakeGateway) PushAll(t string, d any) { g.PushDevices([]string{"全部"}, t, d) }

func (g *fakeGateway) PushDevices(ids []string, t string, d any) {
	b, _ := json.Marshal(d)
	*g = append(*g, ids[0]+" "+t+" "+string(b))
}

func (g *fakeGateway) take() []string {
	out := *g
	*g = nil
	return out
}

// 清理做完后推给全部在线终端，每次只推一遍；终端连上时推一次；没做完的一类用以前做完的，已经关掉的一类不让终端删。
func TestNotifier(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	gw := &fakeGateway{}
	n := NewNotifier(e.conn, e.set, gw, nil)
	day := 0
	done := func(stats string) {
		t.Helper()
		day++
		e.exec(t, "INSERT INTO job_runs (kind, `trigger`, scheduled_for, status, started_at, finished_at, stats) VALUES ('retention', 'schedule', ?, 'succeeded', ?, ?, ?)",
			e.due.AddDate(0, 0, day), e.due.UTC(), e.due.UTC(), stats)
	}
	want := func(name string, list ...string) {
		t.Helper()
		if got := gw.take(); !slices.Equal(got, list) {
			t.Errorf("%s：推了 %v，应为 %v", name, got, list)
		}
	}
	event := func(to, messages, files string) string {
		return to + " " + protocol.FrameEventPush + ` {"kind":"retention","messages_before":` + messages + `,"files_before":` + files + "}"
	}
	const a, b = `"2024-01-10T16:00:00Z"`, `"2022-01-10T16:00:00Z"`

	n.Connected(ctx, "d1")
	n.check(ctx)
	want("从来没有清理过")
	e.keep(t, 3, 5)
	done(`{"messages_before":` + a + `,"files_before":` + b + `}`)
	n.check(ctx)
	n.check(ctx)
	n.Connected(ctx, "d1")
	want("做完一次", event("全部", a, b), event("d1", a, b))

	n = NewNotifier(e.conn, e.set, gw, nil) // 重启后
	n.check(ctx)
	n.Connected(ctx, "d2")
	want("重启后不重复推给全部终端", event("d2", a, b))

	const late, early = `"2025-01-10T16:00:00Z"`, `"2023-01-10T16:00:00Z"`
	done(`{"messages_before":` + late + `,"files_before":` + early + `,"unfinished":["messages"]}`)
	n.check(ctx)
	want("消息没删完，仍是上一次的", event("全部", a, early))
	// 进了死信、重新投递后很快做完：编号没有变，也要推，只推一次
	const redone = `"2024-06-10T16:00:00Z"`
	e.exec(t, "UPDATE job_runs SET stats = ? ORDER BY id DESC LIMIT 1", `{"messages_before":`+redone+`,"files_before":`+early+`}`)
	n.check(ctx)
	n.check(ctx)
	want("重新投递后做完", event("全部", redone, early))
	done(`{"messages_before":` + b + `,"files_before":` + b + `}`)
	n.check(ctx)
	want("保留期调长以后，仍是已经删到的最晚时间", event("全部", redone, early))
	done(`{}`)
	e.exec(t, "DELETE FROM job_runs WHERE stats LIKE '%before%'")
	done(`{"messages_before":` + b + `,"messages_cleared_before":` + late + `}`)
	n.check(ctx)
	want("旧的运行记录删掉以后，看这一次记下的", event("全部", late, "null"))
	done(`{"messages_before":` + a + `,"files_before":` + b + `}`)
	n.check(ctx)
	gw.take()
	e.keep(t, 3, 0)
	n.check(ctx)
	n.Connected(ctx, "d1")
	want("聊天文件的清理已经关掉", event("d1", late, "null"))
	done(`{"messages_before":` + a + `,"files_before":` + b + `}`)
	n.check(ctx)
	want("只剩消息", event("全部", late, "null"))
}
