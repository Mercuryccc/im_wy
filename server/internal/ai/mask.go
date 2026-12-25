package ai

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/protocol"
)

// 公网脱敏（docs/api/http/ai.md「公网：出网、脱敏、敏感词与留存」）：发往公网以前把手机号等换成占位符，回答里的占位符再换回来。
// 宁可多换：换错了的在回答里会换回来，漏掉的就发出去了。

// maskRule 是一条脱敏规则，find 的匹配再经 ok 确认。
type maskRule struct {
	kind, name string // name 用在占位符里
	find       *regexp.Regexp
	ok         func(s string) bool
	edge       string // 前后紧挨着这些字符的不算，它是更长的一串里的一截
}

const digits, hexes = "0123456789", "0123456789abcdefABCDEF:"

// maskRules 按先后匹配，前面已经匹配的后面不再看。
var maskRules = []maskRule{
	{protocol.AIRedactEmail, "邮箱", regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)+`), nil, ""},
	{protocol.AIRedactIntranetIP, "内网IP", regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`), isIntranet, digits},
	{protocol.AIRedactIntranetIP, "内网IP", regexp.MustCompile(`[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{0,4}){2,7}`), isIntranet, hexes},
	{protocol.AIRedactIDCard, "身份证号", regexp.MustCompile(`\d{6}[ \-]?\d{8}[ \-]?\d{3}[\dXx]`), func(s string) bool { return birthday("20060102", s[6:14]) }, digits},
	{protocol.AIRedactIDCard, "身份证号", regexp.MustCompile(`\d{15}`), func(s string) bool { return birthday("060102", s[6:12]) }, digits},
	{protocol.AIRedactPhone, "手机号", regexp.MustCompile(`(?:\+?86[ \-]?)?1[3-9]\d[ \-]?\d{4}[ \-]?\d{4}`), nil, digits},
	{protocol.AIRedactBankCard, "银行卡号", regexp.MustCompile(`\d{16,19}|\d{4}(?:[ \-]\d{4}){3}(?:[ \-]?\d{1,3})?`), nil, digits},
}

func isIntranet(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && intranetIP(ip)
}

func birthday(layout, s string) bool {
	_, err := time.Parse(layout, s)
	return err == nil
}

// masker 记着一次请求里换掉的值：同一个值用同一个占位符。
type masker struct {
	all   string            // 要发的全部内容，免得占位符和里面本来有的文字一样
	names map[string]string // 去掉空格和横线的原值 → 占位符
	marks map[string]string // 占位符 → 原值
	count map[string]int
}

// maskNote 在换掉了内容时告诉模型怎么对待占位符。
const maskNote = "\n内容里 [手机号1]、[邮箱1] 这样的是占位符，代表隐去的内容。用到时连方括号照原样写，不要翻译、改写或猜它是什么。"

// mask 返回脱敏以后的 msgs 和用来换回来的 masker。
func mask(msgs []Message) ([]Message, *masker) {
	m := &masker{names: map[string]string{}, marks: map[string]string{}, count: map[string]int{}}
	for _, x := range msgs {
		m.all += x.Content + "\n"
	}
	out := slices.Clone(msgs)
	for i := range out {
		out[i].Content = m.hide(out[i].Content)
	}
	if len(m.marks) > 0 && len(out) > 0 && out[0].Role == "system" {
		out[0].Content += maskNote
	}
	return out, m
}

func (m *masker) hide(s string) string {
	plain, at := narrow(s)
	type span struct{ from, to, rule int }
	var found []span
	for i, r := range maskRules {
		for _, loc := range r.find.FindAllStringIndex(plain, -1) {
			from, to := loc[0], loc[1]
			switch v := bare(plain[from:to]); {
			case from > 0 && strings.IndexByte(r.edge, plain[from-1]) >= 0, to < len(plain) && strings.IndexByte(r.edge, plain[to]) >= 0:
			case r.ok != nil && !r.ok(v):
			case slices.ContainsFunc(found, func(x span) bool { return from < x.to && x.from < to }):
			default:
				found = append(found, span{from, to, i})
			}
		}
	}
	slices.SortFunc(found, func(a, b span) int { return a.from - b.from })
	var b strings.Builder
	last := 0
	for _, x := range found {
		rule, v := maskRules[x.rule], bare(plain[x.from:x.to])
		if rule.kind == protocol.AIRedactPhone {
			v = v[len(v)-11:] // 带不带 86 都是同一个号码
		}
		b.WriteString(s[last:at[x.from]])
		b.WriteString(m.name(rule.name, v, s[at[x.from]:at[x.to]]))
		last = at[x.to]
	}
	return b.String() + s[last:]
}

// name 是 value 的占位符，original 是它原来的写法。
func (m *masker) name(kind, value, original string) string {
	if v := m.names[value]; v != "" {
		return v
	}
	for {
		m.count[kind]++
		v := fmt.Sprintf("[%s%d]", kind, m.count[kind])
		if !strings.Contains(m.all, v) {
			m.names[value], m.marks[v] = v, original
			return v
		}
	}
}

func bare(s string) string { return strings.NewReplacer(" ", "", "-", "").Replace(s) }

// narrow 把全角的数字、字母和符号换成半角的来匹配；at 是换过的每个字节在 s 里的位置。
func narrow(s string) (string, []int) {
	out, at := make([]byte, 0, len(s)), make([]int, 0, len(s)+1)
	for i, r := range s {
		if r >= '！' && r <= '～' {
			r -= '！' - '!'
		} else if r == '　' || r == '\u00a0' {
			r = ' '
		}
		n := len(out)
		out = utf8.AppendRune(out, r)
		for range len(out) - n {
			at = append(at, i)
		}
	}
	return string(out), append(at, len(s))
}

const markMax = 40 // 占位符最多这么多字节

var marker = regexp.MustCompile(`\[(手机号|身份证号|银行卡号|邮箱|内网IP)\s*(\d+)\]`)

// restorer 把模型一段一段的输出里的占位符换回来。占位符可能拆在两段里，没到齐的先留着。
type restorer struct {
	*masker
	held string
}

// write 收下一段输出，返回现在能给用户看的。
func (r *restorer) write(text string) string {
	s := r.held + text
	cut := len(s)
	if i := strings.LastIndexByte(s, '['); i >= 0 && len(s)-i < markMax && !strings.Contains(s[i:], "]") {
		cut = i
	}
	r.held = s[cut:]
	return r.show(s[:cut])
}

// rest 在输出结束时返回还留着的。
func (r *restorer) rest() string {
	s := r.held
	r.held = ""
	return r.show(s)
}

func (r *restorer) show(s string) string {
	return marker.ReplaceAllStringFunc(s, func(v string) string {
		if original, ok := r.marks[strings.Join(strings.Fields(v), "")]; ok {
			return original
		}
		return v
	})
}
