package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// 同一编号每次造出来都一样，断点续造和查询检查都靠它。
func TestDeterministic(t *testing.T) {
	a, b := NewWorld(1000), NewWorld(1000)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("人员和会话两次不一样")
	}
	for _, i := range []int64{0, 7, 999} {
		if x, y := a.Message(i), b.Message(i); x != y {
			t.Errorf("第 %d 条消息两次不一样：%+v %+v", i, x, y)
		}
		if x, y := a.File(i, 1000), b.File(i, 1000); x != y {
			t.Errorf("第 %d 份文件两次不一样", i)
		}
	}
}

func TestDistribution(t *testing.T) {
	const n = 20000
	w := NewWorld(n)
	ids := map[string]bool{}
	months := map[string]int{}
	chars, common, last := 0, 0, int64(0)
	for i := range int64(n) {
		d := w.Message(i)
		ids[d.ID] = true
		months[time.UnixMilli(d.CreatedAt).UTC().Format("2006.01")]++
		chars += utf8.RuneCountInString(d.Text)
		if strings.Contains(d.Text, "我们") {
			common++
		}
		if d.CreatedAt < last || d.Seq != i+1 || len(d.ID) != 36 {
			t.Fatalf("第 %d 条的时间、序号或 ID 不对：%+v", i, d)
		}
		last = d.CreatedAt
		member := false
		for _, m := range w.Members[d.ConvID] {
			member = member || m.User == d.SenderID
		}
		if !member {
			t.Fatalf("第 %d 条的发送者不在会话里", i)
		}
	}
	if len(ids) != n || len(months) != 36 {
		t.Errorf("ID %d 个、月份 %d 个，应为 %d、36", len(ids), len(months), n)
	}
	if avg := chars / n; avg < 20 || avg > 60 {
		t.Errorf("平均 %d 字", avg)
	}
	if common < n/10 {
		t.Errorf("含“我们”的只有 %d 条，不像高频词", common)
	}
	joined := 0
	for _, c := range w.convsOf[1] {
		if c.joined > 0 {
			joined++
		}
	}
	t.Logf("平均 %d 字，含“我们” %d%%，1 号用户在 %d 个会话里，其中 %d 个中途加入", chars/n, common*100/n, len(w.convsOf[1]), joined)
}
