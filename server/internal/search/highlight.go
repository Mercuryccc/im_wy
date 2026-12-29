package search

import (
	"slices"
	"strings"
	"unicode"

	"im/server/internal/protocol"
)

const snippetLead = 20 // 自己取片段时，第一处命中之前保留的字数

var unmark = strings.NewReplacer(protocol.SearchHighlightStart, "", protocol.SearchHighlightEnd, "")

// tidy 把紧挨着的两处命中合成一处：分词后“三楼”“会议室”是两个词，标记之间没有别的字。
func tidy(s string) string {
	return strings.ReplaceAll(s, protocol.SearchHighlightEnd+protocol.SearchHighlightStart, "")
}

// fragments 取字段 field 的命中片段。优先用 IK 分词的；只有 ngram 命中时，它的标记会散在单个字上，改成按关键词的字面重新标，
// 字面找不到时才用原来的标记。
func (h hit) fragments(field, q string) []string {
	if fs := h.Highlight[field]; len(fs) > 0 {
		out := make([]string, len(fs))
		for i, f := range fs {
			out[i] = tidy(f)
		}
		return out
	}
	var out []string
	for _, f := range h.Highlight[field+".ngram"] {
		raw := []rune(unmark.Replace(f))
		if sp := literalSpans(raw, q); len(sp) > 0 {
			f = render(raw, sp, 0, len(raw))
		}
		out = append(out, tidy(f))
	}
	return out
}

// literalSpans 返回 q 里各个词（空白分开）在 text 里的位置 [起, 止)，不区分大小写，按起点排序、合并重叠和相连的。
func literalSpans(text []rune, q string) [][2]int {
	lower := lowerRunes(text)
	var all [][2]int
	for _, w := range strings.Fields(q) {
		word := lowerRunes([]rune(w))
		for i := 0; i+len(word) <= len(lower); i++ {
			if slices.Equal(lower[i:i+len(word)], word) {
				all = append(all, [2]int{i, i + len(word)})
			}
		}
	}
	slices.SortFunc(all, func(a, b [2]int) int { return a[0] - b[0] })
	var out [][2]int
	for _, s := range all {
		if n := len(out); n > 0 && s[0] <= out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], s[1])
			continue
		}
		out = append(out, s)
	}
	return out
}

// lowerRunes 逐字转小写，字数不变，好和原文对齐。
func lowerRunes(s []rune) []rune {
	out := make([]rune, len(s))
	for i, r := range s {
		out[i] = unicode.ToLower(r)
	}
	return out
}

// render 返回 text[from:to]，spans 里的位置加上高亮标记。
func render(text []rune, spans [][2]int, from, to int) string {
	var b strings.Builder
	at := from
	for _, s := range spans {
		start, end := max(s[0], from), min(s[1], to)
		if start >= end {
			continue
		}
		b.WriteString(string(text[at:start]))
		b.WriteString(protocol.SearchHighlightStart)
		b.WriteString(string(text[start:end]))
		b.WriteString(protocol.SearchHighlightEnd)
		at = end
	}
	b.WriteString(string(text[at:to]))
	return b.String()
}

// snippet 按字面在 s 里找 q，返回围绕第一处命中、最长 snippetLen 字的片段，前后截掉了的加“…”；没找到时取开头一段。
func snippet(s, q string) string {
	text := []rune(clean(s))
	spans := literalSpans(text, q)
	from := 0
	if len(spans) > 0 && len(text) > snippetLen {
		from = min(max(0, spans[0][0]-snippetLead), len(text)-snippetLen)
	}
	to := min(len(text), from+snippetLen)
	return ellipsis(render(text, spans, from, to), from > 0, to < len(text))
}

// ellipsis 在截掉了的一头加“…”。
func ellipsis(s string, before, after bool) string {
	if before {
		s = "…" + s
	}
	if after {
		s += "…"
	}
	return s
}
