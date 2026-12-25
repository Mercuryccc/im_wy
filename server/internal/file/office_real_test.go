package file

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/ledongthuc/pdf"

	"im/server/internal/gotenberg"
)

// 连真实 Gotenberg 的测试：环境变量 IM_TEST_GOTENBERG_URL 是它的地址，没设时跳过；CI 里同时设
// IM_TEST_GOTENBERG_REQUIRED=1，没设地址就失败。样本是测试里现拼的最小文档，不代表真实文档的还原度。

const sampleText = "季度报告 Quarterly 2027"

const (
	xmlHead  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	relNS    = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	pkgRelNS = "http://schemas.openxmlformats.org/package/2006/relationships"
	ctPrefix = "application/vnd.openxmlformats-officedocument."
)

// part 是 OOXML 包里的一个部件；ct 是内容类型（ctPrefix 之后的部分），关系文件不用写。
type part struct{ name, ct, body string }

var samples int // 已经拼了几份

// ooxml 把部件打成一个 OOXML 包，自动加上 [Content_Types].xml。
func ooxml(t *testing.T, parts ...part) []byte {
	t.Helper()
	types := `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>`
	for _, p := range parts {
		if p.ct != "" {
			types += `<Override PartName="/` + p.name + `" ContentType="` + ctPrefix + p.ct + `+xml"/>`
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	samples++
	if err := z.SetComment("sample " + strconv.Itoa(samples)); err != nil { // 每份内容都不同，免得当作同一内容不再转换
		t.Fatal(err)
	}
	for _, p := range append([]part{{name: "[Content_Types].xml", body: types + `</Types>`}}, parts...) {
		w, err := z.Create(p.name)
		if err == nil {
			_, err = w.Write([]byte(xmlHead + p.body))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// rels 是部件 name 的关系文件；targets 每项是“关系类型 目标”，编号从 rId1 起。
func rels(name string, targets ...string) part {
	b := `<Relationships xmlns="` + pkgRelNS + `">`
	for i, s := range targets {
		kind, target, _ := strings.Cut(s, " ")
		b += `<Relationship Id="rId` + strconv.Itoa(i+1) + `" Type="` + relNS + "/" + kind + `" Target="` + target + `"/>`
	}
	return part{name: name, body: b + `</Relationships>`}
}

func sampleDocx(t *testing.T) []byte {
	return docx(t, `<w:p><w:r><w:t>`+sampleText+`</w:t></w:r></w:p>`)
}

// docx 是正文为 body 的 Word 文档。
func docx(t *testing.T, body string) []byte {
	t.Helper()
	const w = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	return ooxml(t, rels("_rels/.rels", "officeDocument word/document.xml"),
		part{"word/document.xml", "wordprocessingml.document.main",
			`<w:document ` + w + `><w:body>` + body + `</w:body></w:document>`})
}

func sampleXlsx(t *testing.T) []byte {
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` + relNS + `"`
	return ooxml(t, rels("_rels/.rels", "officeDocument xl/workbook.xml"),
		rels("xl/_rels/workbook.xml.rels", "worksheet worksheets/sheet1.xml"),
		part{"xl/workbook.xml", "spreadsheetml.sheet.main",
			`<workbook ` + ns + `><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		part{"xl/worksheets/sheet1.xml", "spreadsheetml.worksheet",
			`<worksheet ` + ns + `><cols><col min="1" max="1" width="40" customWidth="1"/></cols><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>` +
				sampleText + `</t></is></c></row></sheetData></worksheet>`})
}

func samplePptx(t *testing.T) []byte {
	const ns = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="` + relNS +
		`" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`
	const group = `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`
	const empty = `<p:cSld><p:spTree>` + group + `</p:spTree></p:cSld>`
	const clrMap = `<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" ` +
		`accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`
	colors := ""
	for _, c := range []string{"dk1", "lt1", "dk2", "lt2", "accent1", "accent2", "accent3", "accent4", "accent5", "accent6", "hlink", "folHlink"} {
		rgb := "336699"
		if strings.HasPrefix(c, "dk") {
			rgb = "000000"
		} else if strings.HasPrefix(c, "lt") {
			rgb = "FFFFFF"
		}
		colors += `<a:` + c + `><a:srgbClr val="` + rgb + `"/></a:` + c + `>`
	}
	font := `<a:latin typeface="Arial"/><a:ea typeface=""/><a:cs typeface=""/>`
	fill := strings.Repeat(`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`, 3)
	line := strings.Repeat(`<a:ln><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln>`, 3)
	theme := `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="t"><a:themeElements><a:clrScheme name="c">` + colors +
		`</a:clrScheme><a:fontScheme name="f"><a:majorFont>` + font + `</a:majorFont><a:minorFont>` + font + `</a:minorFont></a:fontScheme>` +
		`<a:fmtScheme name="s"><a:fillStyleLst>` + fill + `</a:fillStyleLst><a:lnStyleLst>` + line + `</a:lnStyleLst><a:effectStyleLst>` +
		strings.Repeat(`<a:effectStyle><a:effectLst/></a:effectStyle>`, 3) + `</a:effectStyleLst><a:bgFillStyleLst>` + fill +
		`</a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`
	return ooxml(t, rels("_rels/.rels", "officeDocument ppt/presentation.xml"),
		rels("ppt/_rels/presentation.xml.rels", "slideMaster slideMasters/slideMaster1.xml", "slide slides/slide1.xml", "theme theme/theme1.xml"),
		rels("ppt/slideMasters/_rels/slideMaster1.xml.rels", "slideLayout ../slideLayouts/slideLayout1.xml", "theme ../theme/theme1.xml"),
		rels("ppt/slideLayouts/_rels/slideLayout1.xml.rels", "slideMaster ../slideMasters/slideMaster1.xml"),
		rels("ppt/slides/_rels/slide1.xml.rels", "slideLayout ../slideLayouts/slideLayout1.xml"),
		part{"ppt/presentation.xml", "presentationml.presentation.main", `<p:presentation ` + ns + `><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst>` +
			`<p:sldIdLst><p:sldId id="256" r:id="rId2"/></p:sldIdLst><p:sldSz cx="9144000" cy="6858000"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`},
		part{"ppt/theme/theme1.xml", "theme", theme},
		part{"ppt/slideMasters/slideMaster1.xml", "presentationml.slideMaster", `<p:sldMaster ` + ns + `>` + empty + clrMap +
			`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`},
		part{"ppt/slideLayouts/slideLayout1.xml", "presentationml.slideLayout", `<p:sldLayout ` + ns + ` type="blank">` + empty + `</p:sldLayout>`},
		part{"ppt/slides/slide1.xml", "presentationml.slide", `<p:sld ` + ns + `><p:cSld><p:spTree>` + group +
			`<p:sp><p:nvSpPr><p:cNvPr id="2" name="T"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="500000" y="500000"/>` +
			`<a:ext cx="8000000" cy="1000000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr/><a:p><a:r>` +
			`<a:rPr lang="zh-CN" sz="2400"/><a:t>` + sampleText + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`})
}

// 样本包本身是好的：每个 XML 部件都能解析、关系指向的部件都在。没有 Gotenberg 时也跑。
func TestOfficeSamples(t *testing.T) {
	for name, data := range map[string][]byte{"docx": sampleDocx(t), "xlsx": sampleXlsx(t), "pptx": samplePptx(t)} {
		checkPackage(t, name, data)
	}
}

func realGotenberg(t *testing.T) *gotenberg.Client {
	t.Helper()
	url := os.Getenv("IM_TEST_GOTENBERG_URL")
	if url == "" {
		if os.Getenv("IM_TEST_GOTENBERG_REQUIRED") != "" {
			t.Fatal("设置了 IM_TEST_GOTENBERG_REQUIRED，但没有设置 IM_TEST_GOTENBERG_URL")
		}
		t.Skip("没有设置 IM_TEST_GOTENBERG_URL，跳过 Gotenberg 集成测试")
	}
	return gotenberg.New(url)
}

// 指定了宋体、微软雅黑等字体的文档，转出的 PDF 用的是 deploy/gotenberg/fonts.conf 里对应的字体。
func TestGotenbergFonts(t *testing.T) {
	client := realGotenberg(t)
	const serif, sans = "NotoSerifCJK", "NotoSansCJK"
	fonts := []struct{ name, want string }{{"宋体", serif}, {"SimSun", serif}, {"仿宋_GB2312", serif}, {"楷体", serif}, {"方正小标宋简体", serif},
		{"微软雅黑", sans}, {"Microsoft YaHei", sans}, {"黑体", sans}, {"等线", sans}}
	chars := []rune("甲乙丙丁戊己庚辛壬") // 每种字体写一个不同的字，在 PDF 里看这个字用的什么字体
	body := ""
	for i, f := range fonts {
		body += `<w:p><w:r><w:rPr><w:rFonts w:ascii="` + f.name + `" w:eastAsia="` + f.name + `" w:hAnsi="` + f.name + `"/></w:rPr><w:t>` + string(chars[i]) + `</w:t></w:r></w:p>`
	}
	doc := docx(t, body)
	var out bytes.Buffer
	if err := client.Convert(t.Context(), "docx", int64(len(doc)), func(w io.Writer) error {
		_, err := w.Write(doc)
		return err
	}, func(r io.Reader) error {
		_, err := io.Copy(&out, r)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r, err := pdf.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]string{}
	for i := 1; i <= r.NumPage(); i++ {
		for _, c := range r.Page(i).Content().Text {
			used[c.S] = c.Font
		}
	}
	for i, f := range fonts {
		if got := used[string(chars[i])]; !strings.HasPrefix(got, f.want) {
			t.Errorf("%s 换成了 %q，应为 %s", f.name, got, f.want)
		}
	}
	if t.Failed() {
		t.Logf("PDF 里的字和字体：%v", used)
	}
}

// 验收：Word、Excel、PowerPoint 和 WPS 扩展名的文档经真实的 Gotenberg 转成 PDF，中文正文能抽取出来；坏文档记为失败。
func TestGotenbergConvert(t *testing.T) {
	client := realGotenberg(t)
	e := newOfficeEnv(t)
	e.svc.office = client
	ctx := context.Background()
	for _, c := range []struct {
		name string
		data []byte
	}{{"报告.docx", sampleDocx(t)}, {"报表.xlsx", sampleXlsx(t)}, {"汇报.pptx", samplePptx(t)},
		{"报告.wps", sampleDocx(t)}, {"报表.et", sampleXlsx(t)}, {"汇报.dps", samplePptx(t)}} {
		id, blob := e.upload(t, c.name, c.data)
		if err := e.convertOnce(blob, Ext(c.name), 0); err != nil {
			t.Fatalf("%s：%v", c.name, err)
		}
		if p, err := e.svc.Preview(ctx, 1, id); err != nil || p.Status != "ready" {
			t.Errorf("%s 的预览 = %+v, %v", c.name, p, err)
			continue
		}
		if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
			return e.svc.extractText(ctx, blob, textJob{PDF: true, Preview: true}, begin)
		}); err != nil {
			t.Fatal(err)
		}
		var tid, wrapped []byte
		var size int64
		if err := e.conn.QueryRow("SELECT t.id, t.dek_wrapped, t.size FROM blobs b JOIN blobs t ON t.id = b.text_blob_id WHERE b.id = ?", blob[:]).
			Scan(&tid, &wrapped, &size); err != nil {
			t.Errorf("%s 没有正文：%v", c.name, err)
			continue
		}
		if text, err := e.svc.ReadText(BlobID(tid), wrapped, size); err != nil || !strings.Contains(noSpace(text), noSpace(sampleText)) {
			t.Errorf("%s 的正文 = %q, %v", c.name, text, err)
		}
	}

	good := sampleDocx(t)
	id, blob := e.upload(t, "坏的.docx", good[:len(good)/2])
	if err := e.convertOnce(blob, "docx", officeAttempts-1); err != nil {
		t.Fatal(err)
	}
	if p, err := e.svc.Preview(ctx, 1, id); err != nil || p.Status != "failed" || p.Reason != "convert_failed" {
		t.Errorf("坏的 = %+v, %v", p, err)
	}
}

// noSpace 去掉空白：PDF 里抽出来的文字，空格和换行不一定和原文一样。
func noSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func checkPackage(t *testing.T, name string, data []byte) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, f := range z.File {
		have[f.Name] = true
	}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		d := xml.NewDecoder(r)
		for {
			tok, err := d.Token()
			if errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Fatalf("%s 的 %s：%v", name, f.Name, err)
			}
			if el, ok := tok.(xml.StartElement); ok && el.Name.Local == "Relationship" {
				for _, a := range el.Attr { // 目标相对于部件所在的目录，即 _rels 的上一级
					if target := path.Join(path.Dir(f.Name), "..", a.Value); a.Name.Local == "Target" && !have[target] {
						t.Errorf("%s 的 %s 指向不存在的 %s", name, f.Name, target)
					}
				}
			}
		}
		_ = r.Close()
	}
}
