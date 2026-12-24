package im

import (
	"context"
	"slices"
	"time"

	"im/server/internal/protocol"
)

// Reader 读会话内容给 AI 用。能不能读由调用方先查。
type Reader struct {
	*Store
	Directory Directory
	Apps      Apps
}

// Line 是给 AI 看的一条消息。
type Line struct {
	Seq  int64
	Kind string // 发送者类型
	Name string // 发送人
	At   time.Time
	Text string
}

const linesLoad = 200 // Lines 最多往前看这么多条

// Lines 返回序号在 (from, before) 里最近的 n 条，按序号升序；系统事件和已撤回的不算。
func (r Reader) Lines(ctx context.Context, convID, from, before int64, n int) ([]Line, error) {
	msgs, err := r.MessagesBefore(ctx, convID, from, before, linesLoad)
	if err != nil {
		return nil, err
	}
	msgs = slices.DeleteFunc(msgs, func(m Message) bool { return PlainText(m) == "" })
	return r.lines(ctx, msgs[max(0, len(msgs)-n):])
}

// Line 返回会话里的消息 id；没有、已撤回或是系统事件时返回 nil。
func (r Reader) Line(ctx context.Context, convID int64, id MsgID) (*Line, error) {
	msgs, err := r.MessagesByIDs(ctx, convID, []MsgID{id})
	if err != nil || len(msgs) == 0 || PlainText(msgs[0]) == "" {
		return nil, err
	}
	out, err := r.lines(ctx, msgs)
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

func (r Reader) lines(ctx context.Context, msgs []Message) ([]Line, error) {
	names, err := senderNames(ctx, r.Directory, r.Apps, msgs, nil, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Line, len(msgs))
	for i, m := range msgs {
		out[i] = Line{Seq: m.Seq, Kind: m.SenderKind, Name: names.of(m), At: m.CreatedAt, Text: PlainText(m)}
	}
	return out, nil
}

// PlainText 是消息里能带给 AI 的文字：图片和文件只有“[图片]”“[文件] 文件名”，链接和卡片是标题；系统事件和已撤回的为空。
func PlainText(m Message) string {
	switch {
	case m.RecalledAt != nil || m.Kind == protocol.MsgKindSystem:
		return ""
	case hasFile(m.Kind) || m.Kind == protocol.MsgKindChatRecord:
		return summary(m)
	}
	return m.ContentText
}

// names 是一批消息的发送人的名字。
type names struct {
	people       map[int64]Person
	apps, robots map[int64]string
}

func (n names) of(m Message) string {
	switch m.SenderKind {
	case protocol.SenderApp:
		return n.apps[m.SenderID]
	case protocol.SenderRobot:
		return n.robots[m.SenderID]
	}
	return n.people[m.SenderID].Name
}

// senderNames 取 msgs 的发送人的名字，另外还要 ids 这些人和 appIDs 这些应用的。apps 为 nil 时没有应用的。
func senderNames(ctx context.Context, dir Directory, apps Apps, msgs []Message, ids, appIDs []int64) (out names, err error) {
	var robotIDs []int64
	for _, m := range msgs {
		switch m.SenderKind {
		case protocol.SenderApp:
			appIDs = append(appIDs, m.SenderID)
		case protocol.SenderRobot:
			robotIDs = append(robotIDs, m.SenderID)
		default:
			ids = append(ids, m.SenderID)
		}
	}
	if out.people, err = dir.Users(ctx, ids); err != nil || apps == nil {
		return out, err
	}
	if len(appIDs) > 0 {
		if out.apps, err = apps.Names(ctx, appIDs); err != nil {
			return out, err
		}
	}
	if len(robotIDs) > 0 {
		out.robots, err = apps.RobotNames(ctx, robotIDs)
	}
	return out, err
}
