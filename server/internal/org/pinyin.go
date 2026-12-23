package org

import (
	"strings"
	"sync"

	"github.com/mozillazg/go-pinyin"
)

var pinyinArgs = pinyin.NewArgs() // 不带声调，多音字只取默认读音

// Pinyin 返回姓名的全拼和拼音首字母，都是小写、无空格、无声调，例如“王强”是 wangqiang、wq。
//
// 汉字按 go-pinyin 的默认读音（多音字只取一个，docs/api/http/org.md「可调的默认值」）；
// 连续的英文字母和数字转小写后算一个词，例如“Tom 王”是 tomwang、tw；其他字符（空格、点、横线等）忽略。
// 写入人员姓名的地方都用它生成 users.pinyin。
func Pinyin(name string) (full, initials string) {
	var f, ini strings.Builder
	inWord := false
	for _, r := range name {
		switch {
		case r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'):
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			if !inWord {
				ini.WriteRune(r)
				inWord = true
			}
			f.WriteRune(r)
		default:
			inWord = false
			s := runePinyin(r)
			if s == "" {
				continue
			}
			ini.WriteByte(s[0])
			f.WriteString(s)
		}
	}
	return f.String(), ini.String()
}

// SortKey 是名称按拼音排序用的键：汉字换成全拼（读音和 Pinyin 一样），其余字符转小写后原样保留，按字符编码比，
// 所以数字、字母、标点之间的先后和不按拼音时一样。读音相同的名称键也相同，调用方要再比名称本身。
func SortKey(name string) string {
	var b strings.Builder
	b.Grow(2 * len(name))
	for _, r := range strings.ToLower(name) {
		if s := runePinyin(r); s != "" {
			b.WriteString(s)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// runes 缓存每个字的拼音：go-pinyin 每次都用正则去声调，几千个文件的目录排一次序要算十几万个字。字典里只有四万多个字，不会一直涨。
var runes sync.Map

// runePinyin 返回一个汉字的全拼，没有拼音的字符返回空字符串。
func runePinyin(r rune) string {
	if r < 0x80 {
		return ""
	}
	if s, ok := runes.Load(r); ok {
		return s.(string)
	}
	py := pinyin.SinglePinyin(r, pinyinArgs)
	if len(py) == 0 {
		return ""
	}
	s := asciiLower(py[0])
	runes.Store(r, s)
	return s
}

// asciiLower 只留 a–z（go-pinyin 的 ü 已写成 v）。
func asciiLower(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
