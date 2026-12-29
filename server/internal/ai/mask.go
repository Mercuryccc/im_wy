package ai

import (
	"cmp"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"im/server/internal/protocol"
	"im/server/internal/search"
)

// 公网脱敏（docs/api/http/ai.md「公网：出网、脱敏、敏感词与留存」）：发往公网以前把手机号等换成占位符，回答里的占位符再换回来。
// 宁可多换：换错了的在回答里会换回来，漏掉的就发出去了。

// maskRule 是一条脱敏规则：find 的第 1 组是要换掉的，值再经 ok 确认。
type maskRule struct {
	kind, name string // name 用在占位符里
	find       *regexp.Regexp
	ok         func(v string) bool
}

// number 找两边都不是数字的号码，body 里的 ~ 处可以隔着最多 3 个空格、横线或破折号（narrow 里换成 \x01），_ 处一定要隔着。尾巴不合适时正则自己会退回短一点的写法。
func number(body string) *regexp.Regexp {
	return regexp.MustCompile(`[^0-9](` + strings.NewReplacer("~", `[ \-\x01]{0,3}`, "_", `[ \-\x01]{1,3}`).Replace(body) + `)[^0-9]`)
}

const (
	word = `[A-Za-z0-9_](?:[A-Za-z0-9_\-]*[A-Za-z0-9_])?` // 邮箱域名的一段
	hex4 = `[0-9A-Fa-f]{1,4}`
	area = `(?:\+?(?:00)?86~|0)?`
)

// maskRules 按先后匹配，换掉的后面不再看，先后有讲究：手机号先按常见的分组找，免得把卡号的一截凑进去，前面多一个 0 的
// 只认连写和带括号的，“6250 0144 4317 8193”是卡号；连写的卡号先换，免得旁边 4 位的金额、年份算进去；银行卡以后再找分组不常见的手机号。
// 分组写的手机号和过得了校验的卡号在身份证号前面，免得旁边的工号、邮编、日期和它们的第一组凑成身份证号；
// 卡号末尾不足 4 位的一定要隔着，不然会吃掉后面号码的开头；8 位一组的先于 4 位一组的找，道理一样：后面写成 5 加 6 位的手机号，
// 前 4 位会被当成又一组。组数有上限，不然很长的数字串很慢。
var maskRules = []maskRule{
	{protocol.AIRedactEmail, "邮箱", regexp.MustCompile(`([A-Za-z0-9_][A-Za-z0-9._%+\-]*@` + word + `(?:(?:\.` + word + `)*\.[A-Za-z]{2,}|(?:\.\d{1,3}){3}\b|(?:[.。]` + word + `)*[.。][A-Za-z]{2,}|(?:\.` + word + `)+))`), nil},
	{protocol.AIRedactIntranetIP, "内网IP", number(`\d{1,3}(?:[.。]\d{1,3}){3}`), isIntranet},
	{protocol.AIRedactIntranetIP, "内网IP", regexp.MustCompile(`[^0-9A-Fa-f](` + hex4 + `(?::` + hex4 + `){0,6}::|(?:` + hex4 + `)?(?:::?` + hex4 + `){1,7})[^0-9A-Fa-f]`), isIntranet},
	{protocol.AIRedactPhone, "手机号", number(`(?:\+?(?:00)?86~)?(?:1[3-9]\d_|\(1[3-9]\d\)~)\d{4}~\d{4}`), nil},
	{protocol.AIRedactBankCard, "银行卡号", number(`\d{3}~\d{3}~\d{4}~\d{2}~\d{2}~\d{4}(?:_\d{4}){3,99}(?:_\d{1,3})?`), func(v string) bool { return isID(v[:18]) && isCard(v[14:]) }}, // 分不清身份证号和卡号从哪里断开的，一起换掉
	{protocol.AIRedactBankCard, "银行卡号", number(`(?:[3-6]\d{3}|9558)(?:_\d{4}){3,99}(?:_\d{1,3})?`), isCard},
	{protocol.AIRedactIDCard, "身份证号", number(`\d(?:~\d){16}~[\dXx]`), isID},
	{protocol.AIRedactIDCard, "身份证号", number(`\d{6}~\d{4}~\d{2}~\d{2}~\d{3}~[\dXx]`), func(v string) bool { return isDate(v[6:14]) }},
	{protocol.AIRedactIDCard, "身份证号", number(`\d{6}~\d{6}~\d{3}`), func(v string) bool { return v[0] != '0' && birthday("060102", v[6:12]) }},
	{protocol.AIRedactPhone, "手机号", number(`(?:\+?(?:00)?86~)?(?:1[3-9]\d|\(1[3-9]\d\))~\d{4}~\d{4}|0\(1[3-9]\d\)~\d{4}~\d{4}|01[3-9]\d{9}`), nil},
	{protocol.AIRedactBankCard, "银行卡号", number(`\d{16,}`), notDates},
	{protocol.AIRedactBankCard, "银行卡号", number(`\d{6}_\d{10,13}|\d{8}(?:_\d{8}){1,49}(?:_\d{1,3})?`), notDates},
	{protocol.AIRedactBankCard, "银行卡号", number(`\d{4}(?:~\d{4}){3,}(?:~\d{1,3})?|\d{6}~\d{10,13}|\d{8}~\d{8}(?:~\d{1,3})?`), notDates},
	{protocol.AIRedactPhone, "手机号", number(area + `1[3-9]\d(?:~\d){8}`), nil},
}

// isIntranet 报告是不是私有地址或本机地址。IPv4 每段前面的 0 不算，192.168.001.010 就是 192.168.1.10。
func isIntranet(v string) bool {
	if !strings.Contains(v, ":") {
		part := strings.Split(v, ".")
		for i, x := range part {
			part[i] = cmp.Or(strings.TrimLeft(x, "0"), "0")
		}
		v = strings.Join(part, ".")
	}
	ip, err := netip.ParseAddr(v)
	return err == nil && intranetIP(ip)
}

func birthday(layout, v string) bool {
	_, err := time.Parse(layout, v)
	return err == nil
}

// isID 报告是不是校验码也对的 18 位身份证号。随便怎么分组都认，所以要严一些。
func isID(v string) bool {
	sum := 0
	for i, w := range []int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2} {
		sum += int(v[i]-'0') * w
	}
	return isDate(v[6:14]) && v[17] == "10X98765432"[sum%11]
}

// isCard 报告 4 位一组的开头过不过得了银行卡的校验：正好 16 位，或者连末尾不足 4 位的一共 17 到 19 位。
func isCard(v string) bool { return luhn(v[:16]) || len(v) < 20 && luhn(v) }

func luhn(v string) bool {
	sum := 0
	for i := range len(v) {
		d := int(v[len(v)-1-i] - '0')
		if i%2 == 1 {
			d = d*2/10 + d*2%10
		}
		sum += d
	}
	return sum%10 == 0
}

// isDate 只认 19、20 开头的：别的年份多半是卡号里的一截。
func isDate(v string) bool {
	return (v[:2] == "19" || v[:2] == "20") && birthday("20060102", v)
}

// notDates 不把 20270111-20270112 这样的起止日期当成卡号。
func notDates(v string) bool { return len(v) != 16 || !isDate(v[:8]) || !isDate(v[8:]) }

// masker 记着一次请求里换掉的值：同一个值用同一个占位符。
type masker struct {
	taken map[string]bool   // 要发的内容里本来就有的占位符，不能用
	names map[string]string // 种类和原值（号码去掉空格和横线）→ 占位符
	marks map[string]string // 占位符 → 原来的写法
	count map[string]int
}

// maskNote 在换掉了内容时告诉模型怎么对待占位符。
const maskNote = "\n内容里 [手机号1]、[邮箱1] 这样的是占位符，代表隐去的内容。用到时连方括号照原样写，不要翻译、改写或猜它是什么。"

// mask 返回脱敏以后的 msgs 和用来换回来的 masker。
func mask(msgs []Message) ([]Message, *masker) {
	m := &masker{taken: map[string]bool{}, names: map[string]string{}, marks: map[string]string{}, count: map[string]int{}}
	for _, x := range msgs {
		for _, v := range marker.FindAllStringSubmatch(x.Content, -1) {
			m.taken[mark(v[1], v[2])] = true
		}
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
	var b strings.Builder
	last := 0
	for _, x := range secrets(s) {
		b.WriteString(s[last:x.from])
		b.WriteString(m.name(x.name, x.v, s[x.from:x.to]))
		last = x.to
	}
	return b.String() + s[last:]
}

// span 是要换掉的一段：在原文里的位置、种类和统一写法的值。
type span struct {
	from, to int
	name, v  string
}

// secrets 按先后返回 s 里要换掉的。
func secrets(s string) []span {
	plain, at := narrow(s)
	var found []span
	for _, r := range maskRules {
		for i := 0; i < len(plain); {
			loc := r.find.FindSubmatchIndex(plain[i:])
			if loc == nil {
				break
			}
			from, to := i+loc[2], i+loc[3]
			v := string(plain[from:to])
			if r.kind == protocol.AIRedactEmail || r.kind == protocol.AIRedactIntranetIP { // 邮箱里的横线是地址的一部分
				v = strings.ReplaceAll(v, "。", ".")
			} else {
				v = bare(v)
			}
			if r.ok != nil && !r.ok(v) {
				i = max(from, i+1) // 从下一个字重新找：真正的号码可能就从这一段中间开始
				continue
			}
			if r.kind == protocol.AIRedactPhone {
				v = v[len(v)-11:] // 带不带 86 都是同一个号码
			}
			found = append(found, span{at[from], at[to], r.name, v})
			clear(plain[from:to]) // 后面的规则看不到
			i = to
		}
	}
	slices.SortFunc(found, func(a, b span) int { return a.from - b.from })
	return found
}

// figures 是金额、日期、时间和小数。
var figures = regexp.MustCompile(`\b(?:\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d{4}[-/]\d{1,2}(?:[-/]\d{1,2})?|\d+(?:[.:]\d+)+)\b`)

// WholeCut 是把 r 截到不超过 n 个字的位置：先照 search.WholeCut，落在一个号码中间的退到它前面，切断的号码脱敏时认不出来。
// 一连串超过 60 个字的不退。
func WholeCut(r []rune, n int) int {
	at := search.WholeCut(r, n)
	if at <= 0 || at >= len(r) {
		return at
	}
	from := max(0, at-150) // 前后各看 150 个字，够放下几个号码
	near, cut := string(r[from:min(len(r), at+150)]), len(string(r[from:at]))
	found := secrets(near)
	// before 是盖住 cut 的号码的开头，没有时就是 cut
	before := func(cut int) int {
		for _, x := range found {
			if x.from < cut && cut < x.to && utf8.RuneCountInString(near[x.from:cut]) <= 60 {
				return x.from
			}
		}
		return cut
	}
	first := before(cut)
	if first == cut {
		return at
	}
	// 表格里几个数凑在一起也会当成号码，开头可能在一个金额、日期中间：再退到这个数前面
	to := first
	for range 3 {
		for _, x := range figures.FindAllStringIndex(near, -1) {
			if x[0] < to && to < x[1] && to-x[0] <= 60 {
				to = x[0]
			}
		}
		next := before(to)
		if next == to {
			return from + utf8.RuneCountInString(near[:to])
		}
		to = next
	}
	return from + utf8.RuneCountInString(near[:first])
}

// name 是 value 的占位符，original 是它原来的写法。
func (m *masker) name(kind, value, original string) string {
	key := kind + value
	for m.names[key] == "" {
		m.count[kind]++
		if v := mark(kind, strconv.Itoa(m.count[kind])); !m.taken[v] {
			m.names[key], m.marks[v] = v, original
		}
	}
	return m.names[key]
}

// bare 去掉号码里的间隔；身份证号末尾的 x 和 X 是同一个。
func bare(s string) string {
	return strings.NewReplacer(" ", "", "-", "", "\x01", "", "(", "", ")", "", "x", "X").Replace(s)
}

// narrow 把 s 换成便于匹配的样子：全角的数字、字母和符号换成半角，各种空白统一，横线换成 -，破折号换成 \x01，去掉零宽字符，两头各加一个空格。
// 破折号和横线分开、句号不当成点：都能隔开号码，但不是邮箱的一部分，邮箱不能连到后面的号码上。
// at 是换过的每个字节在 s 里的位置。
func narrow(s string) (plain []byte, at []int) {
	plain, at = append(make([]byte, 0, len(s)+2), ' '), append(make([]int, 0, len(s)+3), 0)
	for i, r := range s {
		switch {
		case r >= '！' && r <= '～':
			r -= '！' - '!'
		case r == '\n' || r == '\r': // 换行不当成号码里的空格
		case unicode.IsSpace(r):
			r = ' '
		case r == '-' || r == '\u2010' || r == '\u2011' || r == '\u2212':
			r = '-'
		case unicode.Is(unicode.Pd, r):
			r = '\x01'
		case unicode.Is(unicode.Cf, r):
			continue
		}
		n := len(plain)
		plain = utf8.AppendRune(plain, r)
		for range len(plain) - n {
			at = append(at, i)
		}
	}
	return append(plain, ' '), append(at, len(s), len(s))
}

// marker 是占位符。模型可能换一种括号，加上空格或 Markdown 的反斜杠；opening 是输出末尾还没到齐的占位符。
var (
	marker  = regexp.MustCompile(`\\?[\[［【]\s*(手机号|身份证号|银行卡号|邮箱|内网IP)\s*([0-9０-９]+)\s*\\?[\]］】]`)
	opening = regexp.MustCompile(`\\?(?:[\[［【][^\[［【\]］】]{0,16})?$`)
)

// mark 是 marker 认出的种类和编号统一的写法。
func mark(kind, n string) string {
	plain, _ := narrow(n)
	return "[" + kind + strings.TrimSpace(string(plain)) + "]"
}

// restorer 把模型一段一段的输出里的占位符换回来。占位符可能拆在两段里，没到齐的先留着。
type restorer struct {
	*masker
	held string
}

// write 收下一段输出，返回现在能给用户看的。
func (r *restorer) write(text string) string {
	s := r.held + text
	cut := opening.FindStringIndex(s)[0]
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
		x := marker.FindStringSubmatch(v)
		if original, ok := r.marks[mark(x[1], x[2])]; ok {
			if v[0] == '\\' && !strings.Contains(v[1:], `\`) { // 不是成对的 \[ \]：反斜杠是原文里的，如 \\192.168.1.10\share
				return `\` + original
			}
			return original
		}
		return v
	})
}
