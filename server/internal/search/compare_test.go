package search

import (
	"context"
	"strconv"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestSpan(t *testing.T) {
	cutoff := time.Date(2027, 2, 10, 4, 0, 0, 0, time.UTC)
	day := func(y, m, d int) time.Time { return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		period   string
		from, to time.Time
	}{{"2027.01", day(2027, 1, 1), day(2027, 2, 1)}, {"2027.02", day(2027, 2, 1), cutoff}, {allPeriod, time.Time{}, cutoff}} {
		if from, to := span(c.period, cutoff); !from.Equal(c.from) || !to.Equal(c.to) {
			t.Errorf("%s 是 %s 到 %s", c.period, from, to)
		}
	}
	for _, c := range []struct {
		a, b tally
		want int64
	}{{tally{5, 1, 0}, tally{5, 1, 0}, 0}, {tally{5, 1, 0}, tally{4, 1, 0}, 1}, {tally{5, 0, 3}, tally{5, 2, 0}, 3}} {
		if got := c.a.diff(c.b); got != c.want {
			t.Errorf("%v 和 %v 差 %d，应为 %d", c.a, c.b, got, c.want)
		}
	}
}

// MySQL 里应有的和索引里现有的，按天的数量、每份文档的版本都对得上；system 消息和没有检索文本的不算。
func TestWantMatchesIndex(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, 1)
	m := e.send(t, conv, 1, protocol.MsgKindText, "评审一")
	next := e.send(t, conv, 1, protocol.MsgKindText, "评审二")
	e.exec(t, "UPDATE messages SET created_at = '2027-01-12 00:00:00' WHERE id = ?", next.ID[:])
	e.send(t, conv, 1, protocol.MsgKindSticker, "")
	pdf := e.blob(t, "PDF 原文")
	e.setText(t, pdf, "巡检")
	gone, f1 := e.sendFile(t, conv, 1, protocol.MsgKindFile, "一.pdf", pdf)
	_, f2 := e.sendFile(t, conv, 1, protocol.MsgKindFile, "二.pdf", e.blob(t, "另一个"))
	e.recall(t, m)
	e.recall(t, gone)
	e.index(t)

	from, to := span("2027.01", t0.AddDate(1, 0, 0))
	for _, c := range []struct {
		f    *family
		days map[string]tally
		ids  map[string]int64
	}{
		{messages, map[string]tally{"2027-01-11": {total: 3, recalled: 2}, "2027-01-12": {total: 1}}, map[string]int64{m.ID.String(): 2, gone.ID.String(): 2, next.ID.String(): 1}},
		{files, map[string]tally{"2027-01-11": {2, 1, 1}}, map[string]int64{strconv.FormatInt(f1, 10): 4, strconv.FormatInt(f2, 10): 1}},
	} {
		want, err1 := e.in.wantDays(ctx, c.f, from, to)
		got, err2 := e.x.days(ctx, c.f, e.x.alias(c.f), to)
		if err1 != nil || err2 != nil || len(want) != len(c.days) || len(got) != len(c.days) {
			t.Errorf("%s 每天的数量 = %v，%v；%v，%v", c.f.name, want, err1, got, err2)
		}
		for day, n := range c.days {
			if want[day] != n || got[day] != n || want[day].diff(got[day]) != 0 {
				t.Errorf("%s %s = MySQL %v，索引 %v；应为 %v", c.f.name, day, want[day], got[day], n)
			}
		}
		ws, err1 := e.in.wantStates(ctx, c.f, from, to)
		gs, err2 := e.x.states(ctx, c.f, e.x.alias(c.f), from, to)
		if err1 != nil || err2 != nil || len(ws) != len(gs) {
			t.Fatalf("%s 的文档 = %v，%v；%v，%v", c.f.name, ws, err1, gs, err2)
		}
		for id, w := range ws {
			if g := gs[id]; g.version != w.version || !g.at.Equal(w.at) || len(w.key) != 16 {
				t.Errorf("%s %s = MySQL %v，索引 %v", c.f.name, id, w, g)
			}
		}
		for id, v := range c.ids {
			if ws[id].version != v {
				t.Errorf("%s %s 的版本 = %d，应为 %d", c.f.name, id, ws[id].version, v)
			}
		}
	}

	// 起点含、终点不含
	at := gone.CreatedAt
	for _, c := range []struct {
		from, to time.Time
		n        int
	}{{at, at.Add(time.Millisecond), 1}, {at.Add(time.Millisecond), at.Add(2 * time.Millisecond), 1}, {at.Add(-time.Hour), at, 1}} {
		ws, err1 := e.in.wantStates(ctx, messages, c.from, c.to)
		gs, err2 := e.x.states(ctx, messages, e.x.alias(messages), c.from, c.to)
		if err1 != nil || err2 != nil || len(ws) != c.n || len(gs) != c.n {
			t.Errorf("%s 到 %s = MySQL %d 条，索引 %d 条，%v，%v；应为 %d 条", c.from, c.to, len(ws), len(gs), err1, err2, c.n)
		}
	}
}
