// Package im 是会话和消息（docs/api/ws.md、docs/api/http/convs.md、docs/api/messages.md）：
// 会话与成员、消息写入和推送、会话列表。权威数据只在 MySQL。
package im

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

var (
	// ErrNotFound 是记录不存在。
	ErrNotFound = errors.New("im: not found")
	// ErrDuplicate 是唯一键冲突，例如两人之间的单聊已经有了。
	ErrDuplicate = errors.New("im: duplicate")
)

// Conv 是一个会话。可空的列取零值：没有群主、应用、部门时为 0，direct_key 为空字符串。
type Conv struct {
	ID        int64
	Type      string
	DirectKey string
	Name      string
	OwnerID   int64
	PeerAppID int64
	DeptID    int64
	MuteAll   bool
	Title     string
	MaxSeq    int64
	CreatedAt time.Time
	// NoticeText 是群公告，空表示没有；NoticeBy、NoticeAt 是最后修改人和时间。
	NoticeText string
	NoticeBy   int64
	NoticeAt   *time.Time
}

// Member 是一个会话成员。LeftSeq 为 0 表示还在会话中（离开总会产生一条 system 消息，序号至少为 1）。
type Member struct {
	ConvID     int64
	UserID     int64
	Role       string
	Status     string
	JoinedSeq  int64
	JoinedAt   time.Time
	ReadSeq    int64
	MentionSeq int64
	Pinned     bool
	Muted      bool
	HiddenSeq  int64
	LeftSeq    int64
	LeftAt     *time.Time
	LeftName   string // 离开时的群名；加这一列以前离开的为空
}

// Message 是一条消息。Seq 由 Append 分配。
type Message struct {
	ConvID         int64
	Seq            int64
	ID             MsgID
	SenderKind     string
	SenderID       int64
	SenderDeviceID string
	Kind           string
	Content        json.RawMessage
	ContentText    string
	HLC            int64
	CreatedAt      time.Time
	Origin         string
	RecalledAt     *time.Time
	RecalledBy     int64
	RecalledByKind string
	AI             *protocol.AIMessageMeta // AI 生成的内容才有
	prepare        prepareFunc             // 写入前在同一事务里调用，见 fileContent
}

// Store 是 im 的 MySQL 存取。
type Store struct {
	conn *sql.DB
	q    *db.Queries

	// OnChange 在写入或撤回消息的事务里调用（服务端搜索据此安排建索引），返回错误时整个事务回滚；可空。只在启动时设。
	// system 消息不调用。
	OnChange func(ctx context.Context, q *db.Queries, m Message) error
}

func (s *Store) changed(ctx context.Context, q *db.Queries, m Message) error {
	if s.OnChange == nil {
		return nil
	}
	return s.OnChange(ctx, q, m)
}

// NewStore 返回用连接池 conn 的 Store。
func NewStore(conn *sql.DB) *Store { return &Store{conn: conn, q: db.New(conn)} }

// inTx 在一个事务里运行 fn；fn 出错时回滚。
func (s *Store) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务：%w", err)
	}
	if err := fn(s.q.WithTx(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务：%w", err)
	}
	return nil
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func nullInt(v int64) sql.NullInt64   { return sql.NullInt64{Int64: v, Valid: v != 0} }
func nullStr(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

// Conv 返回会话；不存在时返回 ErrNotFound。
func (s *Store) Conv(ctx context.Context, id int64) (Conv, error) {
	r, err := s.q.GetConv(ctx, id)
	if err != nil {
		return Conv{}, notFound(err)
	}
	return convFromDB(r), nil
}

func convFromDB(r db.GetConvRow) Conv {
	return Conv{ID: r.ID, Type: r.Type, DirectKey: r.DirectKey.String, Name: r.Name, OwnerID: r.OwnerID.Int64,
		PeerAppID: r.PeerAppID.Int64, DeptID: r.DeptID.Int64, MuteAll: r.MuteAll, Title: r.Title, MaxSeq: r.MaxSeq,
		CreatedAt: r.CreatedAt.UTC(), NoticeText: r.NoticeText, NoticeBy: r.NoticeUpdatedBy.Int64, NoticeAt: timePtr(r.NoticeUpdatedAt)}
}

// CreateConv 在一个事务里建会话和成员（成员的 ConvID 由这里填），返回会话 ID。direct_key 或 dept_id 已有时返回 ErrDuplicate。
func (s *Store) CreateConv(ctx context.Context, c Conv, members []Member) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(q *db.Queries) error {
		var err error
		id, err = createConv(ctx, q, c, members)
		return err
	})
	return id, err
}

// CreateConvWith 建会话并写入第一条消息（建群时的 group_created），在同一个事务里；返回写入的消息。
func (s *Store) CreateConvWith(ctx context.Context, c Conv, members []Member, first Message, stamp func(*Message)) (Message, error) {
	err := s.inTx(ctx, func(q *db.Queries) error {
		id, err := createConv(ctx, q, c, members)
		if err != nil {
			return err
		}
		first.ConvID = id
		return appendMsg(ctx, q, &first, nil, stamp)
	})
	return first, err
}

func createConv(ctx context.Context, q *db.Queries, c Conv, members []Member) (int64, error) {
	id, err := q.CreateConv(ctx, db.CreateConvParams{Type: c.Type, DirectKey: nullStr(c.DirectKey), Name: c.Name,
		OwnerID: nullInt(c.OwnerID), PeerAppID: nullInt(c.PeerAppID), DeptID: nullInt(c.DeptID),
		CreatedAt: c.CreatedAt, UpdatedAt: c.CreatedAt})
	if mysql.IsDuplicateKey(err) {
		return 0, ErrDuplicate
	}
	if err != nil {
		return 0, err
	}
	for _, m := range members {
		if err := q.AddMember(ctx, db.AddMemberParams{ConvID: id, UserID: m.UserID, Role: m.Role,
			JoinedSeq: m.JoinedSeq, JoinedAt: m.JoinedAt}); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// DirectConv 按 direct_key 找单聊或文件传输助手；没有时返回 ErrNotFound。
func (s *Store) DirectConv(ctx context.Context, key string) (int64, error) {
	id, err := s.q.DirectConvID(ctx, nullStr(key))
	return id, notFound(err)
}

// SharesConv 报告 a 和 b 现在同在某个会话里：同在一个群（已离开的不算），或 b 在和 a 的单聊里发过消息。
// 实现 org.Convs：看不到的人，同在会话里时资料卡只显示姓名。
func (s *Store) SharesConv(ctx context.Context, a, b int64) (bool, error) {
	if ok, err := s.q.SharesGroup(ctx, db.SharesGroupParams{UserA: a, UserB: b}); err != nil || ok {
		return ok, err
	}
	id, err := s.DirectConv(ctx, directKey(a, b))
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.q.SentInConv(ctx, db.SentInConvParams{ConvID: id, SenderID: b})
}

// DeptGroups 返回 userID 在其中的部门群：部门 ID → 会话 ID。实现 org.Convs。
func (s *Store) DeptGroups(ctx context.Context, userID int64) (map[int64]int64, error) {
	rows, err := s.q.DeptGroups(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.DeptID.Int64] = r.ID
	}
	return out, nil
}

// directKey 是单聊的 direct_key：较小的用户 ID:较大的用户 ID；文件传输助手两边相同。
func directKey(a, b int64) string {
	return strconv.FormatInt(min(a, b), 10) + ":" + strconv.FormatInt(max(a, b), 10)
}

// Member 返回成员记录（含已离开的）；从没加入过时返回 ErrNotFound。
func (s *Store) Member(ctx context.Context, convID, userID int64) (Member, error) {
	r, err := s.q.GetMember(ctx, db.GetMemberParams{ConvID: convID, UserID: userID})
	if err != nil {
		return Member{}, notFound(err)
	}
	return Member{ConvID: r.ConvID, UserID: r.UserID, Role: r.Role, Status: r.Status, JoinedSeq: r.JoinedSeq,
		JoinedAt: r.JoinedAt.UTC(), ReadSeq: r.ReadSeq, MentionSeq: r.MentionSeq, Pinned: r.Pinned, Muted: r.Muted,
		HiddenSeq: r.HiddenSeq, LeftSeq: r.LeftSeq.Int64, LeftAt: timePtr(r.LeftAt), LeftName: r.LeftName.String}, nil
}

// SetSettings 改本人对会话的设置：只改不为 nil 的字段。
func (s *Store) SetSettings(ctx context.Context, convID, userID int64, pinned, muted *bool, hiddenSeq *int64) error {
	p := db.UpdateMemberSettingsParams{ConvID: convID, UserID: userID}
	if pinned != nil {
		p.Pinned = sql.NullBool{Bool: *pinned, Valid: true}
	}
	if muted != nil {
		p.Muted = sql.NullBool{Bool: *muted, Valid: true}
	}
	if hiddenSeq != nil {
		p.HiddenSeq = sql.NullInt64{Int64: *hiddenSeq, Valid: true}
	}
	return s.q.UpdateMemberSettings(ctx, p)
}

// CommonGroups 返回 a 和 b 都在其中的群：会话 ID 和群名，按群名排序。
func (s *Store) CommonGroups(ctx context.Context, a, b int64) ([]db.CommonGroupsRow, error) {
	return s.q.CommonGroups(ctx, db.CommonGroupsParams{UserA: a, UserB: b})
}

// MarkRead 把成员的已读序号提到 seq；原来不小于 seq 时不变，返回 false。
func (s *Store) MarkRead(ctx context.Context, convID, userID, seq int64) (bool, error) {
	n, err := s.q.MarkRead(ctx, db.MarkReadParams{ReadSeq: seq, ConvID: convID, UserID: userID})
	return n > 0, err
}

// FileMessages 返回序号在 (from, before) 里、没有撤回的文件消息，按序号倒序，最多 n 条。
func (s *Store) FileMessages(ctx context.Context, convID, from, before int64, n int) ([]db.FileMessagesRow, error) {
	return s.q.FileMessages(ctx, db.FileMessagesParams{ConvID: convID, FromSeq: from, BeforeSeq: before, Limit: int32(n)}) //nolint:gosec // n 不超过 201
}

// MemberReads 返回在会话中的成员的已读位置，按用户 ID 排序。
func (s *Store) MemberReads(ctx context.Context, convID int64) ([]protocol.ConvMemberRead, error) {
	rows, err := s.q.MemberReads(ctx, convID)
	out := make([]protocol.ConvMemberRead, len(rows))
	for i, r := range rows {
		out[i] = protocol.ConvMemberRead{UserID: r.UserID, ReadSeq: r.ReadSeq, JoinedSeq: r.JoinedSeq}
	}
	return out, err
}

// MemberList 返回在会话中的成员和角色：群主、群管理员、普通成员，同一角色内按入群先后。
func (s *Store) MemberList(ctx context.Context, convID int64) ([]db.MemberListRow, error) {
	return s.q.MemberList(ctx, convID)
}

// ActiveMembers 返回在会话中的成员 ID，按 ID 排序。
func (s *Store) ActiveMembers(ctx context.Context, convID int64) ([]int64, error) {
	return s.q.ActiveMemberIDs(ctx, convID)
}

// MessageByID 按消息 ID 取消息；不存在时返回 ErrNotFound。
func (s *Store) MessageByID(ctx context.Context, id MsgID) (Message, error) {
	r, err := s.q.GetMessageByID(ctx, id[:])
	if err != nil {
		return Message{}, notFound(err)
	}
	return messageFromDB(r), nil
}

// Recall 把消息 m 标为 by 在 at 撤回的，并在同一事务里追加撤回事件 ev，返回写入的 ev 和 true；
// m 已经撤回过（含并发撤回）时什么也不写，返回 false。
func (s *Store) Recall(ctx context.Context, m Message, byKind string, by int64, at time.Time, ev Message,
	stamp func(*Message)) (Message, bool, error) {
	var done bool
	err := s.inTx(ctx, func(q *db.Queries) error {
		n, err := q.RecallMessage(ctx, db.RecallMessageParams{RecalledAt: sql.NullTime{Time: at, Valid: true},
			RecalledBy: sql.NullInt64{Int64: by, Valid: true}, RecalledByKind: nullStr(byKind), ConvID: m.ConvID, Seq: m.Seq})
		if err != nil || n == 0 {
			return err
		}
		done = true
		if err := s.changed(ctx, q, m); err != nil {
			return err
		}
		ev.ConvID = m.ConvID
		return appendMsg(ctx, q, &ev, nil, stamp)
	})
	return ev, done, err
}

// GroupChange 是一次群资料修改，nil 的字段不改；改公告时同时记修改人 By 和时间 At。
type GroupChange struct {
	Name    *string
	Notice  *string
	MuteAll *bool
	By      int64
	At      time.Time
}

// UpdateGroup 锁住会话行，用 plan 按当前资料算出要改的字段和要追加的 system 消息，在同一事务里写入，
// 返回写入的消息；plan 没给消息时什么也不写。会话不存在时返回 ErrNotFound。
func (s *Store) UpdateGroup(ctx context.Context, convID int64, plan func(Conv) (GroupChange, []Message, error),
	stamp func(*Message)) ([]Message, error) {
	var out []Message
	err := s.inTx(ctx, func(q *db.Queries) error {
		r, err := q.LockConv(ctx, convID)
		if err != nil {
			return notFound(err)
		}
		ch, msgs, err := plan(convFromDB(db.GetConvRow(r)))
		if err != nil || len(msgs) == 0 {
			return err
		}
		p := db.UpdateGroupInfoParams{ID: convID, UpdatedAt: ch.At}
		if ch.Name != nil {
			p.Name = sql.NullString{String: *ch.Name, Valid: true}
		}
		if ch.Notice != nil {
			p.NoticeText = sql.NullString{String: *ch.Notice, Valid: true}
			p.NoticeUpdatedBy = sql.NullInt64{Int64: ch.By, Valid: true}
			p.NoticeUpdatedAt = sql.NullTime{Time: ch.At, Valid: true}
		}
		if ch.MuteAll != nil {
			p.MuteAll = sql.NullBool{Bool: *ch.MuteAll, Valid: true}
		}
		if err := q.UpdateGroupInfo(ctx, p); err != nil {
			return err
		}
		for i := range msgs {
			msgs[i].ConvID = convID
			if err := appendMsg(ctx, q, &msgs[i], nil, stamp); err != nil {
				return err
			}
		}
		out = msgs
		return nil
	})
	return out, err
}

// GroupTx 是锁住会话行之后的一次群变更：在同一事务里改成员、追加 system 消息。
type GroupTx struct {
	ctx   context.Context
	q     *db.Queries
	stamp func(*Message)
	Conv  Conv
	msgs  []Message
}

// InGroupTx 锁住会话行后调 fn，fn 返回错误时整个事务回滚；返回 fn 追加的 system 消息。会话不存在时返回 ErrNotFound。
func (s *Store) InGroupTx(ctx context.Context, convID int64, stamp func(*Message), fn func(*GroupTx) error) ([]Message, error) {
	var out []Message
	err := s.inTx(ctx, func(q *db.Queries) error {
		r, err := q.LockConv(ctx, convID)
		if err != nil {
			return notFound(err)
		}
		t := &GroupTx{ctx: ctx, q: q, stamp: stamp, Conv: convFromDB(db.GetConvRow(r))}
		if err := fn(t); err != nil {
			return err
		}
		out = t.msgs
		return nil
	})
	return out, err
}

// Members 返回在会话中的成员和角色（加锁后读，是最新的）：群主、群管理员、普通成员，同一角色内按入群先后。
func (t *GroupTx) Members() ([]db.MemberListRow, error) {
	return t.q.MemberList(t.ctx, t.Conv.ID)
}

// Disabled 报告此人的账号是不是已停用。到事务结束前他不会被停用，所以交给他的群主，停用时一定看得到、会再转让。
func (t *GroupTx) Disabled(userID int64) (bool, error) {
	status, err := t.q.ShareUserStatus(t.ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return status == "disabled", err
}

// Append 追加一条 system 消息，返回它的序号。
func (t *GroupTx) Append(m Message) (int64, error) {
	m.ConvID = t.Conv.ID
	if err := appendMsg(t.ctx, t.q, &m, nil, t.stamp); err != nil {
		return 0, err
	}
	t.msgs = append(t.msgs, m)
	return m.Seq, nil
}

// Join 让这些人以普通成员加入，可见范围从 joinedSeq 之后算起。
func (t *GroupTx) Join(userIDs []int64, joinedSeq int64, at time.Time) error {
	for _, id := range userIDs {
		if err := t.q.JoinMember(t.ctx, db.JoinMemberParams{ConvID: t.Conv.ID, UserID: id, JoinedSeq: joinedSeq, JoinedAt: at}); err != nil {
			return err
		}
	}
	return nil
}

// Leave 把这些人的状态改为 status（left、removed、dissolved），可见范围到 leftSeq 为止。
func (t *GroupTx) Leave(userIDs []int64, status string, leftSeq int64, at time.Time) error {
	return t.q.LeaveMembers(t.ctx, db.LeaveMembersParams{Status: status, LeftSeq: sql.NullInt64{Int64: leftSeq, Valid: true},
		LeftAt: sql.NullTime{Time: at, Valid: true}, ConvID: t.Conv.ID, UserIds: userIDs})
}

// SetRole 改在会话中的成员的角色。
func (t *GroupTx) SetRole(userIDs []int64, role string) error {
	return t.q.SetMemberRole(t.ctx, db.SetMemberRoleParams{Role: role, ConvID: t.Conv.ID, UserIds: userIDs})
}

// Rename 改群名。
func (t *GroupTx) Rename(name string, at time.Time) error {
	return t.q.UpdateGroupInfo(t.ctx, db.UpdateGroupInfoParams{Name: nullStr(name), UpdatedAt: at, ID: t.Conv.ID})
}

// SetOwner 记下会话的新群主；成员的角色由调用方用 SetRole 一起改。
func (t *GroupTx) SetOwner(userID int64, at time.Time) error {
	return t.q.SetOwner(t.ctx, db.SetOwnerParams{OwnerID: nullInt(userID), UpdatedAt: at, ID: t.Conv.ID})
}

// OwnedGroups 返回 userID 担任群主、还没解散的群。
func (s *Store) OwnedGroups(ctx context.Context, userID int64) ([]int64, error) {
	return s.q.OwnedGroups(ctx, nullInt(userID))
}

// MessagesAfter 返回序号在 (after, upto] 里的消息，按序号升序，最多 n 条。
func (s *Store) MessagesAfter(ctx context.Context, convID, after, upto int64, n int) ([]Message, error) {
	rows, err := s.q.MessagesAfter(ctx, db.MessagesAfterParams{ConvID: convID, AfterSeq: after, Upto: upto, Limit: int32(n)}) //nolint:gosec // n 不超过 201
	return messagesFromDB(rows), err
}

// MessagesBefore 返回序号在 (from, before) 里最近的 n 条，按序号升序。
func (s *Store) MessagesBefore(ctx context.Context, convID, from, before int64, n int) ([]Message, error) {
	rows, err := s.q.MessagesBefore(ctx, db.MessagesBeforeParams{ConvID: convID, FromSeq: from, BeforeSeq: before, Limit: int32(n)}) //nolint:gosec // n 不超过 500
	out := messagesFromDB(rows)
	slices.Reverse(out)
	return out, err
}

// MessagesByIDs 返回本会话里这些 ID 的消息，按序号升序；不在本会话的略过。
func (s *Store) MessagesByIDs(ctx context.Context, convID int64, ids []MsgID) ([]Message, error) {
	return s.MessagesByIDsIn(ctx, convID, -1, math.MaxInt64, ids)
}

// MessagesByIDsIn 和 MessagesByIDs 一样，只取序号在 (from, upto] 内的。
func (s *Store) MessagesByIDsIn(ctx context.Context, convID, from, upto int64, ids []MsgID) ([]Message, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.q.MessagesByIDs(ctx, db.MessagesByIDsParams{ConvID: convID, FromSeq: from, UptoSeq: upto, Ids: rawIDs(ids)})
	return messagesFromDB(rows), err
}

// BriefMessagesByIDs 和 MessagesByIDs 一样，只是聊天记录只有标题：里面的各条可以有几百 KB。
func (s *Store) BriefMessagesByIDs(ctx context.Context, convID int64, ids []MsgID) ([]Message, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.q.BriefMessagesByIDs(ctx, db.BriefMessagesByIDsParams{ConvID: convID, Ids: rawIDs(ids)})
	out := make([]Message, len(rows))
	for i, r := range rows {
		out[i] = messageFromDB(db.Message(r))
	}
	return out, err
}

// TextsBefore 和 MessagesBefore 一样，只是 Content 只留 PlainText 要用的：图片、文件、卡片的内容和聊天记录的标题，其余的看 ContentText。
func (s *Store) TextsBefore(ctx context.Context, convID, from, before int64, n int) ([]Message, error) {
	rows, err := s.q.TextsBefore(ctx, db.TextsBeforeParams{ConvID: convID, FromSeq: from, BeforeSeq: before, Limit: int32(n)}) //nolint:gosec // n 不超过 500
	out := make([]Message, len(rows))
	for i, r := range rows {
		out[len(rows)-1-i] = messageFromDB(db.Message(r))
	}
	return out, err
}

// RecordBytes 返回这些 ID 里、序号在 (from, upto] 内的聊天记录的内容一共多少字节。
func (s *Store) RecordBytes(ctx context.Context, convID, from, upto int64, ids []MsgID) (int64, error) {
	return s.q.RecordBytes(ctx, db.RecordBytesParams{ConvID: convID, FromSeq: from, UptoSeq: upto, Ids: rawIDs(ids)})
}

func rawIDs(ids []MsgID) [][]byte {
	raw := make([][]byte, len(ids))
	for i := range ids {
		raw[i] = ids[i][:]
	}
	return raw
}

// SearchScope 返回本人当前所在的会话：会话 ID → 入群时的序号，能搜到的是序号更大的消息。
func (s *Store) SearchScope(ctx context.Context, userID int64) (map[int64]int64, error) {
	rows, err := s.q.SearchScope(ctx, userID)
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.ConvID] = r.JoinedSeq
	}
	return out, err
}

// SearchableMessages 按库里现在的成员身份和撤回状态复核搜索结果，返回 ids 里 userID 仍能搜到的消息，聊天记录只有标题。
func (s *Store) SearchableMessages(ctx context.Context, userID int64, ids []MsgID) (map[MsgID]Message, error) {
	out := make(map[MsgID]Message, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	raw := make([][]byte, len(ids))
	for i := range ids {
		raw[i] = ids[i][:]
	}
	rows, err := s.q.SearchableMessages(ctx, db.SearchableMessagesParams{UserID: userID, Ids: raw})
	for _, r := range rows {
		m := messageFromDB(db.Message(r))
		out[m.ID] = m
	}
	return out, err
}

func messagesFromDB(rows []db.Message) []Message {
	out := make([]Message, len(rows))
	for i, r := range rows {
		out[i] = messageFromDB(r)
	}
	return out
}

func messageFromDB(r db.Message) Message {
	m := Message{ConvID: r.ConvID, Seq: r.Seq, SenderKind: r.SenderKind, SenderID: r.SenderID,
		SenderDeviceID: r.SenderDeviceID.String, Kind: r.Kind, Content: r.Content, ContentText: r.ContentText, HLC: r.Hlc,
		CreatedAt: r.CreatedAt.UTC(), Origin: r.Origin, RecalledAt: timePtr(r.RecalledAt), RecalledBy: r.RecalledBy.Int64,
		RecalledByKind: r.RecalledByKind.String}
	copy(m.ID[:], r.ID)
	if r.Ai.Valid {
		_ = json.Unmarshal([]byte(r.Ai.String), &m.AI) // 存的就是它编的
	}
	return m
}

// ConvItem 是本人的一个会话：会话、本人的成员记录和本人能看到的最后一条消息（没有消息时为 nil）。
type ConvItem struct {
	Conv   Conv
	Member Member
	Last   *Message
}

// VisibleMax 是本人能看到的最大序号：在会话中时是会话的最大序号，离开了是 left_seq。
func (it ConvItem) VisibleMax() int64 {
	if it.Member.LeftSeq != 0 {
		return it.Member.LeftSeq
	}
	return it.Conv.MaxSeq
}

// UserConvs 返回本人的全部会话（含已离开的）。
func (s *Store) UserConvs(ctx context.Context, userID int64) ([]ConvItem, error) {
	rows, err := s.q.UserConvs(ctx, userID)
	if err != nil {
		return nil, err
	}
	lasts, err := s.q.LastMessages(ctx, userID)
	if err != nil {
		return nil, err
	}
	last := make(map[int64]*Message, len(lasts))
	for _, r := range lasts {
		m := messageFromDB(db.Message(r))
		last[m.ConvID] = &m
	}
	out := make([]ConvItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, ConvItem{
			Conv: convFromDB(db.GetConvRow{ID: r.ID, Type: r.Type, DirectKey: r.DirectKey, Name: r.Name, OwnerID: r.OwnerID,
				PeerAppID: r.PeerAppID, DeptID: r.DeptID, MuteAll: r.MuteAll, Title: r.Title, MaxSeq: r.MaxSeq,
				CreatedAt: r.CreatedAt, NoticeText: r.NoticeText, NoticeUpdatedBy: r.NoticeUpdatedBy, NoticeUpdatedAt: r.NoticeUpdatedAt}),
			Member: Member{ConvID: r.ID, UserID: userID, Role: r.Role, Status: r.Status, JoinedSeq: r.JoinedSeq,
				JoinedAt: r.JoinedAt.UTC(), ReadSeq: r.ReadSeq, MentionSeq: r.MentionSeq, Pinned: r.Pinned, Muted: r.Muted,
				HiddenSeq: r.HiddenSeq, LeftSeq: r.LeftSeq.Int64, LeftAt: timePtr(r.LeftAt), LeftName: r.LeftName.String},
			Last: last[r.ID],
		})
	}
	return out, nil
}

// Message 按序号取消息；不存在时返回 ErrNotFound。
func (s *Store) Message(ctx context.Context, convID, seq int64) (Message, error) {
	r, err := s.q.GetMessage(ctx, db.GetMessageParams{ConvID: convID, Seq: seq})
	if err != nil {
		return Message{}, notFound(err)
	}
	return messageFromDB(r), nil
}

// ConvItem 返回本人的一个会话；会话不存在或本人从没加入过时返回 ErrNotFound。
func (s *Store) ConvItem(ctx context.Context, convID, userID int64) (ConvItem, error) {
	c, err := s.Conv(ctx, convID)
	if err != nil {
		return ConvItem{}, err
	}
	m, err := s.Member(ctx, convID, userID)
	if err != nil {
		return ConvItem{}, err
	}
	it := ConvItem{Conv: c, Member: m}
	if seq := it.VisibleMax(); seq > 0 {
		last, err := s.Message(ctx, convID, seq)
		if err != nil && !errors.Is(err, ErrNotFound) { // 消息都过了保留期时没有
			return ConvItem{}, err
		}
		if err == nil {
			it.Last = &last
		}
	}
	return it, nil
}

// MemberCounts 返回这些会话在会话中的成员数。
func (s *Store) MemberCounts(ctx context.Context, convIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(convIDs))
	if len(convIDs) == 0 {
		return out, nil
	}
	rows, err := s.q.ActiveMemberCounts(ctx, convIDs)
	for _, r := range rows {
		out[r.ConvID] = int(r.N)
	}
	return out, err
}

// CountUnread 返回 (after, max] 里不是 userID 发的、不是 system、没有撤回的消息条数。
func (s *Store) CountUnread(ctx context.Context, convID, userID, after, maxSeq int64) (int64, error) {
	return s.q.CountUnread(ctx, db.CountUnreadParams{ConvID: convID, AfterSeq: after, MaxSeq: maxSeq, UserID: userID})
}

// Append 在一个事务里给消息分配下一个序号、写入，并给 mentions 里在会话中的成员记 mention_seq；返回写入的消息。
// stamp 在拿到会话行锁、分配序号之后调用，填 HLC 和写库时间，所以同一会话里 HLC 的顺序和序号一致；为 nil 时用 m 里的值。
// 同一 ID 的消息已经有了（包括并发写入的）时整个事务回滚、分配的序号作废，返回已有的那条和 true，由调用方判断是不是重发。
func (s *Store) Append(ctx context.Context, m Message, mentions []int64, stamp func(*Message)) (Message, bool, error) {
	err := s.inTx(ctx, func(q *db.Queries) error {
		if err := appendMsg(ctx, q, &m, mentions, stamp); err != nil {
			return err
		}
		return s.changed(ctx, q, m)
	})
	if mysql.IsDuplicateKey(err) {
		old, ferr := s.MessageByID(ctx, m.ID)
		if ferr != nil {
			return Message{}, false, errors.Join(err, ferr)
		}
		return old, true, nil
	}
	if err != nil {
		return Message{}, false, err
	}
	return m, false, nil
}

// AppendAll 在一个事务里把 msgs 依次写进会话 convID。消息 ID 已有时（重试）一条也不写，
// 返回本会话里已有的这些消息和 true；有的 ID 不在本会话里时返回 ErrDuplicate。
func (s *Store) AppendAll(ctx context.Context, convID int64, msgs []Message, stamp func(*Message)) ([]Message, bool, error) {
	err := s.inTx(ctx, func(q *db.Queries) error {
		for i := range msgs {
			msgs[i].ConvID = convID
			if err := appendMsg(ctx, q, &msgs[i], nil, stamp); err != nil {
				return err
			}
			if err := s.changed(ctx, q, msgs[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if !mysql.IsDuplicateKey(err) {
		return msgs, false, err
	}
	ids := make([]MsgID, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	old, ferr := s.MessagesByIDs(ctx, convID, ids)
	if ferr != nil {
		return nil, false, errors.Join(err, ferr)
	}
	if len(old) != len(msgs) {
		return nil, false, ErrDuplicate
	}
	return old, true, nil
}

// Forwarded 删掉这个人 since 之前的转发请求，再取请求 id 的内容摘要和响应；没有时返回 ErrNotFound。
func (s *Store) Forwarded(ctx context.Context, userID int64, id MsgID, since time.Time) (db.GetForwardRow, error) {
	if err := s.q.DeleteExpiredForwards(ctx, db.DeleteExpiredForwardsParams{UserID: userID, CreatedAt: since}); err != nil {
		return db.GetForwardRow{}, err
	}
	r, err := s.q.GetForward(ctx, db.GetForwardParams{UserID: userID, ID: id[:]})
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// SaveForward 记下转发请求的响应；同一个人的同一请求 ID 已有时返回 ErrDuplicate。
func (s *Store) SaveForward(ctx context.Context, userID int64, id MsgID, digest []byte, resp json.RawMessage, at time.Time) error {
	err := s.q.InsertForward(ctx, db.InsertForwardParams{UserID: userID, ID: id[:], Digest: digest, Response: resp, CreatedAt: at})
	if mysql.IsDuplicateKey(err) {
		return ErrDuplicate
	}
	return err
}

// appendMsg 在事务里给消息分配序号并写入，被 @ 的人记 mention_seq。
func appendMsg(ctx context.Context, q *db.Queries, m *Message, mentions []int64, stamp func(*Message)) error {
	res, err := q.NextSeq(ctx, db.NextSeqParams{UpdatedAt: time.Now().UTC(), ID: m.ConvID})
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err) // 会话不存在：没有行被更新
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return err
	}
	m.Seq = seq
	if stamp != nil {
		stamp(m)
	}
	if m.prepare != nil {
		if err := m.prepare(ctx, q, m); err != nil {
			return err
		}
	}
	if err := hideQuotes(ctx, q, &m.Content); err != nil { // 补全引用以后、拿到会话行锁以前刚撤回的
		return err
	}
	var ai []byte
	if m.AI != nil {
		if ai, err = json.Marshal(m.AI); err != nil {
			return err
		}
	}
	if err := q.InsertMessage(ctx, db.InsertMessageParams{ConvID: m.ConvID, Seq: seq, ID: m.ID[:],
		SenderKind: m.SenderKind, SenderID: m.SenderID, SenderDeviceID: nullStr(m.SenderDeviceID), Kind: m.Kind,
		Content: m.Content, ContentText: m.ContentText, Hlc: m.HLC, CreatedAt: m.CreatedAt, Origin: m.Origin,
		Ai: nullStr(string(ai))}); err != nil {
		return err
	}
	if len(mentions) == 0 {
		return nil
	}
	return q.SetMentionSeq(ctx, db.SetMentionSeqParams{Seq: seq, ConvID: m.ConvID, UserIds: mentions})
}
