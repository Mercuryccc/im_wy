package org

import (
	"strings"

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
			py := pinyin.SinglePinyin(r, pinyinArgs)
			if len(py) == 0 {
				continue
			}
			s := asciiLower(py[0])
			if s == "" {
				continue
			}
			ini.WriteByte(s[0])
			f.WriteString(s)
		}
	}
	return f.String(), ini.String()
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
