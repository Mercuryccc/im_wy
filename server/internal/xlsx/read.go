package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 读文件的错误。
var (
	ErrFormat   = errors.New("xlsx: 不是可以读的 xlsx 文件")
	ErrTooLarge = errors.New("xlsx: 解压后的内容太大")
	ErrRows     = errors.New("xlsx: 行数超过上限")
)

const colsMax = 64 // 只读前 64 列

// Book 是读入的工作簿。
type Book struct {
	parts  map[string]*zip.File
	sheets map[string]string // 工作表名称 → 部件路径
	texts  []string          // 共享字符串
	styles []style           // 各单元格样式的数字格式
	epoch  time.Time         // 日期序列号的起点
	left   int64             // 还能解压多少字节
	cells  int               // 已经读出的单元格文字的字节数
}

// Row 是一行；N 是 Excel 左侧显示的行号。
type Row struct {
	N     int
	Cells []string
	Odd   []int `json:",omitempty"` // 显示的内容和读出的数值不同的列，如千分位、单位
	Dates []int `json:",omitempty"` // 是日期的列，读成 YYYY-MM-DD，和显示的不一定相同
}

// Cell 返回第 i 列（从 0 数）的值，去掉首尾空白；没有这一格时为空。
func (r Row) Cell(i int) string {
	if i >= len(r.Cells) {
		return ""
	}
	return strings.TrimSpace(r.Cells[i])
}

// Open 读入工作簿的目录；各工作表到 Rows 时才读。
func Open(data []byte) (*Book, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, ErrFormat
	}
	b := &Book{parts: map[string]*zip.File{}, sheets: map[string]string{}, left: bookMax, epoch: time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)}
	for _, f := range zr.File {
		b.parts[strings.TrimPrefix(f.Name, "/")] = f
	}
	var wb struct {
		Pr struct {
			Date1904 string `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Sheets []struct {
			Name string `xml:"name,attr"`
			Rel  string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	var rels struct {
		R []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	const dir = "xl"
	if err := errors.Join(b.decode(dir+"/workbook.xml", &wb), b.decode(dir+"/_rels/workbook.xml.rels", &rels)); err != nil {
		return nil, err
	}
	if v := wb.Pr.Date1904; v == "1" || v == "true" { // 早期 Mac 版 Excel 建的文件
		b.epoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	target := map[string]string{}
	for _, r := range rels.R {
		p := path.Join(dir, r.Target)
		if strings.HasPrefix(r.Target, "/") {
			p = r.Target[1:]
		}
		target[r.ID] = p
		if _, ok := b.parts[p]; !ok {
			continue
		}
		switch kind := path.Base(r.Type); {
		case kind == "sharedStrings" && b.texts == nil: // 只有一份，重复写的不管
			err = b.readTexts(p)
		case kind == "styles" && b.styles == nil:
			err = b.readStyles(p)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, s := range wb.Sheets {
		b.sheets[strings.TrimSpace(s.Name)] = target[s.Rel]
	}
	return b, nil
}

func (b *Book) readTexts(name string) error {
	p, err := b.open(name, bookMax)
	if err != nil {
		return err
	}
	defer p.close()
	b.texts = []string{}
	if err := p.root(); err != nil {
		return err
	}
	return p.each("si", func(xml.StartElement) error {
		if len(b.texts) == textsMax {
			return ErrTooLarge
		}
		s, err := p.text()
		b.texts = append(b.texts, s)
		return err
	})
}

func (b *Book) readStyles(name string) error {
	var st struct {
		Formats []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Xfs []struct {
			Format int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if err := b.decode(name, &st); err != nil {
		return err
	}
	custom := map[int]string{}
	for _, f := range st.Formats {
		custom[f.ID] = f.Code
	}
	b.styles = []style{}
	known := map[int]style{} // 几十万个样式可以用同一个格式，只算一次
	for _, xf := range st.Xfs {
		v, ok := known[xf.Format]
		if !ok {
			v = styleOf(xf.Format, custom[xf.Format])
			known[xf.Format] = v
		}
		b.styles = append(b.styles, v)
	}
	return nil
}

// style 是单元格的数字格式。
type style struct {
	date bool
	pad  int  // 整数补零到几位，如 0000
	odd  bool // 显示的内容不能由数值还原
}

func styleOf(id int, code string) style {
	if len(code) > codeMax {
		return style{odd: true}
	}
	if isDate(id, code) {
		return style{date: true}
	}
	if code == "" {
		return style{odd: id != 0 && id != 1 && id != 49} // 常规、0、文本
	}
	code, _, _ = strings.Cut(code, ";")                                                     // 正数的格式
	if strings.Contains(strings.ToLower(code), "[dbnum") || bracketText.MatchString(code) { // 显示成中文数字，或方括号里带文字
		return style{odd: true}
	}
	code = strings.TrimSpace(blankFormat.ReplaceAllString(code, ""))
	switch {
	case code == "" || code == "#" || code == "@" || strings.EqualFold(code, "General"):
		return style{}
	case strings.Trim(code, "0") == "":
		return style{pad: len(code)}
	}
	return style{odd: true}
}

var (
	bracketText = regexp.MustCompile(`\[\$[^\]-]`)                    // [$GH]、[$¥-804] 会显示“$”后面的文字；[$-804] 只是区域
	blankFormat = regexp.MustCompile(`\[[^\]]*\]|_.|\*.`)             // 颜色、区域、条件和留空，不影响显示的数字
	notFormat   = regexp.MustCompile(`"[^"]*"|\[[^\]]*\]|\\.|_.|\*.`) // 格式代码里原样显示的文字和颜色、区域等标记
)

// isDate 判断数字格式是不是日期：自带的日期格式，或自定义格式里有年或日。
func isDate(id int, code string) bool {
	if code != "" {
		return strings.ContainsAny(strings.ToLower(notFormat.ReplaceAllString(code, "")), "yd")
	}
	return id >= 14 && id <= 17 || id == 22 || id >= 27 && id <= 31 || id == 36 || id >= 50 && id <= 58
}

// Has 报告有没有这个工作表。
func (b *Book) Has(sheet string) bool { return b.sheets[sheet] != "" }

// Rows 读出工作表里有内容的行；超过 limit 行时返回 ErrRows。
func (b *Book) Rows(sheet string, limit int) ([]Row, error) {
	p, err := b.open(b.sheets[sheet], bookMax)
	if err != nil {
		return nil, err
	}
	defer p.close()
	if err := p.root(); err != nil {
		return nil, err
	}
	var out []Row
	n := 0 // 当前行号
	err = p.each("sheetData", func(xml.StartElement) error {
		return p.each("row", func(el xml.StartElement) error {
			n++ // 没写行号时接着上一行
			if v, err := strconv.Atoi(attr(el, "r")); err == nil {
				n = v
			}
			row, err := b.row(p)
			if err != nil || !slices.ContainsFunc(row.Cells, func(v string) bool { return strings.TrimSpace(v) != "" }) {
				return err
			}
			if len(out) == limit {
				return ErrRows
			}
			row.N = n
			out = append(out, row)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func attr(el xml.StartElement, name string) string {
	for _, a := range el.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// row 逐格读一行，读到这一行结束；第 64 列以后的跳过。
func (b *Book) row(p *part) (Row, error) {
	var out Row
	col := -1
	err := p.each("c", func(el xml.StartElement) error {
		col++ // 没写列名时接着上一格
		if i := colIndex(attr(el, "r")); i >= 0 {
			col = i
		}
		if col >= colsMax {
			return badXML(p.Skip())
		}
		v, err := p.text()
		if err != nil {
			return err
		}
		v, odd, date := b.value(attr(el, "t"), attr(el, "s"), v)
		if b.cells += len(v); b.cells > cellsMax {
			return ErrTooLarge
		}
		for len(out.Cells) <= col {
			out.Cells = append(out.Cells, "")
		}
		if out.Cells[col] = v; odd {
			out.Odd = append(out.Odd, col)
		}
		if date {
			out.Dates = append(out.Dates, col)
		}
		return nil
	})
	return out, err
}

// colIndex 从“AB12”得出列的序号（从 0 数）；没有列名时为 -1。
func colIndex(ref string) int {
	n := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' || n > colsMax {
			break
		}
		n = n*26 + int(r-'A') + 1
	}
	return n - 1
}

// value 是一格显示的内容；odd 为 true 表示数字格式特殊，返回的是数值，和显示的不同；date 为 true 表示是日期。
func (b *Book) value(typ, styleID, raw string) (v string, odd, date bool) {
	switch typ {
	case "s":
		if i, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && i >= 0 && i < len(b.texts) {
			return b.texts[i], false, false
		}
		return "", false, false
	case "", "n":
	default:
		return raw, false, typ == "d" // 直接写的文字、公式结果（str）、布尔、错误值、ISO 日期（d）
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return raw, false, false
	}
	var st style
	if i, err := strconv.Atoi(styleID); err == nil && i >= 0 && i < len(b.styles) {
		st = b.styles[i]
	}
	if st.date && n >= 1 && n < 2958466 { // 到 9999-12-31
		return b.epoch.AddDate(0, 0, int(n)).Format(time.DateOnly), false, true
	}
	v = strconv.FormatFloat(n, 'f', -1, 64) // 手机号存成 1.38E10 时还原成 13800000000
	if st.pad > 0 && n >= 0 && n == math.Trunc(n) && len(v) < st.pad {
		v = strings.Repeat("0", st.pad-len(v)) + v
	}
	return v, st.odd || st.pad > 0 && n != math.Trunc(n) || math.Abs(n) >= 1e15, false // Excel 只保留 15 位有效数字
}
