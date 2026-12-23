package iprange

import (
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.0/8":           "10.0.0.0/8",
		" 10.10.3.5/16 ":       "10.10.0.0/16",
		"192.168.1.7":          "192.168.1.7",
		"192.168.1.7/32":       "192.168.1.7",
		"0.0.0.0/0":            "0.0.0.0/0",
		"FD00:0:0::/8":         "fd00::/8",
		"::1":                  "::1",
		"::/0":                 "::/0",
		"::ffff:10.0.0.0/104":  "10.0.0.0/8",
		"::ffff:a00:0/104":     "10.0.0.0/8",
		"::ffff:0.0.0.0/96":    "0.0.0.0/0",
		"::ffff:192.168.1.7":   "192.168.1.7",
		"10.0.0.0/08":          "",
		"10.0.0.0/+8":          "",
		"10.0.0.0/33":          "",
		"10.0.0.0/255.0.0.0":   "",
		"010.0.0.1":            "",
		"10.0.0":               "",
		"10.0.0.0/":            "",
		"::ffff:10.0.0.0/95":   "",
		"::ffff:10.0.0.0/8":    "",
		"fe80::1%eth0":         "",
		"fe80::1%eth0/64":      "",
		"":                     "",
		"10.0.0.1-10.0.0.9":    "",
		"10.0.0.1, 10.0.0.2":   "",
		"im.example.internal":  "",
		"10.0.0.0/8 /":         "",
		"2001:db8::1234:5/112": "2001:db8::1234:0/112",
	} {
		got := ""
		if p, ok := Parse(in); ok {
			got = Format(p)
		}
		if got != want {
			t.Errorf("Parse(%q) = %q，应为 %q", in, got, want)
		}
	}
}

func TestClean(t *testing.T) {
	got, ok := Clean([]string{"10.10.0.0/16", "10.10.3.5/16", "10.0.0.1", "10.0.0.1/32", "::ffff:10.0.0.1", "::ffff:10.10.0.0/112"})
	if want := []string{"10.10.0.0/16", "10.0.0.1"}; !ok || !slices.Equal(got, want) {
		t.Errorf("Clean = %v %v，应为 %v", got, ok, want)
	}
	if got, ok := Clean(nil); !ok || got == nil || len(got) != 0 {
		t.Errorf("空名单 = %#v %v，应为空数组", got, ok)
	}
	if _, ok := Clean([]string{"10.0.0.1", "10.0.0.0/08"}); ok {
		t.Error("有不认的写法时应该返回 false")
	}
}

func TestContains(t *testing.T) {
	for _, c := range []struct {
		entry, ip string
		want      bool
	}{
		{"10.0.0.0/8", "10.200.1.1", true},
		{"10.0.0.0/8", "::ffff:10.200.1.1", true}, // 双栈监听时来源地址可能是映射写法
		{"::ffff:10.0.0.0/104", "10.200.1.1", true},
		{"::ffff:10.0.0.0/104", "11.0.0.1", false},
		{"10.0.0.0/08", "10.200.1.1", false},
		{"192.168.1.7", "192.168.1.7", true},
		{"192.168.1.7", "192.168.1.8", false},
		{"fe80::/10", "fe80::1%eth0", true},
		{"::/0", "10.0.0.1", false},
		{"0.0.0.0/0", "::1", false},
		{"10.0.0.0/8", "不是地址", false},
	} {
		if got := Contains([]string{"bad-entry", c.entry}, c.ip); got != c.want {
			t.Errorf("Contains(%q, %q) = %v", c.entry, c.ip, got)
		}
	}
	if Contains(nil, "10.0.0.1") {
		t.Error("空名单应该不包含任何地址")
	}
}

// 存得进去的写法，登录时一定认：每条规范写法再解析一次不变，并且包含它自己的地址。
func TestParseRoundTrip(t *testing.T) {
	for _, in := range []string{"10.0.0.0/8", "::ffff:10.0.0.0/104", "192.168.1.7", "fd00::/8", "::1", "0.0.0.0/0"} {
		p, ok := Parse(in)
		if !ok {
			t.Fatalf("%q 不认", in)
		}
		again, ok := Parse(Format(p))
		if !ok || again != p || !Contains([]string{Format(p)}, p.Addr().String()) {
			t.Errorf("%q 存成 %q 以后不认", in, Format(p))
		}
	}
}
