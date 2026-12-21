package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

var t0 = time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)

// testID 是第 n 个测试用的消息 ID（合法的 UUIDv7）。
func testID(n int) MsgID {
	id, ok := ParseMsgID(fmt.Sprintf("0193f2c4-0000-7000-8000-%012x", n))
	if !ok {
		panic(n)
	}
	return id
}

func TestMsgID(t *testing.T) {
	id := testID(5)
	s := id.String()
	got, ok := ParseMsgID(s)
	if !ok || got != id {
		t.Fatalf("ParseMsgID(%s) = %v, %v", s, got, ok)
	}
	for _, bad := range []string{"", "0193F2C4-0000-7000-8000-000000000001", "0193f2c4-0000-4000-8000-000000000001",
		"0193f2c4-0000-7000-c000-000000000001", "0193f2c400007000800000000000000a"} {
		if _, ok := ParseMsgID(bad); ok {
			t.Errorf("ParseMsgID(%q) 应失败", bad)
		}
	}
}

// newGroup 建一个群，成员是 users（第一个是群主）。
func newGroup(t *testing.T, s *Store, users ...int64) int64 {
	t.Helper()
	var ms []Member
	for i, u := range users {
		role := protocol.ConvRoleMember
		if i == 0 {
			role = protocol.ConvRoleOwner
		}
		ms = append(ms, Member{UserID: u, Role: role, JoinedAt: t0})
	}
	id, err := s.CreateConv(context.Background(), Conv{Type: protocol.ConvTypeGroup, Name: "测试群", OwnerID: users[0],
		CreatedAt: t0}, ms)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func textMsg(conv, sender int64, id MsgID) Message {
	return Message{ConvID: conv, ID: id, SenderKind: protocol.SenderUser, SenderID: sender, SenderDeviceID: "dv_1",
		Kind: protocol.MsgKindText, Content: json.RawMessage(`{"text":"你好"}`), ContentText: "你好", HLC: 1,
		CreatedAt: t0, Origin: protocol.MsgOriginOnline}
}

// 验收：同一会话 50 条并发发送，序号从 1 到 50 连续无空洞。
func TestAppendConcurrentSeqIsContiguous(t *testing.T) {
	s := NewStore(mysqltest.New(t))
	conv := newGroup(t, s, 1, 2, 3)
	var mu sync.Mutex
	var seqs []int64
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			m, dup, err := s.Append(context.Background(), textMsg(conv, int64(1+i%3), testID(i+1)), nil, nil)
			if err != nil || dup {
				t.Errorf("append %d: %v %v", i, dup, err)
				return
			}
			mu.Lock()
			seqs = append(seqs, m.Seq)
			mu.Unlock()
		})
	}
	wg.Wait()
	slices.Sort(seqs)
	for i, seq := range seqs {
		if seq != int64(i+1) {
			t.Fatalf("seqs = %v", seqs)
		}
	}
	if c, err := s.Conv(context.Background(), conv); err != nil || c.MaxSeq != 50 || len(seqs) != 50 {
		t.Errorf("conv = %+v, %v；%d 条", c, err, len(seqs))
	}
}

// 验收：同一消息 ID 发 3 次（含并发）只入库一次、序号相同；回滚的序号不留空洞。
func TestAppendDuplicateID(t *testing.T) {
	ctx := context.Background()
	s := NewStore(mysqltest.New(t))
	conv := newGroup(t, s, 1, 2)
	first, dup, err := s.Append(ctx, textMsg(conv, 1, testID(1)), nil, nil)
	if err != nil || dup || first.Seq != 1 {
		t.Fatalf("first = %+v, %v, %v", first, dup, err)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			m, dup, err := s.Append(ctx, textMsg(conv, 1, testID(1)), nil, nil)
			if err != nil || !dup || m.Seq != 1 || m.SenderID != 1 || string(m.Content) == "" {
				t.Errorf("resend = %+v, %v, %v", m, dup, err)
			}
		})
	}
	wg.Wait()
	other := newGroup(t, s, 2, 1)
	if m, dup, err := s.Append(ctx, textMsg(other, 2, testID(1)), nil, nil); err != nil || !dup || m.ConvID != conv {
		t.Errorf("别的会话用同一 ID = %+v, %v, %v；应返回已有的那条，由调用方判冲突", m, dup, err)
	}
	if m, _, err := s.Append(ctx, textMsg(conv, 2, testID(2)), nil, nil); err != nil || m.Seq != 2 {
		t.Errorf("next = %+v, %v；重复发送不应占用序号", m, err)
	}
}

func TestAppendMentionsAndErrors(t *testing.T) {
	ctx := context.Background()
	s := NewStore(mysqltest.New(t))
	conv := newGroup(t, s, 1, 2, 3)
	if _, _, err := s.Append(ctx, textMsg(conv, 1, testID(1)), []int64{2, 9}, nil); err != nil {
		t.Fatal(err)
	}
	m2, _ := s.Member(ctx, conv, 2)
	m3, _ := s.Member(ctx, conv, 3)
	if m2.MentionSeq != 1 || m3.MentionSeq != 0 || m2.Status != protocol.ConvStatusActive || m2.LeftSeq != 0 {
		t.Errorf("members = %+v %+v", m2, m3)
	}
	if ids, err := s.ActiveMembers(ctx, conv); err != nil || !slices.Equal(ids, []int64{1, 2, 3}) {
		t.Errorf("ActiveMembers = %v, %v", ids, err)
	}
	if _, _, err := s.Append(ctx, textMsg(404, 1, testID(2)), nil, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的会话 = %v", err)
	}
	if _, err := s.Member(ctx, conv, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("不是成员 = %v", err)
	}
	direct := Conv{Type: protocol.ConvTypeDirect, DirectKey: "1:2", CreatedAt: t0}
	if _, err := s.CreateConv(ctx, direct, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateConv(ctx, direct, nil); !errors.Is(err, ErrDuplicate) {
		t.Errorf("重复的单聊 = %v", err)
	}
}
