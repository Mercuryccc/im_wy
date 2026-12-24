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

// 以应用身份发消息和撤回（公告助手、系统通知；开放接口也用它），以群机器人身份发消息。

// UpdateCard 的错误。
var (
	ErrNotCard  = errors.New("im: 不是卡片")
	ErrRecalled = errors.New("im: 消息已撤回")
)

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

// AppMessage 是一条以应用身份发给个人或群的消息，UserID、GroupID 填一个；群机器人发的填 RobotID 和 GroupID。
// 能不能发给这个人、这个群由调用方检查。
type AppMessage struct {
	ID       MsgID // 由调用方定，同一 ID 只写一次：重试时用同一个（KeyedMsgID）
	AppID    int64
	RobotID  int64
	UserID   int64
	GroupID  int64 // 群的会话 ID；AI 助手回答时是 AI 对话的
	Kind     string
	Content  json.RawMessage
	Text     string  // 检索用的文字
	Mentions []int64 // 内容里 @ 的人，记到他们的成员记录上
	AI       *protocol.AIMessageMeta
	Pushed   bool // 写好以后调用方自己马上推送，不用 RunPushes 推
	// Prepare 在写入之前、在同一事务里调用，可以改 m.Content（为消息里的文件新建记录、写回 ID）；可空。
	Prepare func(ctx context.Context, q *db.Queries, m *Message) error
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

// sender 是消息的发送者。
func (am AppMessage) sender() (kind string, id int64) {
	if am.RobotID != 0 {
		return protocol.SenderRobot, am.RobotID
	}
	return protocol.SenderApp, am.AppID
}

// conv 返回消息要写进的会话；此人与应用还没有会话时返回 sql.ErrNoRows。
func (am AppMessage) conv(ctx context.Context, q *db.Queries) (int64, error) {
	if am.GroupID != 0 {
		return am.GroupID, nil
	}
	return q.DirectConvID(ctx, nullStr(appKey(am.AppID, am.UserID)))
}

// Send 把消息写进群，或此人与应用的会话（第一次时新建）。这个 ID 已经写过时什么也不做，返回原来那条；被别的消息占用时换一个再发。
func (a *AppSender) Send(ctx context.Context, am AppMessage) (Message, error) {
	m := Message{ID: am.ID, Kind: am.Kind, Content: am.Content, ContentText: searchText(am.Text), Origin: protocol.MsgOriginOnline, AI: am.AI}
	m.SenderKind, m.SenderID = am.sender()
	m.prepare = func(ctx context.Context, q *db.Queries, m *Message) error {
		if am.Prepare != nil {
			if err := am.Prepare(ctx, q, m); err != nil {
				return err
			}
		}
		if am.Pushed {
			return nil
		}
		return addPush(ctx, q, m)
	}
	write := func(q *db.Queries) error {
		id, err := am.conv(ctx, q)
		if errors.Is(err, sql.ErrNoRows) {
			now := a.now().UTC().Truncate(time.Millisecond)
			id, err = createConv(ctx, q, Conv{Type: protocol.ConvTypeApp, DirectKey: appKey(am.AppID, am.UserID), PeerAppID: am.AppID, CreatedAt: now},
				[]Member{{UserID: am.UserID, Role: protocol.ConvRoleMember, JoinedAt: now}})
		}
		if err != nil {
			return err
		}
		m.ConvID = id
		if err := appendMsg(ctx, q, &m, am.Mentions, a.stamp); err != nil {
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
			"app_id", am.AppID, "robot_id", am.RobotID, "user_id", am.UserID, "group_id", am.GroupID)
		am.ID = NewMsgID(a.now())
		return a.Send(ctx, am)
	}
	return m, err
}

// sent 报告 old 是不是这个应用（或机器人）发给此人、此群的，也就是 am 已经写过。
func (a *AppSender) sent(ctx context.Context, old Message, am AppMessage) (bool, error) {
	if kind, id := am.sender(); old.SenderKind != kind || old.SenderID != id {
		return false, nil
	}
	id, err := am.conv(ctx, a.store.q)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return id == old.ConvID, err
}

// Message 返回本应用发的一条消息；没有这条或不是它发的返回 ErrNotFound。
func (a *AppSender) Message(ctx context.Context, appID int64, id MsgID) (Message, error) {
	m, err := a.store.MessageByID(ctx, id)
	if err == nil && (m.SenderKind != protocol.SenderApp || m.SenderID != appID) {
		err = ErrNotFound
	}
	return m, err
}

// Recall 撤回本应用发的一条消息，不限时间；已经撤回过（包括群主、群管理员撤回的）时什么也不做。不是本应用发的返回 ErrNotFound。
func (a *AppSender) Recall(ctx context.Context, appID int64, id MsgID) error {
	m, err := a.Message(ctx, appID, id)
	if err != nil {
		return err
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

// UpdateCard 把本应用发的卡片整体换成 c，序号和时间不变。返回换好的消息和要通知的人（在会话中的成员）；推送由调用方做。
// 没有这条或不是它发的返回 ErrNotFound，不是卡片返回 ErrNotCard，已撤回的返回 ErrRecalled。
func (a *AppSender) UpdateCard(ctx context.Context, appID int64, id MsgID, c protocol.CardContent) (Message, []int64, error) {
	m, err := a.Message(ctx, appID, id)
	switch {
	case err != nil:
		return Message{}, nil, err
	case m.Kind != protocol.MsgKindCard:
		return Message{}, nil, ErrNotCard
	}
	if m.Content, err = json.Marshal(c); err != nil {
		return Message{}, nil, err
	}
	m.ContentText = c.Title
	err = a.store.inTx(ctx, func(q *db.Queries) error {
		if now, err := q.LockMessage(ctx, id[:]); err != nil { // 免得和撤回撞上
			return notFound(err)
		} else if now.RecalledAt.Valid {
			return ErrRecalled
		}
		if err := q.SetMessageContent(ctx, db.SetMessageContentParams{Content: m.Content, ContentText: m.ContentText, ConvID: m.ConvID, Seq: m.Seq}); err != nil {
			return err
		}
		return a.store.changed(ctx, q, m)
	})
	if err != nil {
		return Message{}, nil, err
	}
	members, err := a.store.ActiveMembers(ctx, m.ConvID)
	return m, members, err
}

func (a *AppSender) stamp(m *Message) {
	now := a.now()
	m.HLC, m.CreatedAt = a.clock.next(now), now.UTC().Truncate(time.Millisecond)
}
