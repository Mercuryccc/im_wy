// Package hanzi 处理汉字的不同编码。
package hanzi

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// supplement 是 U+2E80–U+2EFF 里样子和一个常用汉字一样的部首；NFKC 换不了它们。
var supplement = map[rune]rune{
	'⺁': '厂', '⺇': '几', '⺊': '卜', '⺎': '兀', '⺒': '巳', '⺜': '日', '⺝': '月', '⺟': '母', '⺠': '民', '⺧': '牛', '⺩': '王',
	'⺬': '示', '⺮': '竹', '⻁': '虎', '⻄': '西', '⻅': '见', '⻆': '角', '⻉': '贝', '⻊': '足', '⻋': '车', '⻑': '長', '⻓': '长',
	'⻔': '门', '⻗': '雨', '⻘': '青', '⻙': '韦', '⻚': '页', '⻛': '风', '⻜': '飞', '⻝': '食', '⻢': '马', '⻣': '骨', '⻤': '鬼',
	'⻥': '鱼', '⻦': '鸟', '⻧': '卤', '⻨': '麦', '⻩': '黄', '⻬': '齐', '⻮': '齿', '⻰': '龙', '⻳': '龟',
}

// Unradical 把部首编码的字（U+2F00–U+2FD5、U+2E80–U+2EFF）换成样子一样的正常汉字，别的字不动。有些 PDF 的字体会把
// “工资”抽成“⼯资”，看起来一样，编码不同，搜索和比较都认不出。
func Unradical(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0x2F00 && r <= 0x2FD5:
			for _, c := range norm.NFKC.String(string(r)) {
				return c
			}
		case r >= 0x2E80 && r <= 0x2EFF:
			if c, ok := supplement[r]; ok {
				return c
			}
		}
		return r
	}, s)
}
