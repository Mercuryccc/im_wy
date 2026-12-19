package stub

// 公告正文的净化：docs/api/http/notices.md「正文」白名单的简化实现。真实实现用 bluemonday，接口桩不引入第三方依赖，
// 这里只按白名单保留标签和属性，不修正标签的嵌套和配对。

import (
	"html"
	"strconv"
	"strings"
)

// noticeAllowedTags 是正文白名单：标签 → 允许的属性。
var noticeAllowedTags = map[string][]string{
	"p": nil, "br": nil, "hr": nil,
	"strong": nil, "b": nil, "em": nil, "i": nil, "u": nil, "s": nil,
	"h2": nil, "h3": nil, "h4": nil,
	"ul": nil, "ol": {"start"}, "li": nil,
	"blockquote": nil,
	"a":          {"href"},
	"table":      nil, "thead": nil, "tbody": nil, "tr": nil,
	"th": {"colspan", "rowspan"}, "td": {"colspan", "rowspan"},
}

// noticeVoidTags 没有结束标签。
var noticeVoidTags = map[string]bool{"br": true, "hr": true}

// noticeDropTags 连同其中的内容一起去掉。
var noticeDropTags = map[string]bool{"script": true, "style": true}

type noticeAttr struct {
	name, value string
}

type noticeTag struct {
	name    string // 小写
	closing bool
	cut     bool // 到结尾也没有 '>'
	attrs   []noticeAttr
}

// noticeSanitize 按白名单净化正文，返回净化后的 HTML 和纯文本（去掉标签、解码实体、合并空白）。
func noticeSanitize(in string) (string, string) {
	var out, text strings.Builder
	writeText := func(s string) {
		plain := html.UnescapeString(s)
		text.WriteString(plain)
		out.WriteString(html.EscapeString(plain))
	}
	var links []bool // 打开的 a 标签是否输出了，用于丢掉对应的 </a>
	for i := 0; i < len(in); {
		lt := strings.IndexByte(in[i:], '<')
		if lt < 0 {
			writeText(in[i:])
			break
		}
		writeText(in[i : i+lt])
		i += lt
		rest := in[i:]
		if strings.HasPrefix(rest, "<!--") { // 注释
			if end := strings.Index(rest[4:], "-->"); end >= 0 {
				i += 4 + end + 3
			} else {
				i = len(in)
			}
			continue
		}
		if len(rest) > 1 && (rest[1] == '!' || rest[1] == '?') { // <!DOCTYPE>、<?xml?> 等
			if end := strings.IndexByte(rest, '>'); end >= 0 {
				i += end + 1
			} else {
				i = len(in)
			}
			continue
		}
		tag, n, ok := noticeParseTag(rest)
		if !ok { // 不是标签的 <，按文字处理
			writeText("<")
			i++
			continue
		}
		i += n
		if tag.cut { // 到结尾也没有 '>' 的标签整个去掉
			break
		}
		if noticeDropTags[tag.name] {
			if !tag.closing {
				i += noticeSkipTo(in[i:], "</"+tag.name)
			}
			continue
		}
		allowed, ok := noticeAllowedTags[tag.name]
		if !ok {
			continue // 白名单以外的标签去掉，保留其中的文字
		}
		if tag.closing {
			if noticeVoidTags[tag.name] {
				continue
			}
			if tag.name == "a" {
				if len(links) == 0 {
					continue
				}
				emitted := links[len(links)-1]
				links = links[:len(links)-1]
				if !emitted {
					continue
				}
			}
			out.WriteString("</" + tag.name + ">")
			continue
		}
		attrs := noticeKeepAttrs(tag, allowed)
		if tag.name == "a" {
			links = append(links, len(attrs) > 0)
			if len(attrs) == 0 {
				continue // 没有合法链接的 a 去掉，保留文字
			}
		}
		out.WriteString("<" + tag.name)
		for _, a := range attrs {
			out.WriteString(" " + a.name + `="` + html.EscapeString(a.value) + `"`)
		}
		if tag.name == "a" {
			out.WriteString(` rel="noopener noreferrer" target="_blank"`)
		}
		out.WriteString(">")
	}
	return out.String(), strings.Join(strings.Fields(text.String()), " ")
}

// noticeKeepAttrs 返回白名单里的属性，值不合法的去掉；同名属性只取第一个。
func noticeKeepAttrs(tag noticeTag, allowed []string) []noticeAttr {
	var kept []noticeAttr
	seen := map[string]bool{}
	for _, a := range tag.attrs {
		if seen[a.name] {
			continue
		}
		seen[a.name] = true
		ok := false
		for _, name := range allowed {
			ok = ok || name == a.name
		}
		if !ok {
			continue
		}
		v := strings.TrimSpace(a.value)
		switch a.name {
		case "href":
			lower := strings.ToLower(v)
			ok = strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
		default: // start、colspan、rowspan：正整数
			n, err := strconv.Atoi(v)
			ok = err == nil && n > 0 && n <= 1000
		}
		if ok {
			kept = append(kept, noticeAttr{name: a.name, value: v})
		}
	}
	return kept
}

// noticeSkipTo 返回 s 里 end（不区分大小写）所在的结束标签之后的位置；找不到时返回 len(s)。
func noticeSkipTo(s, end string) int {
	at := strings.Index(strings.ToLower(s), end)
	if at < 0 {
		return len(s)
	}
	if gt := strings.IndexByte(s[at:], '>'); gt >= 0 {
		return at + gt + 1
	}
	return len(s)
}

// noticeParseTag 解析 s 开头的标签（s[0] 是 '<'），返回标签和它占的字节数；不是标签时 ok 为 false。
// 没有 '>' 就到了结尾的，cut 为 true，占掉其余全部。
func noticeParseTag(s string) (tag noticeTag, n int, ok bool) {
	i := 1
	if i < len(s) && s[i] == '/' {
		tag.closing = true
		i++
	}
	start := i
	for i < len(s) && (noticeIsLetter(s[i]) || (i > start && s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	if i == start {
		return tag, 0, false
	}
	tag.name = strings.ToLower(s[start:i])
	for i < len(s) {
		switch s[i] {
		case '>':
			return tag, i + 1, true
		case ' ', '\t', '\n', '\r', '\f', '/':
			i++
		default:
			var a noticeAttr
			a, i = noticeParseAttr(s, i)
			if a.name != "" {
				tag.attrs = append(tag.attrs, a)
			}
		}
	}
	tag.cut = true
	return tag, len(s), true
}

// noticeParseAttr 从 s[i] 起解析一个属性 name、name=value、name="value" 或 name='value'，返回属性和之后的位置。
func noticeParseAttr(s string, i int) (noticeAttr, int) {
	start := i
	for i < len(s) && !strings.ContainsRune(" \t\n\r\f/>=", rune(s[i])) {
		i++
	}
	a := noticeAttr{name: strings.ToLower(s[start:i])}
	if i == start { // 例如单独的 '='、引号
		return a, i + 1
	}
	j := i
	for j < len(s) && strings.ContainsRune(" \t\n\r\f", rune(s[j])) {
		j++
	}
	if j >= len(s) || s[j] != '=' {
		return a, i
	}
	j++
	for j < len(s) && strings.ContainsRune(" \t\n\r\f", rune(s[j])) {
		j++
	}
	if j < len(s) && (s[j] == '"' || s[j] == '\'') {
		q := s[j]
		end := strings.IndexByte(s[j+1:], q)
		if end < 0 {
			a.value = html.UnescapeString(s[j+1:])
			return a, len(s)
		}
		a.value = html.UnescapeString(s[j+1 : j+1+end])
		return a, j + 1 + end + 1
	}
	vs := j
	for j < len(s) && !strings.ContainsRune(" \t\n\r\f>", rune(s[j])) {
		j++
	}
	a.value = html.UnescapeString(s[vs:j])
	return a, j
}

func noticeIsLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
