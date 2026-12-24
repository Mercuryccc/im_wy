// Package xlsx 用标准库读写 Excel 工作簿（.xlsx），只做管理后台导入导出要用的部分：
// 写出文字和整数单元格；读出每个单元格显示的值（公式取保存时的结果，日期换成 YYYY-MM-DD），不管样式、图片和宏。
package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"
)

// MIME 是 .xlsx 的 Content-Type。
const MIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// Sheet 是要写出的一个工作表；第一行是表头，加粗并冻结。
type Sheet struct {
	Name string
	Rows [][]string
	// Dates 是给人填日期的列（从 0 数）。其他列设成“文本”格式，在 Excel 里填工号 0012、手机号时不会变成数字。
	Dates []int
	// Numbers 是写成数字的列（从 0 数），在 Excel 里能求和；除表头外都要是整数。
	Numbers []int
}

const (
	xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	ns      = `http://schemas.openxmlformats.org/`
	nsMain  = ns + `spreadsheetml/2006/main`
	nsRel   = ns + `officeDocument/2006/relationships`

	// 单元格样式：0 常规，1 文本，2 表头（加粗）。
	styles = xmlHead + `<styleSheet xmlns="` + nsMain + `"><fonts count="2"><font><sz val="11"/><name val="宋体"/></font>` +
		`<font><b/><sz val="11"/><name val="宋体"/></font></fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
		`<cellXfs count="3"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
		`<xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
		`<xf numFmtId="49" fontId="1" fillId="0" borderId="0" xfId="0" applyNumberFormat="1" applyFont="1"/></cellXfs></styleSheet>`
	styleGeneral, styleText, styleHead = 0, 1, 2

	widthMin, widthMax = 8, 60 // 列宽，单位是半角字符
)

func escape(v string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(v)) // 写内存不会出错；XML 里不允许的字符换成 U+FFFD
	return b.String()
}

// Write 生成工作簿。除了 Numbers 的列，内容都按文字写，以“=”开头的也不会当成公式。
func Write(sheets ...Sheet) []byte {
	var types, list, rels strings.Builder
	parts := [][2]string{}
	for i, sh := range sheets {
		n := i + 1
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&list, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escape(sh.Name), n, n)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, n, nsRel, n)
		parts = append(parts, [2]string{fmt.Sprintf("xl/worksheets/sheet%d.xml", n), sh.xml()})
	}
	parts = append([][2]string{
		{"[Content_Types].xml", xmlHead + `<Types xmlns="` + ns + `package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` + types.String() + `</Types>`},
		{"_rels/.rels", xmlHead + `<Relationships xmlns="` + ns + `package/2006/relationships"><Relationship Id="rId1" Type="` + nsRel +
			`/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", xmlHead + `<workbook xmlns="` + nsMain + `" xmlns:r="` + nsRel + `"><sheets>` + list.String() + `</sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", xmlHead + `<Relationships xmlns="` + ns + `package/2006/relationships">` + rels.String() +
			fmt.Sprintf(`<Relationship Id="rId%d" Type="%s/styles" Target="styles.xml"/></Relationships>`, len(sheets)+1, nsRel)},
		{"xl/styles.xml", styles},
	}, parts...)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := zw.Create(p[0])
		if err != nil {
			panic(err) // 写内存不会出错
		}
		_, _ = io.WriteString(w, p[1])
	}
	_ = zw.Close()
	return buf.Bytes()
}

func (sh Sheet) xml() string {
	var b strings.Builder
	b.WriteString(xmlHead + `<worksheet xmlns="` + nsMain + `"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`)
	widths := []int{}
	for _, row := range sh.Rows {
		for i, v := range row {
			if i == len(widths) {
				widths = append(widths, widthMin)
			}
			widths[i] = min(max(widths[i], textWidth(v)+2), widthMax)
		}
	}
	style := func(col int) int {
		if slices.Contains(sh.Dates, col) || slices.Contains(sh.Numbers, col) {
			return styleGeneral
		}
		return styleText
	}
	if len(widths) > 0 {
		b.WriteString(`<cols>`)
		for i, w := range widths {
			fmt.Fprintf(&b, `<col min="%d" max="%d" width="%d" style="%d" customWidth="1"/>`, i+1, i+1, w, style(i))
		}
		b.WriteString(`</cols>`)
	}
	b.WriteString(`<sheetData>`)
	for r, row := range sh.Rows {
		fmt.Fprintf(&b, `<row r="%d">`, r+1)
		for i, v := range row {
			s := style(i)
			if r == 0 {
				s = styleHead
			} else if slices.Contains(sh.Numbers, i) {
				fmt.Fprintf(&b, `<c r="%s%d" s="%d"><v>%s</v></c>`, colName(i), r+1, s, escape(v))
				continue
			}
			fmt.Fprintf(&b, `<c r="%s%d" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, colName(i), r+1, s, escape(v))
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}

// textWidth 是文字占的半角字符数，中文算两个。
func textWidth(v string) int {
	n := 0
	for _, r := range v {
		if n++; r > 0xff {
			n++
		}
	}
	return n
}

// colName 是第 i 列（从 0 数）的列名：A、B、…、Z、AA。
func colName(i int) string {
	name := ""
	for i++; i > 0; i = (i - 1) / 26 {
		name = string(rune('A'+(i-1)%26)) + name
	}
	return name
}
