package im

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// AI 对话：本人和 AI 助手的会话，一人可以有多个，各带标题（docs/api/http/ai.md「AI 对话」）。

// Assistant 回答 AI 对话里的提问和群里 @AI 助手的提问，由 ai.Service 实现。
type Assistant interface {
	// Ask 检查这个人现在能不能问 text，能就占住一个任务的名额。提问写好以后调 begin 开始回答；没有写成时传 nil，让出名额。
	Ask(ctx context.Context, userID int64, modelID, text string) (begin func(q *Message), err error)
	// AskInGroup 开始回答群里已经写好的提问 q，asker 是提问人在群里的身份。马上返回；不能回答时只告诉提问人。
	AskInGroup(q *Message, asker Member)
	// StopChat 停下这个人在这个对话里没结束的任务，已经生成的不写进对话；都停下以后才返回。
	StopChat(ctx context.Context, userID, convID int64)
	// QuestionRecalled 在消息 id 撤回以后调用：它是 AI 正在回答的提问时停下，已经生成的不要了。马上返回。
	QuestionRecalled(id MsgID)
	// Summary 返回这个人的一份已经结束的会话总结：文字和它的 AI 标识。
	Summary(ctx context.Context, userID int64, taskID string) (string, *protocol.AIMessageMeta, error)
}

const (
	chatTitleMax  = 30
	chatAutoTitle = 20 // 自动取标题时取提问的前几个字
	chatsPage     = 50
	chatsPageMax  = 200
)

// limitNewChat 是每人每分钟新建 20 个。
var limitNewChat = kv.Limit{Count: 20, Per: time.Minute}

func isAIChat(c Conv) bool {
	return c.Type == protocol.ConvTypeApp && c.PeerAppID == protocol.AppIDAIAssistant
}

// Question 返回 userID 在自己的 AI 对话里发的提问；不是这样的消息、已经撤回的返回 ErrNotFound。
func (s *Store) Question(ctx context.Context, userID int64, id MsgID) (Message, error) {
	m, err := s.MessageByID(ctx, id)
	if err != nil {
		return Message{}, err
	}
	c, err := s.Conv(ctx, m.ConvID)
	if err == nil && (!isAIChat(c) || m.SenderKind != protocol.SenderUser || m.SenderID != userID || m.Kind != protocol.MsgKindText || m.RecalledAt != nil) {
		err = ErrNotFound
	}
	return m, err
}

// AskChat 把提问 text 写进 from 自己的 AI 对话 convID，和 Send 一样推送、取标题；ask 的约定同 Assistant.Ask。不是他的 AI 对话时返回 ErrNotFound。
// again 表示同一 ID 的提问以前写过了，这次什么也没做。
func (s *Service) AskChat(ctx context.Context, from gateway.Identity, convID int64, id MsgID, text string, ask func(context.Context) (func(q *Message), error)) (q Message, again bool, err error) {
	if _, _, err := s.aiChat(ctx, from.UserID, convID); errors.As(err, new(*Error)) {
		return q, false, ErrNotFound
	} else if err != nil {
		return q, false, err
	}
	content, err := json.Marshal(protocol.TextContent{Text: text})
	if err != nil {
		return q, false, err
	}
	var asked *Message
	_, err = s.send(ctx, from, protocol.MsgSendRequest{ID: id.String(), ConvID: convID, Kind: protocol.MsgKindText, Content: content}, nil,
		func(ctx context.Context, _ string) (func(*Message), error) {
			begin, err := ask(ctx)
			return func(m *Message) { asked = m; begin(m) }, err
		})
	if err != nil {
		return q, false, err
	} else if asked != nil {
		return *asked, false, nil
	}
	q, err = s.store.MessageByID(ctx, id)
	return q, true, err
}

// AIChats 返回本人的 AI 对话，按最后一条消息的时间从新到旧；和 sync.convs 一样不含没有消息的和删除后没有新消息的。
func (s *Service) AIChats(ctx context.Context, userID int64, q protocol.AIChatListQuery) (*protocol.AIChatListResponse, error) {
	limit := cmp.Or(q.Limit, chatsPage)
	if limit < 0 || limit > chatsPageMax {
		return nil, invalid("limit", "invalid")
	}
	items, err := s.store.UserConvs(ctx, userID)
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(it ConvItem) bool { return !isAIChat(it.Conv) || !it.listed() })
	order := func(a, b ConvItem) int {
		return cmp.Or(lastActive(b).Compare(lastActive(a)), cmp.Compare(b.Conv.ID, a.Conv.ID))
	}
	slices.SortFunc(items, order)
	if q.Cursor != "" {
		last, ok := parseChatCursor(q.Cursor)
		if !ok {
			return nil, invalid("cursor", "invalid")
		}
		items = slices.DeleteFunc(items, func(it ConvItem) bool { return order(it, last) <= 0 })
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		end := items[limit-1]
		next = fmt.Sprintf("%d-%d", lastActive(end).UnixMilli(), end.Conv.ID)
	}
	views, err := s.convViews(ctx, userID, items)
	return &protocol.AIChatListResponse{Items: views, NextCursor: next}, err
}

// parseChatCursor 解开游标：上一页最后一个对话的时间和 ID。
func parseChatCursor(v string) (ConvItem, bool) {
	at, id, _ := strings.Cut(v, "-")
	ms, err1 := strconv.ParseInt(at, 10, 64)
	n, err2 := strconv.ParseInt(id, 10, 64)
	return ConvItem{Conv: Conv{ID: n, CreatedAt: time.UnixMilli(ms)}}, err1 == nil && err2 == nil
}

// NewAIChat 新建一个 AI 对话；已经有一个还没有消息的就返回它（created 为 false）。
func (s *Service) NewAIChat(ctx context.Context, userID int64) (conv *protocol.Conv, created bool, err error) {
	empty := db.EmptyAIChatParams{UserID: userID, AppID: nullInt(protocol.AppIDAIAssistant)}
	id, err := s.store.q.EmptyAIChat(ctx, empty)
	if errors.Is(err, sql.ErrNoRows) {
		if err := s.rateLimit(ctx, "ai.chat", strconv.FormatInt(userID, 10), limitNewChat, "新建得太快了，请稍后再试"); err != nil {
			return nil, false, err
		}
		err = s.store.inTx(ctx, func(q *db.Queries) error {
			if _, err := q.LockUser(ctx, userID); err != nil { // 连点两下时只建一个
				return err
			}
			var err error
			if id, err = q.EmptyAIChat(ctx, empty); !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			now := s.now().UTC().Truncate(time.Millisecond)
			id, err = createConv(ctx, q, Conv{Type: protocol.ConvTypeApp, PeerAppID: protocol.AppIDAIAssistant, CreatedAt: now},
				[]Member{{UserID: userID, Role: protocol.ConvRoleMember, JoinedAt: now}})
			created = true
			return err
		})
	}
	if err != nil {
		return nil, false, err
	}
	conv, err = s.Conv(ctx, userID, id)
	return conv, created, err
}

// aiChat 返回本人的一个 AI 对话。
func (s *Service) aiChat(ctx context.Context, userID, convID int64) (Conv, Member, error) {
	c, me, err := s.membership(ctx, convID, userID)
	var e *Error
	if errors.As(err, &e) || err == nil && !isAIChat(c) {
		return c, me, fail(http.StatusNotFound, protocol.CodeNotFound, "AI 对话不存在", nil)
	}
	return c, me, err
}

// RenameAIChat 改标题，已删除的也能改；推 ai_chat_updated 给本人的全部在线终端，含发起修改的终端。
func (s *Service) RenameAIChat(ctx context.Context, userID, convID int64, title string) (*protocol.Conv, error) {
	if _, _, err := s.aiChat(ctx, userID, convID); err != nil {
		return nil, err
	}
	title = strings.TrimSpace(title)
	switch n := utf8.RuneCountInString(title); {
	case n == 0:
		return nil, invalid("title", "required")
	case n > chatTitleMax:
		return nil, invalid("title", "too_long")
	}
	if err := s.setChatTitle(ctx, userID, convID, title); err != nil {
		return nil, err
	}
	return s.Conv(ctx, userID, convID)
}

func (s *Service) setChatTitle(ctx context.Context, userID, convID int64, title string) error {
	if err := s.store.q.SetConvTitle(ctx, db.SetConvTitleParams{Title: title, UpdatedAt: s.now().UTC(), ID: convID}); err != nil {
		return err
	}
	s.pushChatTitle(userID, convID, title)
	return nil
}

func (s *Service) pushChatTitle(userID, convID int64, title string) {
	s.pusher.Push([]int64{userID}, protocol.FrameEventPush, protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: convID, Title: title}, nil)
}

// autoTitle 是写入第一个提问时调的 prepare：对话还没有标题就取提问的前 20 个字，存进 *title 由调用方推送。
func (s *Service) autoTitle(convID int64, title *string) prepareFunc {
	return func(ctx context.Context, q *db.Queries, m *Message) error {
		v := truncate(strings.Join(strings.Fields(m.ContentText), " "), chatAutoTitle)
		n, err := q.SetFirstTitle(ctx, db.SetFirstTitleParams{Title: v, ID: convID})
		if n > 0 {
			*title = v
		}
		return err
	}
}

// DeleteAIChat 从本人的列表里移除，消息留到保留期；已经删除过的什么也不做。
// 还没有消息的没有序号可记，只去掉重命名的标题：它本来就不在列表里，下次新建时再用。
func (s *Service) DeleteAIChat(ctx context.Context, userID, convID int64) error {
	c, me, err := s.aiChat(ctx, userID, convID)
	switch {
	case err != nil:
		return err
	case c.MaxSeq == 0 && c.Title != "":
		return s.setChatTitle(ctx, userID, convID, "")
	case !(ConvItem{Conv: c, Member: me}).listed():
		return nil
	}
	if s.ai != nil {
		s.ai.StopChat(ctx, userID, convID)
	}
	hidden := true
	_, err = s.SetSettings(ctx, userID, convID, protocol.ConvSettingsRequest{Hidden: &hidden})
	return err
}
