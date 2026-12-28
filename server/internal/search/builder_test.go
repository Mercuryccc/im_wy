package search

import (
	"context"
	"errors"
	"slices"
	"testing"

	"im/server/internal/es"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

func (e *env) layout(t *testing.T, f *family) layout {
	t.Helper()
	l, err := e.x.layout(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// 验收：重建期间搜索不中断，期间的新消息和撤回在切换后都在，旧索引换下来。
func TestBuilder(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	m1 := e.send(t, conv, 1, protocol.MsgKindText, "评审一")
	m2 := e.send(t, conv, 1, protocol.MsgKindText, "评审二")
	old := e.send(t, conv, 1, protocol.MsgKindText, "评审上个月的")
	e.exec(t, "UPDATE messages SET created_at = '2026-12-15' WHERE id = ?", old.ID[:])
	first := append(e.tasksFor(t, m1), e.tasksFor(t, old)...)
	e.index(t)
	stray := e.x.indexName(messages, "2027.01", 1) // 上次重建中断留下的
	if err := e.x.create(context.Background(), stray, e.x.building(messages), nil); err != nil {
		t.Fatal(err)
	}

	// 停在开始读 MySQL 之前：这时又来了一条、撤回了一条
	b := &builder{x: e.x, f: messages}
	if err := b.start(context.Background()); err != nil {
		t.Fatal(err)
	}
	m4 := e.send(t, conv, 1, protocol.MsgKindText, "评审四")
	e.recall(t, m2)
	e.index(t)
	wantSeqs(t, "重建期间", e.found(t, 1, "q=评审"), m4.Seq, m1.Seq, old.Seq)
	if l := e.layout(t, messages); l.buildRev != 2 || len(l.live) != 2 || slices.Contains(l.orphans, stray) {
		t.Errorf("重建期间的索引 = %+v", l)
	}
	if n := e.x.count(t, e.x.building(messages), "评审"); n != 2 {
		t.Errorf("新索引里有 %d 条，应有期间写的 2 条", n)
	}
	e.handle(t, first) // 代替从 MySQL 重读其余的
	ctx := context.Background()
	if err := b.open(ctx); err != nil {
		t.Fatal(err)
	}
	b.warm(ctx) // 不改变结果
	if err := b.swap(ctx); err != nil {
		t.Fatal(err)
	}
	wantSeqs(t, "切换后", e.found(t, 1, "q=评审"), m4.Seq, m1.Seq, old.Seq)
	if l := e.layout(t, messages); l.buildRev != 0 || len(l.orphans) != 2 || len(b.old) != 2 {
		t.Errorf("切换后的索引 = %+v，换下来 %v", l, b.old)
	}
	if err := e.x.drop(ctx, append(b.old, stray)); err != nil { // 早就没有的不算错
		t.Fatal(err)
	}
	if err := b.discard(ctx); err != nil { // 已经切换过去的不会被丢掉
		t.Fatal(err)
	}
	wantSeqs(t, "删掉旧索引后", e.found(t, 1, "q=评审"), m4.Seq, m1.Seq, old.Seq)
}

func TestRetry(t *testing.T) {
	n := 0
	err := retry(context.Background(), func() error {
		if n++; n < 2 {
			return es.ErrUnavailable
		}
		return errBadCursor
	})
	if n != 2 || !errors.Is(err, errBadCursor) {
		t.Errorf("重试 %d 次，%v；不可用时再试，别的错误直接返回", n, err)
	}
	stop := make(chan struct{})
	close(stop)
	if err := retry(task.WithStop(context.Background(), stop), func() error { return es.ErrUnavailable }); !errors.Is(err, task.ErrStopped) {
		t.Errorf("im-worker 要停时 = %v，应马上返回", err)
	}
	b := &builder{x: NewIndex(nil, ""), f: messages, rev: 2}
	if got := b.pattern(); got != "im-msg-*-r2" {
		t.Errorf("名字 = %s", got)
	}
}
