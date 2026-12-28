package hanzi

import (
	"testing"
	"unicode"
)

func TestUnradical(t *testing.T) {
	for in, want := range map[string]string{
		"⼯资 ⾼级 ⼈事 ⾦额 ⽉报": "工资 高级 人事 金额 月报",
		"⻓期 ⻅⾯ ⻋⻔ ⻰⻢":    "长期 见面 车门 龙马",
		"全角：（１）²ﬁ，①":     "全角：（１）²ﬁ，①", // 别的兼容字符不动
		"":               "",
	} {
		if got := Unradical(in); got != want {
			t.Errorf("Unradical(%q) = %q，应为 %q", in, got, want)
		}
	}
	for r := rune(0x2F00); r <= 0x2FD5; r++ {
		if got := []rune(Unradical(string(r))); len(got) != 1 || got[0] < 0x4E00 || got[0] > 0x9FFF {
			t.Errorf("U+%04X 换成 %q", r, string(got))
		}
	}
	for from, to := range supplement {
		if from < 0x2E80 || from > 0x2EFF || to < 0x4E00 || to > 0x9FFF || !unicode.Is(unicode.Han, to) {
			t.Errorf("对照表 U+%04X → %c", from, to)
		}
	}
}
