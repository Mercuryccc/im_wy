package open

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"im/server/internal/protocol"
)

// 群机器人推送的请求体：本系统、企业微信、钉钉三种格式（docs/api/hooks.md「请求」），以及按手机号、工号找要 @ 的人。

// hookBody 是解析好的推送。
type hookBody struct {
	kind                 string
	content              any    // 指向 protocol 的内容结构
	text                 string // 检索用的文字
	mobiles, employeeNos []string
}

// hookRequest 是三种格式的字段合在一起：先看有哪些字段，再按机器人的格式取。
type hookRequest struct {
	protocol.RobotNativeRequest
	MsgType  string                   `json:"msgtype"`
	Text     *protocol.RobotWeComText `json:"text"` // 两家都有 content，@ 的字段只有企业微信有
	Markdown *struct {
		Title   string  `json:"title"`
		Content *string `json:"content"` // 企业微信的正文
		Text    *string `json:"text"`    // 钉钉的正文
	} `json:"markdown"`
	At protocol.RobotDingTalkAt `json:"at"`
}

var (
	errHookFormat = fail(http.StatusBadRequest, protocol.CodeRobotFormatMismatch, "请求体不是机器人所选的兼容格式", nil)
	errHookType   = fail(http.StatusBadRequest, protocol.CodeRobotMsgTypeUnsupported, "该格式下不支持这种消息类型", nil)
)

// parseHook 按机器人的兼容格式解析请求体并检查内容。
func parseHook(format string, raw json.RawMessage) (*hookBody, error) {
	var req hookRequest
	if json.Unmarshal(raw, &req) != nil {
		return nil, invalidFields(map[string]string{"body": "invalid"})
	}
	native := format == protocol.RobotFormatNative
	if native && req.Kind == "" && req.MsgType != "" || !native && req.MsgType == "" && req.Kind != "" {
		return nil, errHookFormat
	}
	b, content := &hookBody{}, req.Content
	var err error
	if native {
		err = b.native(&req)
	} else {
		content, err = b.foreign(format, &req)
	}
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if b.kind != protocol.MsgKindText && len(b.mobiles)+len(b.employeeNos) > 0 {
		fields["mention_mobiles"] = "text_only"
	}
	b.content, b.text = checkContent(b.kind, content, fields)
	if l, ok := b.content.(*protocol.LinkContent); ok && l.Image != nil {
		fields["content.image"] = "not_supported"
	}
	if len(fields) > 0 {
		return nil, invalidFields(fields)
	}
	return b, nil
}

// native 是本系统格式。
func (b *hookBody) native(req *hookRequest) error {
	switch b.kind = req.Kind; b.kind {
	case protocol.MsgKindText, protocol.MsgKindMarkdown, protocol.MsgKindLink, protocol.MsgKindCard:
	case "":
		return invalidFields(map[string]string{"kind": "required"})
	default:
		return errHookType
	}
	b.mobiles, b.employeeNos = req.MentionMobiles, req.MentionEmployeeNos
	return nil
}

// foreign 是企业微信和钉钉的格式，返回换成本系统结构的内容。两家的 Markdown 正文字段不同，用错时按格式不符处理。
func (b *hookBody) foreign(format string, req *hookRequest) (json.RawMessage, error) {
	switch req.MsgType {
	case "":
		return nil, invalidFields(map[string]string{"msgtype": "required"})
	case protocol.RobotMsgTypeText:
		if req.Text == nil {
			return nil, invalidFields(map[string]string{"text": "required"})
		}
		b.kind = protocol.MsgKindText
		if b.mobiles, b.employeeNos = req.Text.MentionedMobileList, req.Text.MentionedList; format == protocol.RobotFormatDingTalk {
			b.mobiles, b.employeeNos = req.At.AtMobiles, req.At.AtUserIDs
		}
		return json.Marshal(protocol.TextContent{Text: req.Text.Content})
	case protocol.RobotMsgTypeMarkdown:
		if req.Markdown == nil {
			return nil, invalidFields(map[string]string{"markdown": "required"})
		}
		b.kind = protocol.MsgKindMarkdown
		mine, other := req.Markdown.Content, req.Markdown.Text
		if format == protocol.RobotFormatDingTalk {
			mine, other = other, mine
		}
		if mine == nil && other != nil {
			return nil, errHookFormat
		}
		c := protocol.MarkdownContent{Title: req.Markdown.Title}
		if mine != nil {
			c.Text = *mine
		}
		if format == protocol.RobotFormatWeCom {
			c.Title = firstLine(c.Text)
		}
		return json.Marshal(c)
	}
	return nil, errHookType
}

// firstLine 取 Markdown 正文第一个有字的行，去掉标记，最多 64 字，作标题用。
func firstLine(md string) string {
	for line := range strings.Lines(md) {
		line = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "").Replace(strings.TrimLeft(strings.TrimSpace(line), "#>-*+ "))
		if r := []rune(strings.TrimSpace(line)); len(r) > 0 {
			return string(r[:min(len(r), titleMax)])
		}
	}
	return ""
}

// mentioned 按手机号、工号找群里启用的人，先手机号后工号，去掉重复的，最多 20 个；对不上的忽略。
func (s *Service) mentioned(ctx context.Context, convID int64, mobiles, employeeNos []string) ([]int64, error) {
	if len(mobiles)+len(employeeNos) == 0 {
		return nil, nil
	}
	members, err := s.q.ActiveMemberIDs(ctx, convID)
	if err != nil {
		return nil, err
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	phones, names := map[string][]int64{}, map[string]int64{}
	for _, id := range members {
		u, ok := snap.User(id)
		if !ok || u.Disabled {
			continue
		}
		names[u.Username] = id
		if p := normPhone(u.Phone); p != "" {
			phones[p] = append(phones[p], id)
		}
	}
	var out []int64
	add := func(id int64) {
		if len(out) < protocol.RobotMaxMentions && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for _, m := range mobiles {
		for _, id := range phones[normPhone(m)] {
			add(id)
		}
	}
	for _, no := range employeeNos {
		if id, ok := names[no]; ok {
			add(id)
		}
	}
	return out, nil
}
