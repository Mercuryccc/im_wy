package search

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// show 把高亮标记换成方括号，好读。
func show(s string) string {
	return strings.NewReplacer("\uE000", "[", "\uE001", "]").Replace(s)
}

func TestSnippet(t *testing.T) {
	long := strings.Repeat("前", 60) + "Meeting 会议室" + strings.Repeat("后", 200)
	for _, c := range []struct{ text, q, want string }{
		{"明天上午十点评审", "评审", "明天上午十点[评审]"},
		{"明天上午十点评审", "上午 明天", "[明天上午]十点评审"},
		{"ABC abc", "Abc", "[ABC] [abc]"},
		{"没有命中的词", "评审", "没有命中的词"},
		{"原文\uE000自带\uE001标记", "自带", "原文[自带]标记"},
		{long, "meeting", "…" + strings.Repeat("前", 20) + "[Meeting] 会议室" + strings.Repeat("后", 69) + "…"},
		{strings.Repeat("前", 200) + "末尾", "末尾", "…" + strings.Repeat("前", 98) + "[末尾]"},
		{strings.Repeat("前", 200), "末尾", strings.Repeat("前", 100) + "…"},
		{strings.Repeat("前", 100), "末尾", strings.Repeat("前", 100)},
		{"", "评审", ""},
	} {
		got := snippet(c.text, c.q)
		if show(got) != c.want {
			t.Errorf("snippet(%.20q, %q) = %s，应为 %s", c.text, c.q, show(got), c.want)
		}
		if n := utf8.RuneCountInString(strings.Trim(unmark.Replace(got), "…")); n > snippetLen {
			t.Errorf("片段有 %d 字", n)
		}
	}
}

func TestFragments(t *testing.T) {
	for _, c := range []struct {
		name string
		hl   map[string][]string
		q    string
		want string
	}{
		{"IK 命中优先，相连的合成一处", map[string][]string{"text": {"\uE000三楼\uE001\uE000会议室\uE001的"}, "text.ngram": {"x"}}, "三楼会议室", "[三楼会议室]的"},
		{"只有 ngram 命中时按字面重新标", map[string][]string{"text.ngram": {"\uE000春\uE001天，欧阳\uE000春晓\uE001"}}, "春晓", "春天，欧阳[春晓]"},
		{"字面找不到时留着原来的标记", map[string][]string{"text.ngram": {"\uE000春\uE001天破\uE000晓\uE001"}}, "春晓", "[春]天破[晓]"},
		{"没有命中片段", nil, "春晓", ""},
	} {
		if got := strings.Join(hit{Highlight: c.hl}.fragments("text", c.q), "|"); show(got) != c.want {
			t.Errorf("%s = %s，应为 %s", c.name, show(got), c.want)
		}
	}
}
