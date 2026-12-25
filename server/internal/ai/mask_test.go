package ai

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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
		"http://10.1.2.3:8080/a 和 192.168.0.1、172.31.0.9，不含 8.8.8.8、172.32.0.1，编号1.10.7.2.3": "http://[内网IP1]:8080/a 和 [内网IP2]、[内网IP3]，不含 8.8.8.8、172.32.0.1，编号1.[内网IP4]",
		"fd00::12，时间 10:30:05":                         "[内网IP1]，时间 10:30:05",
		"2027-01-11 开会，预算 1,200,000 元，电话 010-12345678": "2027-01-11 开会，预算 1,200,000 元，电话 010-12345678",
		"文中写着 [手机号1]，打 13812345678":                    "文中写着 [手机号1]，打 [手机号2]",
		"": "",
		// 旁边隔着空格、横线还有别的数字
		"房间 2150 13800001111，150-13800001111":        "房间 2150 [手机号1]，150-[手机号1]",
		"工号 1600123 13800001111，工号 2086 13800001111": "工号 1600123 [手机号1]，工号 2086 [手机号1]",
		"186 138 0000 1111":                             "186 [手机号1]",
		"110105200503070150 13800001111":                "[身份证号1] [手机号1]",
		"100001 20270111 110105 19900307 002X":          "100001 20270111 [身份证号1]",
		"张三 13800001111 6222 0200 0000 0000 123":        "张三 [手机号1] [银行卡号1]",
		"工号1001 6222 0200 0000 0000":                    "工号[银行卡号1]",
		"6222 0200 0000 0000 2027年开户":                   "[银行卡号1]年开户",
		"6222 0200 0000 0000 138 0000 1111":             "[银行卡号1] [手机号1]",
		"6222 0200 0000 0000 6222 0200 0000 0001 备用":    "[银行卡号1] 备用",
		"6222 0813 9805 0112":                           "[银行卡号1]",
		"20270111-20270112 值班，2027-01-11 2027-01-12 休息": "20270111-20270112 值班，2027-01-11 2027-01-12 休息",
		"110105199003070021，1101 0519 9003 0700 21":     "[身份证号1]，[银行卡号1]",
		"12345678901234567890123":                       "[银行卡号1]",
		// 分不清的，写在 ai.md 里
		"房间 150 2027-01-11，卡 188 6222 9241 0000 0001": "房间 [手机号1]，卡 [手机号2] 0000 0001",
		// 分组的位置和分隔的写法
		"110105 1990 0307 0021，110105 900307 002":    "[身份证号1]，[身份证号2]",
		"13800 001111，138 000 01111，1380 0001 111":   "[手机号1]，[手机号1]，[手机号1]",
		"622202 0000000000123，62220200 00000000 123": "[银行卡号1]，[银行卡号1]",
		"138  0000  1111":                   "[手机号1]",
		"138\t0000\t1111":                   "[手机号1]",
		"138\u20090000\u202f1111":           "[手机号1]",
		"138\u200b0000\ufeff1111":           "[手机号1]",
		"138\u00ad0000\u20111111":           "[手机号1]",
		"138–0000—1111":                     "[手机号1]",
		"138\u22120000\u22121111":           "[手机号1]",
		"（138）0000-1111，+86(138)00001111":   "[手机号1]，[手机号1]",
		"138\n0000\n1111，单价 150.00 2000.00": "138\n0000\n1111，单价 150.00 2000.00",
		"0086 13800001111，0086-138-0000-1111，008613800001111，013800001111": "[手机号1]，[手机号1]，[手机号1]，[手机号1]",
		"1380000111113900002222":                                             "[银行卡号1]",
		"网关：fd00::1，fd00::2：主机，地址:fd00::3":                                   "网关：[内网IP1]，[内网IP2]：主机，地址:[内网IP3]",
		"::1 和 http://[::1]:80，::ffff:10.0.0.1":                              "[内网IP1] 和 http://[[内网IP1]]:80，::ffff:[内网IP2]",
		"192.168.001.010 就是 192.168.1.10，网关：10.1.2.3。备用":                     "[内网IP1] 就是 [内网IP2]，网关：[内网IP3]。备用",
		"2001:db8::1，std::abs，aa:bb:cc:dd:ee:ff，300.1.1.1":                   "2001:db8::1，std::abs，aa:bb:cc:dd:ee:ff，300.1.1.1",
		"请转给 li-lei@example.com，不要发给 lilei@example.com":                      "请转给 [邮箱1]，不要发给 [邮箱2]",
		"zhangsan@example。com，a@sub_domain.example.com，联系人——b@example.com——": "[邮箱1]，[邮箱2]，联系人——[邮箱3]——",
		"写着 [手机号 1]，【手机号２】，打 13800001111":                                    "写着 [手机号 1]，【手机号２】，打 [手机号3]",
		"卡 1234567890123456，邮箱 1234567890123456@example.com":                 "卡 [银行卡号1]，邮箱 [邮箱1]",
		// 邮箱旁边隔着句号、破折号的号码
		"邮箱 lisi@example.com。138 0000 1111 是手机":                                              "邮箱 [邮箱1]。[手机号1] 是手机",
		"lisi@example.com。110105 19900307 0021":                                              "[邮箱1]。[身份证号1]",
		"lisi@example.com——6222 0200 0000 0000":                                              "[邮箱1]——[银行卡号1]",
		"电话 138 0000 1111。lisi@example.com":                                                  "电话 [手机号1]。[邮箱1]",
		"电话 138 0000 1111——lisi@example.com":                                                 "电话 [手机号1]——[邮箱1]",
		"身份证 110105 19900307 0021。lisi@example.com，请写信到 a@example.com。VPN 的问题找他":             "身份证 [身份证号1]。[邮箱1]，请写信到 [邮箱2]。VPN 的问题找他",
		"a@example.com。2027年1月以前回复，a@example.com。b@example.com，a@example.com——b@example.com": "[邮箱1]。2027年1月以前回复，[邮箱1]。[邮箱2]，[邮箱1]——[邮箱2]",
		"zhangsan@mail。163。com。138 0000 1111，lisi@example.com-138 0000 1111":                 "[邮箱1]。[手机号1]，[邮箱2]-[手机号1]",
		"zhangsan@example。com 就是 zhangsan@example.com，192。168。1。1 就是 192.168.1.1":            "[邮箱1] 就是 [邮箱1]，[内网IP1] 就是 [内网IP1]",
		"网段 fd12:3456:789a::/48 已分配，fd00:1::：主机，2001:db8:1::/48":                             "网段 [内网IP1]/48 已分配，[内网IP2]：主机，2001:db8:1::/48",
		"6250 0144 4317 8193 191，0138 0000 1111，013800001111":                                "[银行卡号1]，[手机号1]，[手机号1]",
		"打 0(138)0000-1111": "打 [手机号1]",
		"张三 6222020000000000 5000\n张三 6222020000000000 3000":         "张三 [银行卡号1] 5000\n张三 [银行卡号1] 3000",
		"李四 6222020000000000 2027-01-11 转账，工号 1001 6222020000000000": "李四 [银行卡号1] 2027-01-11 转账，工号 1001 [银行卡号1]",
		"008613801011111，13801011111":                                "[手机号1]，[手机号1]",
		// 旁边的工号、邮编、日期不和号码的第一组凑成身份证号
		"100231 2027-01-11 6222 0200 0000 0000 125":                         "100231 2027-01-11 [银行卡号1]",
		"12 1002 2027-01-11 6222 0200 0000 0007":                            "12 1002 2027-01-11 [银行卡号1]",
		"100206 2027-01-11 3 138 0000 1111":                                 "100206 2027-01-11 3 [手机号1]",
		"440301 510620 138-0000-1111":                                       "440301 510620 [手机号1]",
		"0138 0000 1111 622202 0000000000123":                               "[手机号1] [银行卡号1]",
		"6222 0200 0000 0007 136 1440 8776":                                 "[银行卡号1] [手机号1]",
		"110105 1990 0307 0021 6222 0200 0000 0007":                         "[身份证号1] [银行卡号1]",
		"110105 19900307 3357 6222 0200 0000 0007":                          "[银行卡号1]", // 分不清从哪里断开的一起换掉
		"110105 19900307 3357 6222 0200 0000 0007 5000 6222 0200 0000 0015": "[银行卡号1]",
		"张三 6222 0200 0000 0007 5000 6222 0200 0000 0015 3000":              "张三 [银行卡号1]",
		"20270111 62220200 00000007，(138)3316 3422 6222 0200 0000 0007":     "[银行卡号1]，[手机号1] [银行卡号2]",
		"6222 0200 0000 0007 110105199003070021":                            "[银行卡号1] [身份证号1]",
		"6222 0200 0000 0007 110105 19900307 0021":                          "[银行卡号1] [身份证号1]",
		"13010519900 3070029":                                               "[身份证号1]", // 开头 11 位连着写的不当成手机号
		// 域名是 IP 的邮箱
		"连不上 root@192.168.1.10。VPN 已开，root@192.168.1.10。zhangsan@example.com": "连不上 [邮箱1]。VPN 已开，[邮箱1]。[邮箱2]",
		"root@192.168.1.10.nip.io，a@1.2.3.13800001111":                        "[邮箱1]，[邮箱2]",
		// 域名里的点全角半角混着写
		"lisi@vip。163.com，lisi@vip.163。com，lisi@mail。example.com.cn": "[邮箱1]，[邮箱1]，[邮箱2]",
		`net use Z: \\192.168.1.10\share`:                            `net use Z: \\[内网IP1]\share`,
		"11010519900307002X，核对 11010519900307002x":                   "[身份证号1]，核对 [身份证号1]",
		"110 105 1990 0307 0025，110 105 1990 0307 0021":              "[身份证号1]，110 105 1990 0307 0021", // 别的分组要校验码对得上
	} {
		out, m := mask([]Message{{"user", in}})
		if out[0].Content != want {
			t.Errorf("%s → %s，应为 %s", in, out[0].Content, want)
		}
		back := (&restorer{masker: m}).show(out[0].Content)
		if slices.ContainsFunc(marker.FindAllString(want, -1), func(v string) bool { return strings.Count(want, v) > 1 }) {
			in, back = digitsOf(in), digitsOf(back) // 同一个号码换回来都是第一次的写法
		}
		if back != in {
			t.Errorf("%q 换回来是 %q", in, back)
		}
	}
	if got := mustMask(strings.Repeat("4392 ", 40000) + strings.Repeat("a@b。1.c", 20000)); strings.Contains(got, "4392 4392 4392 4392") {
		t.Error("很长的卡号没有换掉")
	}
	for i := range 10000 {
		in := fmt.Sprintf("分机 %04d 13800001111", i)
		if out, _ := mask([]Message{{"user", in}}); !strings.HasSuffix(out[0].Content, "[手机号1]") {
			t.Fatalf("%s → %s", in, out[0].Content)
		}
	}
	big := strings.Repeat("1380 ", 20000) + strings.Repeat("a@", 20000) + strings.Repeat("f:", 20000)
	if start := time.Now(); mustMask(big) == "" || time.Since(start) > 5*time.Second {
		t.Errorf("14 万字用了 %s", time.Since(start))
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

func mustMask(s string) string {
	out, _ := mask([]Message{{"user", s}})
	return out[0].Content
}

// digitsOf 是 s 里的数字，手机号前面的 86 和 0 不算。
func digitsOf(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, strings.NewReplacer("0086", "", "86", "", "013", "13").Replace(s))
}

// 名单、工资表是一行行的号码，格子之间只有空格，前后又有别的数字：不管怎么排，都不能剩下完整的号码。
func TestMaskRows(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // 测试数据
	num := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = "0123456789"[rnd.IntN(10)]
		}
		return string(b)
	}
	for range 5000 {
		phone, card, id := "13"+num(9), "6222"+num(12+3*rnd.IntN(2)), "110105"+fmt.Sprintf("19%02d%02d%02d", rnd.IntN(100), 1+rnd.IntN(12), 1+rnd.IntN(28))+num(4)
		cells := []string{"张三", phone, strings.TrimSpace(card[:4] + " " + card[4:8] + " " + card[8:12] + " " + card[12:16] + " " + card[16:]), id, num(3), num(4), num(7)}
		rnd.Shuffle(len(cells), func(i, j int) { cells[i], cells[j] = cells[j], cells[i] })
		row := strings.Join(cells, " ")
		out := mustMask(row)
		for _, v := range []string{phone, card, id} {
			if strings.Contains(bare(out), v) {
				t.Fatalf("%s → %s，剩下了 %s", row, out, v)
			}
		}
	}
}

// 格子里有工号、邮编、日期，号码分组写：不能只换掉开头的一截。
func TestMaskGroupedRows(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // 测试数据
	num := func(n int) string {
		return fmt.Sprintf("%0*d", n, rnd.IntN(int(math.Pow10(n))))
	}
	for _, kind := range []string{"2 4 D C", "3 3 D C", "1 5 D C", "6 D C", "6 D 1 P", "6 6 P", "C P", "P C", "I C", "C I", "I 4 4 4", "I P", "C 4 C", "C 4 4 C", "C 4 4 4 C", "C 4 C 4 C 4", "8 E", "Y E", "8 E 4", "B C"} {
		for range 1000 {
			var cells, left []string
			for _, x := range strings.Fields(kind) {
				day := fmt.Sprintf("%02d-%02d", 1+rnd.IntN(12), 1+rnd.IntN(28))
				switch x {
				case "D":
					cells = append(cells, "20"+num(2)+"-"+day)
				case "Y":
					cells = append(cells, "20"+num(2)+strings.ReplaceAll(day, "-", ""))
				case "P":
					tail := num(4) + " " + num(4)
					cells, left = append(cells, "13"+num(1)+" "+tail), append(left, tail)
				case "B":
					head := "(13" + num(1) + ")" + num(4)
					cells, left = append(cells, head+" "+num(4)), append(left, head)
				case "C", "E":
					card := "6222" + num(12)
					for !luhn(card) {
						card = "6222" + num(12)
					}
					if x == "E" {
						cells, left = append(cells, card[:8]+" "+card[8:]), append(left, card[8:])
						continue
					}
					tail := card[4:8] + " " + card[8:12] + " " + card[12:]
					cells, left = append(cells, card[:4]+" "+tail), append(left, tail, " "+card[12:]) // 后一张可能只剩最后一组
				case "I":
					tail := "19" + num(2) + strings.ReplaceAll(day, "-", "") + num(3) + "X"
					cells, left = append(cells, "110105"+tail), append(left, tail)
				default:
					n, _ := strconv.Atoi(x)
					cells = append(cells, num(n))
				}
			}
			row := strings.Join(cells, " ")
			out := mustMask(row)
			for _, v := range left {
				if strings.Contains(out, v) {
					t.Fatalf("%s：%s → %s", kind, row, out)
				}
			}
		}
	}
}

// 流里的占位符不管在哪里断开，换回来的都一样，而且从来不露出一半。
func TestRestoreStream(t *testing.T) {
	_, m := mask([]Message{{"user", "13812345678 a@b.com"}})
	text := "\\\\[邮箱1]\\共享，请打[手机号1]或写信到[邮箱 1]，也写成\\[手机号1\\]、【邮箱1】、［手机号1］、[ 手机号１ ]，见 [1][2]；[手机号9]没有，数组[" + strings.Repeat("长", 20) + "，最后[手机"
	want := "\\\\a@b.com\\共享，请打13812345678或写信到a@b.com，也写成13812345678、a@b.com、13812345678、13812345678，见 [1][2]；[手机号9]没有，数组[" + strings.Repeat("长", 20) + "，最后[手机"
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
