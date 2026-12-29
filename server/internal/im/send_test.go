package im

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// fakeDir：hidden[{a, b}] 表示 a 看不到 b；404 不存在。
type fakeDir struct {
	hidden   map[[2]int64]bool
	disabled map[int64]bool
}

func (f fakeDir) CanSee(_ context.Context, a, b int64) (bool, error) {
	return !f.hidden[[2]int64{a, b}], nil
}
func (f fakeDir) Users(_ context.Context, ids []int64) (map[int64]Person, error) {
	out := map[int64]Person{}
	for _, id := range ids {
		if id != 404 {
			out[id] = Person{Name: "用户" + strconv.FormatInt(id, 10), Disabled: f.disabled[id]}
		}
	}
	return out, nil
}

type pushRec struct {
	users  []int64
	t      string
	msg    protocol.Message
	d      any
	except *gateway.Conn
}

type fakePusher struct {
	mu      sync.Mutex
	pushes  []pushRec
	watched []watchRec
	online  map[int64]bool // Push 时算作有在线终端的用户
}

// watchRec 是一次 PushWatchers：build 留着由测试按收件人调用。
type watchRec struct {
	conv  int64
	t     string
	build func(int64) (any, bool)
}

func (p *fakePusher) PushWatchers(conv int64, t string, build func(int64) (any, bool)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watched = append(p.watched, watchRec{conv, t, build})
}

func (p *fakePusher) Push(users []int64, t string, d any, except *gateway.Conn) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, _ := d.(protocol.Message)
	p.pushes = append(p.pushes, pushRec{slices.Clone(users), t, m, d, except})
	n := 0
	for _, u := range users {
		if p.online[u] {
			n++
		}
	}
	return n
}

// denyLimiter 总是说超过了，记下按什么限的。
type denyLimiter struct{ got string }

func (l *denyLimiter) AllowN(ctx context.Context, name, subject string, lim kv.Limit, _ int, now time.Time) (bool, time.Duration, error) {
	return l.Allow(ctx, name, subject, lim, now)
}

func (*denyLimiter) Refund(context.Context, string, string, kv.Limit, time.Time) error { return nil }

func (l *denyLimiter) Allow(_ context.Context, name, subject string, lim kv.Limit, _ time.Time) (bool, time.Duration, error) {
	l.got = fmt.Sprintf("%s %s %d 次 / %v", name, subject, lim.Count, lim.Per)
	return false, 1500 * time.Millisecond, nil
}

type sendEnv struct {
	conn *sql.DB
	svc  *Service
	push *fakePusher
	dir  fakeDir
	disk *file.Disk // withFiles 填
}

func newSendEnv(t *testing.T) *sendEnv {
	conn := mysqltest.New(t)
	e := &sendEnv{conn: conn, push: &fakePusher{}, dir: fakeDir{hidden: map[[2]int64]bool{}, disabled: map[int64]bool{}}}
	e.svc = New(Config{Store: NewStore(conn), Directory: e.dir, Pusher: e.push, Settings: settings.New(conn),
		Now: func() time.Time { return t0 }})
	return e
}

// set 改后台的消息与文件设置，写进 settings 表，下一次操作就该按新值。
func (e *sendEnv) set(t *testing.T, change func(*protocol.AdminMessageSettings)) {
	t.Helper()
	st := settings.New(e.conn)
	v, err := st.MessageSettings(context.Background())
	if err == nil {
		change(&v)
		_, err = st.SetMessages(context.Background(), 1, v)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (e *sendEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *sendEnv) send(uid, conv int64, n int, kind, content string) (*protocol.MsgSendResponse, error) {
	return e.svc.Send(context.Background(), gateway.Identity{UserID: uid, DeviceID: "dv_" + strconv.FormatInt(uid, 10)},
		protocol.MsgSendRequest{ID: testID(n).String(), ConvID: conv, Kind: kind, Content: json.RawMessage(content)}, nil)
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Body.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func TestSendGroup(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	conv := newGroup(t, e.svc.store, 1, 2, 3)
	r, err := e.send(2, conv, 1, "text", `{"text":"你好，第一条","mentions":[3,3,2]}`)
	if err != nil || r.Seq != 1 || string(r.Content) != `{"text":"你好，第一条","mentions":[2,3]}` {
		t.Fatalf("send = %+v %s, %v", r, r.Content, err)
	}
	p := e.push.pushes[0]
	if !slices.Equal(p.users, []int64{1, 2, 3}) || p.t != protocol.FrameMsgPush || p.msg.Seq != 1 || p.msg.SenderID != 2 {
		t.Errorf("push = %+v", p)
	}
	// 验收：同一 ID 重发只入库一次、序号相同、不再推送；别人用同一 ID 是冲突。
	for range 2 {
		if again, err := e.send(2, conv, 1, "text", `{"text":"改了也不算"}`); err != nil || again.Seq != 1 || again.HLC != r.HLC {
			t.Errorf("resend = %+v, %v", again, err)
		}
	}
	_, err = e.send(3, conv, 1, "text", `{"text":"x"}`)
	wantCode(t, err, protocol.CodeConflict)
	if len(e.push.pushes) != 1 {
		t.Errorf("重发不应再推送：%d 次", len(e.push.pushes))
	}
	if m, _ := e.svc.store.Member(ctx, conv, 3); m.MentionSeq != 1 {
		t.Errorf("被 @ 的人 mention_seq = %d", m.MentionSeq)
	}
	if m, _ := e.svc.store.Member(ctx, conv, 2); m.MentionSeq != 0 || m.ReadSeq != 0 {
		t.Errorf("发送者 @ 自己不记 mention_seq、发消息不推进 read_seq：%+v", m)
	}

	r, err = e.send(3, conv, 2, "text", `{"text":"收到","quote":{"msg_id":"`+testID(1).String()+`","summary":"伪造"}}`)
	if err != nil || !strings.Contains(string(r.Content), `"quote":{"msg_id":"`+testID(1).String()+`","seq":1,"sender_kind":"user","sender_id":2,"kind":"text","summary":"你好，第一条"}`) {
		t.Errorf("quote = %s, %v", r.Content, err)
	}
	other := newGroup(t, e.svc.store, 3, 4)
	_, err = e.send(3, other, 3, "text", `{"text":"x","quote":{"msg_id":"`+testID(1).String()+`"}}`)
	wantCode(t, err, protocol.CodeInvalidRequest)

	// @所有人：普通成员不能用；群主用了全体（除本人）记 mention_seq。
	_, err = e.send(2, conv, 4, "text", `{"text":"大家好","mention_all":true}`)
	wantCode(t, err, protocol.CodeForbidden)
	if r, err := e.send(1, conv, 5, "text", `{"text":"大家好","mention_all":true}`); err != nil {
		t.Fatal(err)
	} else if m, _ := e.svc.store.Member(ctx, conv, 2); m.MentionSeq != r.Seq {
		t.Errorf("@所有人后 mention_seq = %d", m.MentionSeq)
	}

	for _, c := range []struct {
		uid         int64
		kind, body  string
		code, field string
	}{
		{2, "text", `{"text":"` + strings.Repeat("长", 5001) + `"}`, protocol.CodeInvalidRequest, "too_long"},
		{2, "text", `{"text":""}`, protocol.CodeInvalidRequest, "required"},
		{2, "text", `{"text":"x","mentions":[9]}`, protocol.CodeInvalidRequest, "not_member"},
		{2, "text", `{"text":"x","mention_apps":[1]}`, protocol.CodeInvalidRequest, "unsupported"}, // 没接 AI
		{2, "markdown", `{"text":"x"}`, protocol.CodeInvalidRequest, "invalid"},
		{2, "image", `{"file":{"id":1},"width":1,"height":1}`, protocol.CodeNotFound, ""}, // 没接文件模块
		{9, "text", `{"text":"x"}`, protocol.CodeNotFound, ""},
	} {
		_, err := e.send(c.uid, conv, 100, c.kind, c.body)
		var ae *Error
		if !errors.As(err, &ae) || ae.Body.Code != c.code || !strings.Contains(jsonString(ae.Body.Details), c.field) {
			t.Errorf("%s %s = %v %+v", c.kind, c.body, err, ae)
		}
	}

	e.exec(t, "UPDATE conversations SET mute_all = TRUE WHERE id = ?", conv)
	_, err = e.send(2, conv, 101, "text", `{"text":"x"}`)
	wantCode(t, err, protocol.CodeConvMuted)
	if _, err := e.send(1, conv, 102, "text", `{"text":"群主照常发"}`); err != nil {
		t.Error(err)
	}
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 3 WHERE conv_id = ? AND user_id = 3", conv)
	_, err = e.send(3, conv, 103, "text", `{"text":"x"}`)
	wantCode(t, err, protocol.CodeNotMember)
}

func jsonString(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestSendDirect(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	conv, err := e.svc.store.CreateConv(ctx, Conv{Type: protocol.ConvTypeDirect, DirectKey: "1:2", CreatedAt: t0},
		[]Member{{UserID: 1, Role: protocol.ConvRoleMember, JoinedAt: t0}, {UserID: 2, Role: protocol.ConvRoleMember, JoinedAt: t0}})
	if err != nil {
		t.Fatal(err)
	}
	e.dir.hidden[[2]int64{1, 2}] = true // 1 看不到 2，但 2 看得到 1：照常发
	if _, err := e.send(1, conv, 1, "text", `{"text":"在吗"}`); err != nil {
		t.Fatal(err)
	}
	_, err = e.send(1, conv, 2, "text", `{"text":"x","mentions":[2]}`)
	wantCode(t, err, protocol.CodeInvalidRequest)
	e.dir.hidden[[2]int64{2, 1}] = true
	_, err = e.send(1, conv, 3, "text", `{"text":"x"}`)
	wantCode(t, err, protocol.CodeForbidden)
	e.dir.disabled[2] = true
	_, err = e.send(1, conv, 4, "text", `{"text":"x"}`)
	wantCode(t, err, protocol.CodeConvPeerDisabled)
}

// 互相看不到的人在同一个普通群里照常收发、补拉；从群成员发起单聊仍按规则，看不到就不行。
func TestSendGroupHidden(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 3, 1, 2)
	e.dir.hidden[[2]int64{1, 2}], e.dir.hidden[[2]int64{2, 1}] = true, true
	for i, uid := range []int64{1, 2} {
		if _, err := e.send(uid, g, i+1, "text", fmt.Sprintf(`{"text":"我是 %d"}`, uid)); err != nil {
			t.Fatal(err)
		}
		if ps := e.push.pushes; len(ps) != i+1 || !slices.Equal(slices.Sorted(slices.Values(ps[i].users)), []int64{1, 2, 3}) {
			t.Errorf("%d 发的推给了 %+v", uid, ps)
		}
		r, err := e.svc.SyncMsgs(ctx, 3-uid, protocol.SyncMsgsRequest{ConvID: g})
		if err != nil || len(r.Items) != i+1 || r.Items[i].SenderID != uid {
			t.Errorf("对方补拉到 %+v %v", r, err)
		}
		_, _, err = e.svc.Direct(ctx, uid, 3-uid)
		wantCode(t, err, protocol.CodeNotFound)
	}
}

// 同一会话并发发送时，HLC 的顺序和序号一致；超过每秒 20 条时 rate_limited。
func TestSendOrderAndRate(t *testing.T) {
	e := newSendEnv(t)
	e.svc.now = time.Now
	conv := newGroup(t, e.svc.store, 1, 2)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := e.send(1, conv, i+1, "text", `{"text":"并发"}`); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	slices.SortFunc(e.push.pushes, func(a, b pushRec) int { return cmp.Compare(a.msg.Seq, b.msg.Seq) })
	for i := 1; i < len(e.push.pushes); i++ {
		a, _ := strconv.ParseInt(e.push.pushes[i-1].msg.HLC, 10, 64)
		b, _ := strconv.ParseInt(e.push.pushes[i].msg.HLC, 10, 64)
		if a >= b {
			t.Fatalf("seq %d 的 HLC %d 不大于前一条的 %d", e.push.pushes[i].msg.Seq, b, a)
		}
	}
	deny := &denyLimiter{}
	e.svc.limiter = deny
	_, err := e.send(1, conv, 99, "text", `{"text":"x"}`)
	wantCode(t, err, protocol.CodeRateLimited)
	if ae := (*Error)(nil); !errors.As(err, &ae) || ae.Body.Details["retry_after"] != 2 || deny.got != "msg.send 1 20 次 / 1s" {
		t.Errorf("retry_after = %v，%s", err, deny.got)
	}
}

func TestHelpers(t *testing.T) {
	var c hlcClock
	a := c.next(t0)
	b := c.next(t0.Add(-time.Second)) // 时钟回拨也递增
	if a != t0.UnixMilli()<<16 || b != a+1 {
		t.Errorf("hlc = %d %d", a, b)
	}
	if directPeer("12:345", 345) != 12 || directPeer("12:345", 12) != 345 || directPeer("5:5", 5) != 5 {
		t.Error("directPeer")
	}
	if truncate("一二三四", 2) != "一二" || truncate("ab", 5) != "ab" {
		t.Error("truncate")
	}
	recalled := t0
	for _, c := range []struct {
		m    Message
		want string
	}{
		{Message{Kind: "text", ContentText: strings.Repeat("字", 60)}, strings.Repeat("字", 50)},
		{Message{Kind: "image"}, "[图片]"},
		{Message{Kind: "file", Content: json.RawMessage(`{"file":{"id":3,"name":"方案.docx"}}`)}, "[文件] 方案.docx"},
		{Message{Kind: "link", ContentText: "周报"}, "[链接] 周报"},
		{Message{Kind: "card", ContentText: "磁盘告警"}, "[卡片] 磁盘告警"},
		{Message{Kind: "markdown", ContentText: "# 正常", Content: json.RawMessage(`{"title":"日报","text":"# 正常"}`)}, "日报"},
		{Message{Kind: "markdown", ContentText: "# 正常", Content: json.RawMessage(`{"text":"# 正常"}`)}, "# 正常"},
		{Message{Kind: "text", ContentText: "x", RecalledAt: &recalled}, ""},
	} {
		if got := summary(c.m); got != c.want {
			t.Errorf("summary(%+v) = %q", c.m, got)
		}
	}
	if !visible(Member{JoinedSeq: 3}, 4) || visible(Member{JoinedSeq: 3}, 3) || visible(Member{LeftSeq: 5}, 6) {
		t.Error("visible")
	}
}
