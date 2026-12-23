package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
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

const (
	partMax = 64 << 20 // 单个部件解压后的上限：压缩包很小、解压出几个 GB 的文件不会占满内存
	colsMax = 64       // 只读前 64 列
)

// Book 是读入的工作簿。
type Book struct {
	parts  map[string]*zip.File
	sheets map[string]string // 工作表名称 → 部件路径
	texts  []string          // 共享字符串
	dates  []bool            // 各单元格样式是不是日期格式
	epoch  time.Time         // 日期序列号的起点
}

// Row 是一行；N 是 Excel 左侧显示的行号。
type Row struct {
	N     int
	Cells []string
}

// Cell 返回第 i 列（从 0 数）的值，去掉首尾空白；没有这一格时为空。
func (r Row) Cell(i int) string {
	if i >= len(r.Cells) {
		return ""
	}
	return strings.TrimSpace(r.Cells[i])
}

type xmlText struct {
	T []string `xml:"t"`
	R []struct {
		T string `xml:"t"`
	} `xml:"r"` // 一格里分几段格式的文字；注音（rPh）不要
}

func (t xmlText) String() string {
	s := strings.Join(t.T, "")
	for _, r := range t.R {
		s += r.T
	}
	return s
}

type xmlCell struct {
	Ref   string  `xml:"r,attr"`
	Type  string  `xml:"t,attr"`
	Style int     `xml:"s,attr"`
	V     string  `xml:"v"`
	Is    xmlText `xml:"is"`
}

// Open 读入工作簿的目录；各工作表到 Rows 时才读。
func Open(data []byte) (*Book, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, ErrFormat
	}
	b := &Book{parts: map[string]*zip.File{}, sheets: map[string]string{}, epoch: time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)}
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
		switch path.Base(r.Type) {
		case "sharedStrings":
			err = b.readTexts(p)
		case "styles":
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

// open 打开一个部件，读超过 partMax 时返回 ErrTooLarge。
func (b *Book) open(name string) (io.ReadCloser, error) {
	f := b.parts[name]
	if f == nil {
		return nil, ErrFormat
	}
	r, err := f.Open()
	if err != nil {
		return nil, ErrFormat
	}
	return &limited{ReadCloser: r, left: partMax}, nil
}

type limited struct {
	io.ReadCloser
	left int64
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, ErrTooLarge
	}
	n, err := l.ReadCloser.Read(p)
	l.left -= int64(n)
	return n, err
}

// badXML 把解析的错误归成 ErrFormat，读得太多的除外。
func badXML(err error) error {
	if err == nil || errors.Is(err, ErrTooLarge) {
		return err
	}
	return ErrFormat
}

func (b *Book) decode(name string, v any) error {
	r, err := b.open(name)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	return badXML(xml.NewDecoder(r).Decode(v))
}

func (b *Book) readTexts(name string) error {
	var sst struct {
		SI []xmlText `xml:"si"`
	}
	err := b.decode(name, &sst)
	for _, si := range sst.SI {
		b.texts = append(b.texts, si.String())
	}
	return err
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
	for _, xf := range st.Xfs {
		b.dates = append(b.dates, isDate(xf.Format, custom[xf.Format]))
	}
	return nil
}

var notFormat = regexp.MustCompile(`"[^"]*"|\[[^\]]*\]|\\.|_.|\*.`) // 格式代码里原样显示的文字和颜色、区域等标记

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
	r, err := b.open(b.sheets[sheet])
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	var out []Row
	n := 0 // 当前行号
	dec := xml.NewDecoder(r)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, badXML(err)
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "row" {
			continue
		}
		n++ // 没写行号时接着上一行
		for _, a := range el.Attr {
			if v, err := strconv.Atoi(a.Value); err == nil && a.Name.Local == "r" {
				n = v
			}
		}
		var row struct {
			C []xmlCell `xml:"c"`
		}
		if err := dec.DecodeElement(&row, &el); err != nil {
			return nil, badXML(err)
		}
		cells := b.cells(row.C)
		if strings.TrimSpace(strings.Join(cells, "")) == "" {
			continue
		}
		if len(out) == limit {
			return nil, ErrRows
		}
		out = append(out, Row{N: n, Cells: cells})
	}
}

func (b *Book) cells(list []xmlCell) []string {
	var out []string
	col := -1
	for _, c := range list {
		col++ // 没写列名时接着上一格
		if i := colIndex(c.Ref); i >= 0 {
			col = i
		}
		if col >= colsMax {
			break
		}
		for len(out) <= col {
			out = append(out, "")
		}
		out[col] = b.value(c)
	}
	return out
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

func (b *Book) value(c xmlCell) string {
	switch c.Type {
	case "s":
		if i, err := strconv.Atoi(strings.TrimSpace(c.V)); err == nil && i >= 0 && i < len(b.texts) {
			return b.texts[i]
		}
		return ""
	case "inlineStr":
		return c.Is.String()
	case "", "n":
		v, err := strconv.ParseFloat(strings.TrimSpace(c.V), 64)
		if err != nil {
			return c.V
		}
		if c.Style >= 0 && c.Style < len(b.dates) && b.dates[c.Style] && v >= 1 && v < 2958466 { // 到 9999-12-31
			return b.epoch.AddDate(0, 0, int(v)).Format(time.DateOnly)
		}
		return strconv.FormatFloat(v, 'f', -1, 64) // 手机号存成 1.38E10 时还原成 13800000000
	}
	return c.V // 公式结果（str）、布尔、错误值、ISO 日期（d）
}
