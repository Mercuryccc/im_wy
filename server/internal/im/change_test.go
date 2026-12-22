package im

import (
	"context"
	"errors"
	"testing"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 写消息、转发、撤回时在同一事务里调 OnChange；它出错时整个事务回滚。
func TestStoreOnChange(t *testing.T) {
	e := newSendEnv(t)
	s := e.svc.store
	ctx := context.Background()
	conv := newGroup(t, s, 1, 2)
	var got []Message
	var fail error
	s.OnChange = func(_ context.Context, _ *db.Queries, m Message) error { got = append(got, m); return fail }

	m, _, err := s.Append(ctx, textMsg(conv, 1, testID(1)), nil, nil)
	if err != nil || len(got) != 1 || got[0].Seq != m.Seq {
		t.Fatalf("发消息：%v，调用 %d 次", err, len(got))
	}
	if _, _, err := s.AppendAll(ctx, conv, []Message{textMsg(conv, 1, testID(2)), textMsg(conv, 1, testID(3))}, nil); err != nil || len(got) != 3 {
		t.Fatalf("转发：%v，调用 %d 次", err, len(got))
	}
	ev := textMsg(conv, 0, testID(4))
	ev.Kind = protocol.MsgKindSystem
	if _, _, err := s.Recall(ctx, m, protocol.SenderUser, 1, t0, ev, nil); err != nil || len(got) != 4 || got[3].ID != m.ID {
		t.Fatalf("撤回：%v，调用 %d 次；撤回事件本身不调用", err, len(got))
	}
	fail = errors.New("不行")
	if _, _, err := s.Append(ctx, textMsg(conv, 1, testID(5)), nil, nil); !errors.Is(err, fail) {
		t.Errorf("err = %v", err)
	}
	if _, err := s.MessageByID(ctx, testID(5)); !errors.Is(err, ErrNotFound) {
		t.Errorf("OnChange 出错后消息还在：%v", err)
	}
}
