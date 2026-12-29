package notice

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"im/server/internal/pace"
)

// 样例和前端 web/apps/client/src/notices/body.test.ts 相同，两边的判断要一样。
func TestLimitTables(t *testing.T) {
	td := func(col, row int, text string) string {
		s := "<td"
		if col > 1 {
			s += fmt.Sprintf(` colspan="%d"`, col)
		}
		if row > 1 {
			s += fmt.Sprintf(` rowspan="%d"`, row)
		}
		return s + ">" + text + "</td>"
	}
	table := func(rows ...string) string {
		return "<table><tbody><tr>" + strings.Join(rows, "</tr><tr>") + "</tr></tbody></table>"
	}
	many := func(n int, row func(i int) string) (out []string) {
		for i := range n {
			out = append(out, row(i))
		}
		return out
	}
	cells := func(n, col, row int) string { return strings.Repeat(td(col, row, "a"), n) }
	stairs, thead := "", ""
	for c := range 100 {
		thead += td(1, 100-c, "")
	}
	for k := 1; k < 100; k++ {
		stairs += "<tr>" + td(k, 1000, "") + "</tr>"
	}
	duty := "<table><thead><tr>" + td(1, 2, "日期") + td(2, 1, "机房") + "</tr><tr><td>白班</td><td>夜班</td></tr></thead><tbody><tr>" +
		td(1, 3, "一月") + "<td>张</td><td>李</td></tr><tr><td>王</td><td>赵</td></tr><tr><td>孙</td><td>周</td></tr></tbody></table>"
	wide, plain := strings.Repeat("<tr>"+td(100, 1000, "a")+"</tr>", 300), strings.Repeat("<tr><td>a</td></tr>", 300)
	inner := func(s string) string { return table(td(2, 1, s)) }
	for _, c := range []struct{ name, in, want string }{
		{"正好 100 列", table(td(50, 2, "a")+td(50, 1, "b"), td(50, 1, "c")), ""},
		{"多一列", table(td(50, 2, "a")+td(50, 1, "b"), td(51, 1, "c")), table("<td>a</td><td>b</td>", "<td>c</td>")},
		{"只有一行一格", table(td(100, 1000, "a")), ""},
		{"300 行、每行一格 100×1000", "<table><tbody>" + wide + "</tbody></table>", "<table><tbody>" + plain + "</tbody></table>"},
		{"45 行、每行 44 格 20×50", table(many(45, func(int) string { return cells(44, 20, 50) })...), table(many(45, func(int) string { return cells(44, 1, 1) })...)},
		{"合并表头、跨 3 行的值班表", duty, ""},
		{"没写 tbody 的", "<table><tr>" + td(60, 1, "a") + td(60, 1, "b") + "</tr></table>", table("<td>a</td><td>b</td>")},
		{"外层正常、里层太宽", "<p>前</p>" + inner(table(td(60, 1, "a")+td(60, 1, "b"))) + "<p>后</p>", "<p>前</p>" + inner(table("<td>a</td><td>b</td>")) + "<p>后</p>"},
		{"外层太宽、里层正常", table(td(100, 1, inner("a")) + "<td>b</td>"), table("<td>" + inner("a") + "</td><td>b</td>")},
		{"跨行不出 thead", "<table><thead><tr>" + thead + "</tr></thead><tbody>" + stairs + "</tbody></table>",
			spanAttrs.ReplaceAllString("<table><thead><tr>"+thead+"</tr></thead><tbody>"+stairs+"</tbody></table>", "")},
		{"thead 里跨行写大了", "<table><thead><tr>" + cells(60, 1, 3) + "</tr></thead><tbody><tr>" + strings.Repeat("</tr><tr>"+cells(60, 1, 1), 5) + "</tr></tbody></table>", ""},
		{"正文里写的不算", `<p>用 colspan=&#34;100&#34; 合并</p>` + table("<td>a</td>"), ""},
		{"套得太深", strings.Repeat("<blockquote>", 600) + table(td(3, 1, "a")), strings.Repeat("<blockquote>", 600) + table("<td>a</td>")},
	} {
		if c.want == "" {
			c.want = c.in
		}
		got, _ := cleanBody(c.in)
		if got != c.want {
			t.Errorf("%s：\n得到 %.600s\n应为 %.600s", c.name, got, c.want)
		}
		if again, _ := cleanBody(got); again != got {
			t.Errorf("%s：再净化一次变了", c.name)
		}
	}
	// 不按跨的行数、列数一格一格地数。
	pace.Within(t, "跨 100 列、1000 行的和不跨的比", 10, func() { cleanBody("<table>" + plain + "</table>") }, func() { cleanBody("<table>" + wide + "</table>") })
}

// 太长的正文不改表格，直接按太长退回：改表格要解析整篇，几个没关的标签就会让每个段落变成很多节点。
func TestLongBodyTables(t *testing.T) {
	open := strings.Repeat("<b><i><u><s><em><strong>", 3)
	table := `<table><tr><td colspan="100">a</td><td>b</td></tr></table>`
	long := "<p>" + open + "x" + strings.Repeat("<p>x", 260000)
	clean := func(in string) (string, uint64) {
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		body, _ := cleanBody(in)
		runtime.ReadMemStats(&b)
		return body, b.TotalAlloc - a.TotalAlloc
	}
	_, least := clean(long) // 没有表格的本来就不解析
	if body, n := clean(long + table); utf8.RuneCountInString(body) <= maxBody || !strings.Contains(body, `colspan="100"`) || n > 2*least {
		t.Errorf("处理后 %d 字节，用了 %d 字节内存，没有表格的用了 %d", len(body), n, least)
	}
	// 没有超过上限的照常处理，变长以后超过的也不收。
	if body, _ := cleanBody("<p>" + open + "x" + strings.Repeat("<p>x", 20000) + table); utf8.RuneCountInString(body) <= maxBody || strings.Contains(body, "colspan") {
		t.Errorf("上限以内的处理后 %d 字节", len(body))
	}
}
