package org

import "testing"

func TestPinyin(t *testing.T) {
	for _, c := range []struct{ name, full, initials string }{
		{"王强", "wangqiang", "wq"},
		{"李娜", "lina", "ln"},
		{"吕梁", "lvliang", "ll"}, // ü 写成 v
		{"欧阳修", "ouyangxiu", "oyx"},
		{"Tom 王", "tomwang", "tw"},
		{"IT0021", "it0021", "i"},
		{"张-三·丰", "zhangsanfeng", "zsf"},
		{"", "", ""},
		{"😀", "", ""},
	} {
		full, ini := Pinyin(c.name)
		if full != c.full || ini != c.initials {
			t.Errorf("Pinyin(%q) = %q, %q，应为 %q, %q", c.name, full, ini, c.full, c.initials)
		}
	}
}
