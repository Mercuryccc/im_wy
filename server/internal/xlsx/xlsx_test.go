package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"im/server/internal/pace"
)

func TestWriteThenRead(t *testing.T) {
	data := Write(Sheet{Name: "人员", Dates: []int{2}, Rows: [][]string{{"姓名", "工号", "入职日期"}, {"王强", "0012", "2026-12-01"}, {"<李娜> & 'a'", "=1+1", " 首尾 "}}},
		Sheet{Name: "部门", Rows: [][]string{{"部门路径"}}})
	b, err := Open(data)
	if err != nil || !b.Has("人员") || !b.Has("部门") || b.Has("别的") {
		t.Fatalf("Open = %+v %v", b, err)
	}
	rows, err := b.Rows("人员", 10)
	if err != nil || len(rows) != 3 {
		t.Fatalf("Rows = %v %v", rows, err)
	}
	if !slices.Equal(rows[1].Cells, []string{"王强", "0012", "2026-12-01"}) || !slices.Equal(rows[2].Cells, []string{"<李娜> & 'a'", "=1+1", " 首尾 "}) ||
		rows[2].N != 3 || rows[2].Cell(2) != "首尾" || rows[2].Cell(9) != "" {
		t.Errorf("Rows = %+v", rows)
	}
	if _, err := b.Rows("人员", 2); !errors.Is(err, ErrRows) {
		t.Errorf("超过行数 = %v", err)
	}
	if _, err := b.Rows("别的", 2); !errors.Is(err, ErrFormat) {
		t.Errorf("没有的工作表 = %v", err)
	}
	parts, err := Open(Write(Sheet{Name: "用量", Numbers: []int{1}, Rows: [][]string{{"姓名", "次数"}, {"12", "34"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := parts.Rows("用量", 10); err != nil || !slices.Equal(rows[0].Cells, []string{"姓名", "次数"}) || !slices.Equal(rows[1].Cells, []string{"12", "34"}) {
		t.Errorf("有数字的 = %+v %v", rows, err)
	}
	if s := (Sheet{Numbers: []int{1}, Rows: [][]string{{"姓名", "次数"}, {"12", "34"}}}).xml(); !strings.Contains(s, `<c r="B2" s="0"><v>34</v></c>`) || strings.Count(s, "inlineStr") != 3 {
		t.Errorf("数字写成了 %s", s)
	}
	if colName(0) != "A" || colName(25) != "Z" || colName(26) != "AA" || colIndex("AB12") != 27 || colIndex("") != -1 {
		t.Error("列名换算")
	}
}

// book 按 Excel 存盘的样子拼一个工作簿：共享字符串、日期样式、省略的单元格和行号。
func book(t *testing.T, sheet, extraWorkbook string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"xl/workbook.xml": `<workbook xmlns="` + nsMain + `" xmlns:r="` + nsRel + `">` + extraWorkbook + `<sheets><sheet name="人员" sheetId="7" r:id="rId3"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Type="` + nsRel + `/sharedStrings" Target="sharedStrings.xml"/>` +
			`<Relationship Id="rId2" Type="` + nsRel + `/styles" Target="styles.xml"/><Relationship Id="rId3" Type="` + nsRel + `/worksheet" Target="/xl/worksheets/a.xml"/>` +
			`<Relationship Id="rId4" Type="` + nsRel + `/theme" Target="theme/theme1.xml"/>` + extraRels + `</Relationships>`,
		"xl/sharedStrings.xml": `<sst xmlns="` + nsMain + `"><si><t>张伟</t></si><si><r><t>信息</t></r><r><rPr><b/></rPr><t>技术部</t></r><rPh sb="0" eb="1"><t>zhuyin</t></rPh></si></sst>`,
		"xl/styles.xml": `<styleSheet xmlns="` + nsMain + `"><numFmts count="3"><numFmt numFmtId="176" formatCode="yyyy&quot;年&quot;m&quot;月&quot;d&quot;日&quot;;@"/>` +
			`<numFmt numFmtId="177" formatCode="[Red]0.00&quot;day&quot;"/><numFmt numFmtId="178" formatCode="[$-F800]dddd\,\ mmmm\ dd"/>` + extraFormats + `</numFmts>` +
			`<cellXfs count="5"><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="176"/><xf numFmtId="177"/><xf numFmtId="178"/>` + extraStyles + `</cellXfs></styleSheet>`,
		"xl/worksheets/a.xml": `<worksheet xmlns="` + nsMain + `"><sheetData>` + sheet + `</sheetData></worksheet>`,
	} {
		w, err := zw.Create(name)
		if err == nil {
			_, err = io.WriteString(w, body)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 测试往工作簿里多加的内容，由各测试自己设、用完清空。
var extraFormats, extraStyles, extraRels string

func TestReadExcelFile(t *testing.T) {
	sheet := `<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c><c r="BZ1"><v>9</v></c></row>` +
		`<row r="3"><c r="A3" s="1"/><c r="B3" t="s"><v>99</v></c></row>` + // 只有格式、没有内容的行
		`<row r="5"><c r="A5"><v>1.38000001E10</v></c><c r="B5" s="1"><v>46357</v></c><c r="C5" s="2"><v>46357.5</v></c><c r="D5" s="3"><v>3.5</v></c><c r="E5" s="4"><v>46357</v></c></row>` +
		`<row><c t="str"><f>A1&amp;"x"</f><v>张伟x</v></c><c t="b"><v>1</v></c><c><v></v></c><c t="n" s="1"><v>0.5</v></c></row>`
	b, err := Open(book(t, sheet, ""))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := b.Rows("人员", 3)
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, r := range rows {
		got += fmt.Sprintf("%d %q %v %v\n", r.N, r.Cells, r.Odd, r.Dates)
	}
	want := `1 ["张伟" "" "信息技术部"] [] []
5 ["13800000100" "2026-12-01" "2026-12-01" "3.5" "2026-12-01"] [3] [1 2 4]
6 ["张伟x" "1" "" "0.5"] [] []
`
	if got != want {
		t.Errorf("Rows =\n%s，应为\n%s", got, want)
	}
	if b, err = Open(book(t, `<row r="1"><c r="A1" s="1"><v>44895</v></c></row>`, `<workbookPr date1904="1"/>`)); err != nil {
		t.Fatal(err)
	}
	if rows, err = b.Rows("人员", 3); err != nil || rows[0].Cell(0) != "2026-12-01" {
		t.Errorf("1904 日期 = %v %v", rows, err)
	}
}

func TestBadFiles(t *testing.T) {
	good := Write(Sheet{Name: "人员", Rows: [][]string{{"姓名"}}})
	var empty bytes.Buffer
	if err := zip.NewWriter(&empty).Close(); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"空文件": nil, "不是压缩包": []byte("姓名,工号\n"), "截断": good[:len(good)/2], "压缩包里没有工作簿": empty.Bytes()} {
		if _, err := Open(data); !errors.Is(err, ErrFormat) {
			t.Errorf("%s = %v", name, err)
		}
	}
	b, err := Open(book(t, `<row r="1"><c r="A1">`, ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Rows("人员", 3); !errors.Is(err, ErrFormat) {
		t.Errorf("XML 不完整 = %v", err)
	}
	// 压缩包只有几十 KB，解压后超过上限。
	big := book(t, `<row r="1"><c r="A1" t="inlineStr"><is><t>`+strings.Repeat("a", 64<<20)+`</t></is></c></row>`, "")
	if len(big) > 1<<20 {
		t.Fatalf("压缩后 %d 字节", len(big))
	}
	if b, err = Open(big); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Rows("人员", 3); !errors.Is(err, ErrTooLarge) {
		t.Errorf("解压后太大 = %v", err)
	}
}

// 工号从人事表带格式粘贴过来时是数字：补零的格式照显示的内容还原，别的特殊格式标出来。
func TestNumberFormats(t *testing.T) {
	defer func() { extraFormats, extraStyles = "", "" }()
	codes := []string{"0000", "0000_ ;[Red]-0000", "[&gt;9]000;000", "General", "0_);(0)", "@", "&quot;IT&quot;0000", "000-0000", "#,##0", "0.00", "[DBNum1]General",
		"[$GH]0000", "[$¥-804]0000", "[$-804]0000", "m&quot;月&quot;d&quot;日&quot;", "0000" + strings.Repeat("_a", codeMax/2)}
	for i, c := range codes {
		extraFormats += fmt.Sprintf(`<numFmt numFmtId="%d" formatCode="%s"/>`, 200+i, c)
		extraStyles += fmt.Sprintf(`<xf numFmtId="%d"/>`, 200+i)
	}
	extraStyles += `<xf numFmtId="3"/><xf numFmtId="1"/><xf numFmtId="49"/>` // 自带的 #,##0、0、文本
	var cells strings.Builder
	for i := range len(codes) + 3 {
		fmt.Fprintf(&cells, `<c s="%d"><v>12</v></c>`, 5+i)
	}
	cells.WriteString(`<c s="5"><v>12345</v></c><c s="5"><v>1.5</v></c><c><v>1234567890123456789</v></c><c s="5" t="str"><v>12</v></c>`)
	b, err := Open(book(t, `<row>`+cells.String()+`</row>`, ""))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := b.Rows("人员", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"0012", "0012", "012", "12", "12", "12", "12", "12", "12", "12", "12", "12", "12", "12", "12345", "1.5", "1234567890123456800", "12"}
	want = slices.Insert(want, len(codes)-5, "12", "12", "0012", "1900-01-11", "12")
	if !slices.Equal(rows[0].Cells, want) || !slices.Equal(rows[0].Odd, []int{6, 7, 8, 9, 10, 11, 12, 15, 16, 20, 21}) || !slices.Equal(rows[0].Dates, []int{14}) {
		t.Errorf("Rows = %q %v %v", rows[0].Cells, rows[0].Odd, rows[0].Dates)
	}
	// 很多样式用同一个很长的格式：每个格式只算一次。
	open := func(code string) func() {
		extraFormats = `<numFmt numFmtId="200" formatCode="` + code + `"/>`
		extraStyles = strings.Repeat(`<xf numFmtId="200"/>`, 20_000)
		data := book(t, "", "")
		return func() {
			if b, err := Open(data); err != nil || len(b.styles) != 20_005 {
				t.Fatal(err)
			}
		}
	}
	pace.Within(t, "很长的格式和很短的比", 5, open("0"), open(strings.Repeat(`_a`, 500)))
}

// 几十 KB 的文件，解压、解析后能放大到几个 GB：各种放大的办法都有上限。
func TestZipBombs(t *testing.T) {
	defer func() { extraRels = "" }()
	open := func(sheet string) *Book {
		t.Helper()
		data := book(t, sheet, "")
		if len(data) > 200<<10 {
			t.Fatalf("压缩后 %d 字节", len(data))
		}
		b, err := Open(data)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	long := strings.Repeat("a", cellMax)
	for name, sheet := range map[string]string{
		"一格的文字太长":   `<row><c t="inlineStr"><is><t>` + long + `a</t></is></c></row>`,
		"一格分成很多段":   `<row><c t="inlineStr"><is>` + strings.Repeat(`<r><t>`+long[:1000]+`</t></r>`, 200) + `</is></c></row>`,
		"文字总量太大":    strings.Repeat(`<row><c t="inlineStr"><is><t>`+long+`</t></is></c></row>`, cellsMax/cellMax+1),
		"一个标签带很多属性": `<row><c` + strings.Repeat(` a=""`, 1<<20) + `/></row>`,
	} {
		if _, err := open(sheet).Rows("人员", 1000); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := open(strings.Repeat("<a>", 1<<20)).Rows("人员", 10); !errors.Is(err, ErrFormat) {
		t.Errorf("嵌套太深 = %v", err)
	}
	b := open(`<row>` + strings.Repeat("<c/>", 1<<20) + `</row><row><c><v>1</v></c></row>`)
	if rows, err := b.Rows("人员", 10); err != nil || len(rows) != 1 || rows[0].N != 2 {
		t.Errorf("很多空格子 = %v %v", rows, err)
	}
	if used := bookMax - b.left; used < 4<<20 {
		t.Errorf("总量只算了 %d 字节", used)
	}
	b.left = 1 << 20 // 再读一次同一个部件，也计入总量
	if _, err := b.Rows("人员", 10); !errors.Is(err, ErrTooLarge) {
		t.Errorf("总量用完了 = %v", err)
	}
	extraRels = strings.Repeat(`<Relationship Id="x" Type="`+nsRel+`/sharedStrings" Target="sharedStrings.xml"/><Relationship Id="y" Type="`+nsRel+`/styles" Target="styles.xml"/>`, 20)
	if b := open(""); len(b.texts) != 2 || len(b.styles) != 5 {
		t.Errorf("重复的关系：%d 个共享字符串，%d 个样式", len(b.texts), len(b.styles))
	}
}
