package open

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"im/server/internal/protocol"
)

// 应用发的消息内容（docs/api/open.md「POST /open/v1/messages」）。

const (
	textMax        = 5000 // 文字和 Markdown 正文
	titleMax       = 64
	linkDescMax    = 200
	cardStatusMax  = 8
	cardFieldsMax  = 20
	cardLabelMax   = 16
	cardValueMax   = 500
	cardButtonsMax = 3
	cardButtonMax  = 10
)

var tones = map[string]bool{protocol.ToneOK: true, protocol.ToneWarn: true, protocol.ToneBad: true, protocol.ToneInfo: true, protocol.ToneNeutral: true}

// checkText 检查一段文字：required 时不能为空，不超过 limit 字；不对时把原因记进 fields[name]。
func checkText(fields map[string]string, name, s string, limit int, required bool) {
	if required && strings.TrimSpace(s) == "" {
		fields[name] = "required"
	} else if utf8.RuneCountInString(s) > limit {
		fields[name] = "too_long"
	}
}

// checkContent 检查 kind 消息的内容，返回要存的内容（指向 protocol 的内容结构）和检索用的文字；出错的字段记进 fields。
// 里面的文件只检查填了 ID，由调用方补全。
func checkContent(kind string, raw json.RawMessage, fields map[string]string) (content any, text string) {
	parse := func(v any) bool {
		if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
			fields["content"] = "required"
		} else if json.Unmarshal(raw, v) != nil {
			fields["content"] = "invalid"
		}
		return fields["content"] == ""
	}
	fileID := func(name string, id int64) {
		if id <= 0 {
			fields[name] = "required"
		}
	}
	switch kind {
	case protocol.MsgKindText:
		var c protocol.TextContent
		if parse(&c) {
			checkText(fields, "content.text", c.Text, textMax, true)
			if len(c.Mentions) > 0 || c.MentionAll || len(c.MentionApps) > 0 || c.Quote != nil {
				fields["content.mentions"] = "not_supported"
			}
		}
		return &protocol.TextContent{Text: c.Text}, c.Text
	case protocol.MsgKindMarkdown:
		c := &protocol.MarkdownContent{}
		if parse(c) {
			checkText(fields, "content.title", c.Title, titleMax, false)
			checkText(fields, "content.text", c.Text, textMax, true)
		}
		return c, c.Text
	case protocol.MsgKindLink:
		c := &protocol.LinkContent{}
		if parse(c) {
			checkText(fields, "content.title", c.Title, titleMax, true)
			checkText(fields, "content.desc", c.Desc, linkDescMax, false)
			if !linkURL(c.URL) {
				fields["content.url"] = "invalid"
			}
			if c.Image != nil {
				fileID("content.image.id", c.Image.ID)
			}
		}
		return c, c.Title
	case protocol.MsgKindImage:
		c := &protocol.ImageContent{}
		if parse(c) {
			fileID("content.file.id", c.File.ID)
		}
		return &protocol.ImageContent{File: protocol.FileRef{ID: c.File.ID}, Width: c.Width, Height: c.Height}, ""
	case protocol.MsgKindFile:
		c := &protocol.FileContent{}
		if parse(c) {
			fileID("content.file.id", c.File.ID)
		}
		return &protocol.FileContent{File: protocol.FileRef{ID: c.File.ID}}, ""
	case protocol.MsgKindCard:
		c := &protocol.CardContent{}
		if parse(c) {
			checkCard(c, "content", fields)
		}
		return c, c.Title
	}
	fields["kind"] = "invalid"
	return nil, ""
}

// checkCard 检查卡片，出错的字段以 prefix 开头。
func checkCard(c *protocol.CardContent, prefix string, fields map[string]string) {
	checkText(fields, prefix+".title", c.Title, titleMax, true)
	if c.Status != nil {
		checkText(fields, prefix+".status.text", c.Status.Text, cardStatusMax, true)
		if !tones[c.Status.Tone] {
			fields[prefix+".status.tone"] = "invalid"
		}
	}
	if len(c.Fields) > cardFieldsMax {
		fields[prefix+".fields"] = "too_many"
	}
	for _, f := range c.Fields {
		checkText(fields, prefix+".fields.label", f.Label, cardLabelMax, true)
		checkText(fields, prefix+".fields.value", f.Value, cardValueMax, false)
	}
	if len(c.Buttons) > cardButtonsMax {
		fields[prefix+".buttons"] = "too_many"
	}
	for _, b := range c.Buttons {
		checkText(fields, prefix+".buttons.text", b.Text, cardButtonMax, true)
		if !linkURL(b.URL) {
			fields[prefix+".buttons.url"] = "invalid"
		}
	}
}
