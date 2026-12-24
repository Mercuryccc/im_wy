package im

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

// 以应用身份发消息和撤回（公告助手、系统通知；开放接口也用它）。

// AppSender 以应用身份写消息。im-server 和 im-worker 都能用：要推送的记在 message_pushes 里，由 im-server 的 RunPushes 推。
type AppSender struct {
	store *Store
	now   func() time.Time
	clock hlcClock
}

// NewAppSender 返回 AppSender；now 为 nil 时用 time.Now。
func NewAppSender(store *Store, now func() time.Time) *AppSender {
	if now == nil {
		now = time.Now
	}
	return &AppSender{store: store, now: now}
}

// AppMessage 是一条以应用身份发给个人的消息。
type AppMessage struct {
	ID      MsgID // 由调用方定，同一 ID 只写一次：重试时用同一个（KeyedMsgID）
	AppID   int64
	UserID  int64
	Kind    string
	Content json.RawMessage
	Text    string // 检索用的文字
	// With 在写消息的同一事务里调用，返回错误时整个事务回滚；可空。
	With func(ctx context.Context, q *db.Queries, m Message) error
}

// Card 把 m 的内容设为卡片。
func (m AppMessage) Card(c protocol.CardContent) (AppMessage, error) {
	var err error
	m.Kind, m.Text = protocol.MsgKindCard, c.Title
	m.Content, err = json.Marshal(c)
	return m, err
}

// KeyedMsgID 是由时间和 key 算出的消息 ID：两者都相同时每次得到同一个，重试不会重复发。算法是公开的，key 里要有外人不知道的
// 部分（投递任务时生成的随机串）：能算出 ID 的人可以抢先用它发别的消息。
func KeyedMsgID(at time.Time, key string) MsgID {
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(at.UnixMilli())<<16) //nolint:gosec // 毫秒时间不会是负数
	return keyedMsgID(ms[:6], []byte(key))
}

func keyedMsgID(ms, key []byte) MsgID {
	h := sha256.Sum256(key)
	var id MsgID
	copy(id[:6], ms)
	copy(id[6:], h[:10])
	id[6] = 0x70 | id[6]&0x0f
	id[8] = 0x80 | id[8]&0x3f
	return id
}

// appKey 是应用会话的 direct_key：每人与每个应用一个（AI 助手除外，一人可以有多个对话，不设）。
func appKey(appID, userID int64) string { return fmt.Sprintf("app:%d:%d", appID, userID) }

// Send 把消息写进此人与应用的会话，第一次时新建会话。这个 ID 已经写过时什么也不做，返回原来那条；被别的消息占用时换一个再发。
func (a *AppSender) Send(ctx context.Context, am AppMessage) (Message, error) {
	m := Message{ID: am.ID, SenderKind: protocol.SenderApp, SenderID: am.AppID, Kind: am.Kind, Content: am.Content, ContentText: am.Text,
		Origin: protocol.MsgOriginOnline, prepare: addPush}
	write := func(q *db.Queries) error {
		id, err := q.DirectConvID(ctx, nullStr(appKey(am.AppID, am.UserID)))
		if errors.Is(err, sql.ErrNoRows) {
			now := a.now().UTC().Truncate(time.Millisecond)
			id, err = createConv(ctx, q, Conv{Type: protocol.ConvTypeApp, DirectKey: appKey(am.AppID, am.UserID), PeerAppID: am.AppID, CreatedAt: now},
				[]Member{{UserID: am.UserID, Role: protocol.ConvRoleMember, JoinedAt: now}})
		}
		if err != nil {
			return err
		}
		m.ConvID = id
		if err := appendMsg(ctx, q, &m, nil, a.stamp); err != nil {
			return err
		}
		if err := a.store.changed(ctx, q, m); err != nil || am.With == nil {
			return err
		}
		return am.With(ctx, q, m)
	}
	err := a.store.inTx(ctx, write)
	if errors.Is(err, ErrDuplicate) { // 同时发的另一条先建好了会话
		err = a.store.inTx(ctx, write)
	}
	if mysql.IsDuplicateKey(err) {
		old, ferr := a.store.MessageByID(ctx, am.ID)
		if ferr != nil {
			return Message{}, errors.Join(err, ferr)
		}
		sent, ferr := a.sent(ctx, old, am)
		if ferr != nil {
			return Message{}, errors.Join(err, ferr)
		}
		if sent {
			return old, nil
		}
		slog.WarnContext(ctx, "应用消息的 ID 被别的消息占用，换一个再发", "msg_id", am.ID.String(), "used_by", old.SenderKind, "sender_id", old.SenderID,
			"app_id", am.AppID, "user_id", am.UserID)
		am.ID = NewMsgID(a.now())
		return a.Send(ctx, am)
	}
	return m, err
}

// sent 报告 old 是不是这个应用发给此人的，也就是 am 已经写过。
func (a *AppSender) sent(ctx context.Context, old Message, am AppMessage) (bool, error) {
	if old.SenderKind != protocol.SenderApp || old.SenderID != am.AppID {
		return false, nil
	}
	id, err := a.store.q.DirectConvID(ctx, nullStr(appKey(am.AppID, am.UserID)))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return id == old.ConvID, err
}

// Recall 撤回本应用发的一条消息，不限时间；已经撤回过（包括群主、群管理员撤回的）时什么也不做。不是本应用发的返回 ErrNotFound。
func (a *AppSender) Recall(ctx context.Context, appID int64, id MsgID) error {
	m, err := a.store.MessageByID(ctx, id)
	if err != nil {
		return err
	}
	if m.SenderKind != protocol.SenderApp || m.SenderID != appID {
		return ErrNotFound
	}
	now := a.now()
	ev, err := systemMsg(now, protocol.SystemContent{Event: protocol.SysEventRecall, ActorID: appID, ActorKind: protocol.SenderApp,
		MsgID: m.ID.String(), MsgSenderID: m.SenderID, MsgSenderKind: m.SenderKind})
	if err != nil {
		return err
	}
	ev.prepare = addPush
	_, _, err = a.store.Recall(ctx, m, protocol.SenderApp, appID, now.UTC().Truncate(time.Millisecond), ev, a.stamp)
	return err
}

func (a *AppSender) stamp(m *Message) {
	now := a.now()
	m.HLC, m.CreatedAt = a.clock.next(now), now.UTC().Truncate(time.Millisecond)
}
