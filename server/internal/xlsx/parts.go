package xlsx

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// 读部件时的上限。压缩包很小的文件解压后可以很大，解析成 Go 的结构又会放大很多倍，下面几项合起来让占用的内存有上限。
const (
	bookMax  = 64 << 20  // 整个工作簿解压后的总量，重复读同一个部件也算
	smallMax = 16 << 20  // 工作簿目录、关系和样式，这些部件整个解析成结构
	markMax  = 512 << 10 // 两个“<”之间的字节数，即一个标签加后面的文字：防止一个标签带几百万个属性
	depthMax = 64        // 标签嵌套的层数
	textsMax = 1_000_000 // 共享字符串的个数
	cellMax  = 32767     // 一格的字数，和 Excel 相同
	codeMax  = 1024      // 数字格式代码的字节数；Excel 最长 255 字
	cellsMax = 16 << 20  // 读出的单元格文字总量：同一个共享字符串可以被很多格引用
)

// open 打开一个部件，最多读 limit 字节，并计入 b.left；超过上限时返回 ErrTooLarge。
func (b *Book) open(name string, limit int64) (*part, error) {
	f := b.parts[name]
	if f == nil {
		return nil, ErrFormat
	}
	r, err := f.Open()
	if err != nil {
		return nil, ErrFormat
	}
	p := &part{file: r, b: b, left: limit}
	p.raw = xml.NewDecoder(p)
	p.Decoder = xml.NewTokenDecoder(tokens{p})
	return p, nil
}

// part 是正在读的部件，按上面的上限检查。
type part struct {
	*xml.Decoder
	file  io.ReadCloser
	b     *Book
	left  int64 // 这个部件还能读多少字节
	raw   *xml.Decoder
	mark  int // 上一个“<”之后读了多少字节
	depth int
}

func (p *part) Read(buf []byte) (int, error) {
	if p.b.left <= 0 || p.left <= 0 || p.mark > markMax {
		return 0, ErrTooLarge
	}
	n, err := p.file.Read(buf)
	p.b.left -= int64(n)
	p.left -= int64(n)
	if i := bytes.LastIndexByte(buf[:n], '<'); i >= 0 {
		p.mark = n - i
	} else {
		p.mark += n
	}
	return n, err
}

// tokens 给解码器提供标签，嵌套太深时出错。
type tokens struct{ p *part }

func (t tokens) Token() (xml.Token, error) {
	tok, err := t.p.raw.RawToken()
	switch tok.(type) {
	case xml.StartElement:
		if t.p.depth++; t.p.depth > depthMax {
			return nil, ErrFormat
		}
	case xml.EndElement:
		t.p.depth--
	}
	return tok, err
}

func (p *part) close() { _ = p.file.Close() }

// badXML 把解析的错误归成 ErrFormat，读得太多的除外。
func badXML(err error) error {
	if err == nil || errors.Is(err, ErrTooLarge) {
		return err
	}
	return ErrFormat
}

// decode 把一个小部件整个解析到 v。
func (b *Book) decode(name string, v any) error {
	p, err := b.open(name, smallMax)
	if err != nil {
		return err
	}
	defer p.close()
	return badXML(p.Decode(v))
}

// root 读到最外层元素开始。
func (p *part) root() error {
	for {
		tok, err := p.Token()
		if err != nil {
			return badXML(err)
		}
		if _, ok := tok.(xml.StartElement); ok {
			return nil
		}
	}
}

// each 对当前元素下名叫 name 的每个直接下级调 fn，fn 要读到这个下级结束；其他的跳过。读到当前元素结束为止。
func (p *part) each(name string, fn func(xml.StartElement) error) error {
	for {
		tok, err := p.Token()
		if err != nil {
			return badXML(err)
		}
		switch el := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			if el.Name.Local == name {
				err = fn(el)
			} else {
				err = badXML(p.Skip())
			}
			if err != nil {
				return err
			}
		}
	}
}

// text 读到当前元素结束，拼出其中的文字：一格里可以分几段格式。公式（f）和注音（rPh）不要。
func (p *part) text() (string, error) {
	var out strings.Builder
	var open []string
	for {
		tok, err := p.Token()
		if err != nil {
			return "", badXML(err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			if el.Name.Local == "rPh" {
				if err := p.Skip(); err != nil {
					return "", badXML(err)
				}
				continue
			}
			open = append(open, el.Name.Local)
		case xml.EndElement:
			if len(open) == 0 {
				if utf8.RuneCountInString(out.String()) > cellMax {
					return "", ErrTooLarge
				}
				return out.String(), nil
			}
			open = open[:len(open)-1]
		case xml.CharData:
			if len(open) > 0 && slices.Contains([]string{"t", "v"}, open[len(open)-1]) {
				if out.Len()+len(el) > cellMax*utf8.UTFMax {
					return "", ErrTooLarge
				}
				out.Write(el)
			}
		}
	}
}
