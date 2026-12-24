package im

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// AI 对话：本人和 AI 助手的会话，一人可以有多个，各带标题（docs/api/http/ai.md「AI 对话」）。

const (
	chatTitleMax = 30
	chatsPage    = 50
	chatsPageMax = 200
)

// limitNewChat 是每人每分钟新建 20 个。
var limitNewChat = kv.Limit{Count: 20, Per: time.Minute}

func isAIChat(c Conv) bool {
	return c.Type == protocol.ConvTypeApp && c.PeerAppID == protocol.AppIDAIAssistant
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
	s.pusher.Push([]int64{userID}, protocol.FrameEventPush, protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: convID, Title: title}, nil)
	return nil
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
	hidden := true
	_, err = s.SetSettings(ctx, userID, convID, protocol.ConvSettingsRequest{Hidden: &hidden})
	return err
}
