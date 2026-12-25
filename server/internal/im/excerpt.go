package im

import (
	"context"
	"encoding/json"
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
	Kind string    // 发送者类型
	Name string    // 发送人
	At   time.Time // 发出的时间：降级时发的、后来才补传的按当时算，所以不一定和 Seq 一个顺序
	Text string
	AI   *protocol.AIMessageMeta // AI 写的才有
}

// Span 是会话里的一段：序号在 (From, Before) 里的消息。
type Span struct {
	ConvID, From, Before int64
	Since                time.Time // 只要这以后发出的
	Except               int64     // 不要这个人发的
}

// Lines 返回 sp 里最近的 n 条，按序号升序；系统事件和已撤回的不算。
func (r Reader) Lines(ctx context.Context, sp Span, n int) ([]Line, error) {
	var out []Line
	for page := min(max(n, 200), 500); ; {
		msgs, err := r.MessagesBefore(ctx, sp.ConvID, sp.From, sp.Before, page)
		if err != nil || len(msgs) == 0 {
			return out, err
		}
		sp.Before = msgs[0].Seq
		end := len(msgs) < page || !slices.ContainsFunc(msgs, func(m Message) bool { return !m.CreatedAt.Before(sp.Since) }) // 入库时间跟着序号走，不早于发出的时间
		msgs = slices.DeleteFunc(msgs, func(m Message) bool {
			return PlainText(m) == "" || sentAt(m).Before(sp.Since) || m.SenderKind == protocol.SenderUser && m.SenderID == sp.Except
		})
		lines, err := r.lines(ctx, msgs[max(0, len(msgs)+len(out)-n):])
		if err != nil {
			return nil, err
		}
		if out = append(lines, out...); end || len(out) == n {
			return out, nil
		}
	}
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
		out[i] = Line{Seq: m.Seq, Kind: m.SenderKind, Name: names.of(m), At: sentAt(m), Text: PlainText(m), AI: m.AI}
	}
	return out, nil
}

// sentAt 是消息发出的时间。降级时发的，入库时间是补传的时间，发出的时间在 HLC 里。
func sentAt(m Message) time.Time {
	if m.Origin == protocol.MsgOriginP2P {
		return time.UnixMilli(m.HLC >> 16)
	}
	return m.CreatedAt
}

// PlainText 是消息里能带给 AI 的文字：图片和文件只有“[图片]”“[文件] 文件名”，链接是标题，卡片是标题和字段；系统事件和已撤回的为空。
func PlainText(m Message) string {
	switch {
	case m.RecalledAt != nil || m.Kind == protocol.MsgKindSystem:
		return ""
	case hasFile(m.Kind) || m.Kind == protocol.MsgKindChatRecord:
		return summary(m)
	case m.Kind == protocol.MsgKindCard:
		var c protocol.CardContent
		_ = json.Unmarshal(m.Content, &c)
		out := m.ContentText
		for _, f := range c.Fields {
			out += "\n" + f.Label + "：" + f.Value
		}
		return out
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
