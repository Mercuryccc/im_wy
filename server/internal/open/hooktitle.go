package open

import (
	"regexp"
	"strings"

	"im/server/internal/protocol"
)

// Markdown 里要去掉的标记；成对的才去掉，单独一个星号、井号留着。
var (
	mdPrefix = regexp.MustCompile(`^(?:>\s*|(?:#{1,6}|[-*+])\s+)+`)
	mdFont   = regexp.MustCompile(`(?i)</?font[^>]*>`)
	mdLink   = regexp.MustCompile(`!?\[((?:[^\[\]]|\[[^\[\]]*\])*)\]\([^)]*\)`)
	mdPairs  = []*regexp.Regexp{regexp.MustCompile(`\*\*(.+?)\*\*`), regexp.MustCompile(`__(.+?)__`), regexp.MustCompile(`~~(.+?)~~`),
		regexp.MustCompile("`(.+?)`"), regexp.MustCompile(`\*(\S|\S.*?\S)\*`)}
)

// HookTitle 是企业微信、钉钉 Markdown 消息的标题（docs/api/hooks.md「标题」）：title 去掉首尾空白、换行变成空格；
// 为空时取正文第一个有字的行，去掉标记。最多 64 字，超出的截掉。
func HookTitle(title, text string) string {
	title = oneLine(title)
	if title == "" {
		for line := range strings.Lines(text) {
			if title = plainLine(line); title != "" {
				break
			}
		}
	}
	if title == "" { // 只有标记，照原样取
		title = oneLine(text)
	}
	r := []rune(title)
	return string(r[:min(len(r), titleMax)])
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// plainLine 去掉一行 Markdown 的标记；代码块的围栏和分隔线返回空。
func plainLine(line string) string {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
		return ""
	}
	if rule := strings.ReplaceAll(line, " ", ""); len(rule) >= 3 && strings.Contains("-*_", rule[:1]) && strings.Trim(rule, rule[:1]) == "" {
		return ""
	}
	line = mdPrefix.ReplaceAllString(line+" ", "") // 只有标记的行后面也算有空白
	line = mdLink.ReplaceAllString(mdFont.ReplaceAllString(line, ""), "$1")
	for _, re := range mdPairs {
		line = re.ReplaceAllString(line, "$1")
	}
	return oneLine(line)
}

// HookField 把内容字段的名称换成推送里对方格式的写法，报错时让人对得上。
func HookField(format, kind, field string) string {
	switch {
	case format == protocol.RobotFormatNative || field != "content.text":
		return field
	case kind == protocol.MsgKindText:
		return "text.content"
	case format == protocol.RobotFormatWeCom:
		return "markdown.content"
	}
	return "markdown.text"
}
