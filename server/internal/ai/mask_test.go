package ai

import (
	"strings"
	"testing"
)

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		"打 13812345678 或 138-1234-5678，不行打+86 139 8765 4321": "打 [手机号1] 或 [手机号1]，不行打[手机号2]",
		"1381234 5678 或 138 12345678":                        "[手机号1] 或 [手机号1]",
		"电话:13812345678.":                                    "电话:[手机号1].",
		"１３８１２３４５６７８，ｅ＠ａ．ｃｏｍ":                                "[手机号1]，[邮箱1]",
		"8613812345678": "[手机号1]",
		"工号 1381234567，订单 138123456780012":              "工号 1381234567，订单 138123456780012",
		"身份证11010519900307123X。":                        "身份证[身份证号1]。",
		"110105 19900307 1234":                          "[身份证号1]",
		"旧证 110105900307123":                            "旧证 [身份证号1]",
		"卡 6222021234567890123，6222 0212 3456 7890 123": "卡 [银行卡号1]，[银行卡号1]",
		"6222-0212-3456-7890":                           "[银行卡号1]",
		"110105199013071234":                            "[银行卡号1]", // 不是日期，按卡号
		"a.b+c@mail.example.com，李@公司":                   "[邮箱1]，李@公司",
		"13812345678@example.com":                       "[邮箱1]",
		"http://10.1.2.3:8080/a 和 192.168.0.1、172.31.0.9，不含 8.8.8.8、172.32.0.1、1.10.1.2.3": "http://[内网IP1]:8080/a 和 [内网IP2]、[内网IP3]，不含 8.8.8.8、172.32.0.1、1.10.1.2.3",
		"fd00::12，时间 10:30:05":                         "[内网IP1]，时间 10:30:05",
		"2027-01-11 开会，预算 1,200,000 元，电话 010-12345678": "2027-01-11 开会，预算 1,200,000 元，电话 010-12345678",
		"文中写着 [手机号1]，打 13812345678":                    "文中写着 [手机号1]，打 [手机号2]",
		"": "",
	} {
		out, m := mask([]Message{{"user", in}})
		if out[0].Content != want {
			t.Errorf("%s → %s，应为 %s", in, out[0].Content, want)
		}
		if !strings.Contains(in, "[") && bare((&restorer{masker: m}).show(out[0].Content)) != bare(replaceSame(in)) {
			t.Errorf("%s 换回来是 %s", in, (&restorer{masker: m}).show(out[0].Content))
		}
	}

	// 各条消息用同一套占位符；换过的才告诉模型。
	out, _ := mask([]Message{{"system", "说明"}, {"user", "13812345678"}, {"assistant", "13912345678 和 138 1234 5678"}})
	if out[0].Content != "说明"+maskNote || out[1].Content != "[手机号1]" || out[2].Content != "[手机号2] 和 [手机号1]" {
		t.Errorf("多条 = %q", out)
	}
	if out, _ := mask([]Message{{"system", "说明"}, {"user", "没有"}}); out[0].Content != "说明" {
		t.Errorf("没换过 = %q", out)
	}
}

// replaceSame 把同一个值的另一种写法换成第一次出现的写法：换回来时只有一种。
func replaceSame(s string) string {
	return strings.NewReplacer("-", "", " ", "").Replace(s)
}

// 流里的占位符不管在哪里断开，换回来的都一样，而且从来不露出一半。
func TestRestoreStream(t *testing.T) {
	_, m := mask([]Message{{"user", "13812345678 a@b.com"}})
	text := "请打[手机号1]或写信到[邮箱 1]，见 [1][2]；[手机号9]没有，数组[" + strings.Repeat("长", 20) + "，最后[手机"
	want := "请打13812345678或写信到a@b.com，见 [1][2]；[手机号9]没有，数组[" + strings.Repeat("长", 20) + "，最后[手机"
	runes := []rune(text)
	for size := 1; size <= len(runes); size++ {
		r := &restorer{masker: m}
		got := ""
		for i := 0; i < len(runes); i += size {
			got += r.write(string(runes[i:min(i+size, len(runes))]))
			if !strings.HasPrefix(want, got) {
				t.Fatalf("每段 %d 字，露出了 %q", size, got)
			}
		}
		if got += r.rest(); got != want {
			t.Fatalf("每段 %d 字 = %q", size, got)
		}
	}
}
