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
			`<Relationship Id="rId4" Type="` + nsRel + `/theme" Target="theme/theme1.xml"/></Relationships>`,
		"xl/sharedStrings.xml": `<sst xmlns="` + nsMain + `"><si><t>张伟</t></si><si><r><t>信息</t></r><r><rPr><b/></rPr><t>技术部</t></r><rPh sb="0" eb="1"><t>zhuyin</t></rPh></si></sst>`,
		"xl/styles.xml": `<styleSheet xmlns="` + nsMain + `"><numFmts count="3"><numFmt numFmtId="176" formatCode="yyyy&quot;年&quot;m&quot;月&quot;d&quot;日&quot;;@"/>` +
			`<numFmt numFmtId="177" formatCode="[Red]0.00&quot;day&quot;"/><numFmt numFmtId="178" formatCode="[$-F800]dddd\,\ mmmm\ dd"/></numFmts>` +
			`<cellXfs count="5"><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="176"/><xf numFmtId="177"/><xf numFmtId="178"/></cellXfs></styleSheet>`,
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
	got := fmt.Sprintf("%q", rows)
	want := `[{'\x01' ["张伟" "" "信息技术部"]} {'\x05' ["13800000100" "2026-12-01" "2026-12-01" "3.5" "2026-12-01"]} {'\x06' ["张伟x" "1" "" "0.5"]}]`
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
	big := book(t, `<row r="1"><c r="A1" t="inlineStr"><is><t>`+strings.Repeat("a", partMax)+`</t></is></c></row>`, "")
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
