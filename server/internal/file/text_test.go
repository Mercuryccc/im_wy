package file

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// TestMain 让测试程序也能当抽 PDF 的子进程用（同 imserver extract-pdf），另有卡死、崩溃两种模拟。
func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "extract-pdf":
			os.Exit(ExtractPDF(os.Stdin, os.Stdout))
		case "extract-pdf-tight": // 内存上限改小，免得用例占用太多
			pdfHeapMax = 64 << 20
			os.Exit(ExtractPDF(os.Stdin, os.Stdout))
		case "hang":
			time.Sleep(time.Hour)
		case "crash":
			panic("模拟库崩溃")
		}
	}
	os.Exit(m.Run())
}

// makePDF 生成用 Helvetica 写 ASCII 文字的 PDF，每页一行。
func makePDF(pages ...string) []byte { return buildPDF("", pages...) }

// buildPDF 的 trailer 是文件尾里另加的内容。
func buildPDF(trailer string, pages ...string) []byte {
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	kids := ""
	for _, text := range pages {
		content := fmt.Sprintf("BT /F1 12 Tf 10 100 Td (%s) Tj ET", text)
		kids += fmt.Sprintf("%d 0 R ", len(objs)+1)
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", len(objs)+2),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	return joinPDF(trailer, objs)
}

// joinPDF 把编号从 1 开始的各个对象拼成 PDF。
func joinPDF(trailer string, objs []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R %s >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailer, xref)
	return b.Bytes()
}

// bombPDF 的页面内容压缩过，解开以后是 start 加上 mb 个 1 MB 的 fill，没有结尾。
func bombPDF(start, fill string, mb int) []byte {
	pack := func(s string) []byte {
		var b bytes.Buffer
		w, _ := flate.NewWriter(&b, flate.BestSpeed)
		_, _ = w.Write([]byte(s))
		_ = w.Flush()
		return b.Bytes()
	}
	z := slices.Concat([]byte{0x78, 0x9c}, pack(start), bytes.Repeat(pack(strings.Repeat(fill, 1<<20/len(fill))), mb), []byte{1, 0, 0, 0xff, 0xff, 0, 0, 0, 1})
	return joinPDF("", []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", len(z), z)})
}

// streamPDF 有 n 页，每页是“Page 序号”；页对象放在压缩的对象流里，每流 200 个，像 Word 导出的那样。
func streamPDF(n int) []byte {
	const per = 200
	type entry struct{ kind, a, b int }
	xref := []entry{{0, 0, 65535}}
	var b, kids bytes.Buffer
	b.WriteString("%PDF-1.5\n")
	object := func(num int, body string) {
		xref[num] = entry{1, b.Len(), 0}
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	stream := func(dict, body string) string {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		_, _ = w.Write([]byte(body))
		_ = w.Close()
		return fmt.Sprintf("<< %s /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", dict, z.Len(), z.String())
	}
	streams := (n + per - 1) / per
	first := 4 + streams // 1 目录、2 页树、3 字体、对象流，然后每页的内容、每页的对象
	xref = append(xref, make([]entry, first-1+2*n)...)
	for i := range n {
		fmt.Fprintf(&kids, "%d 0 R ", first+n+i)
	}
	object(1, "<< /Type /Catalog /Pages 2 0 R >>")
	object(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), n))
	object(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for s := range streams {
		var head, body bytes.Buffer
		count := 0
		for i := s * per; i < min(n, (s+1)*per); i++ {
			fmt.Fprintf(&head, "%d %d ", first+n+i, body.Len())
			fmt.Fprintf(&body, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >> ", first+i)
			xref[first+n+i] = entry{2, 4 + s, count}
			count++
		}
		object(4+s, stream(fmt.Sprintf("/Type /ObjStm /N %d /First %d", count, head.Len()), head.String()+body.String()))
	}
	for i := range n {
		object(first+i, stream("", fmt.Sprintf("BT /F1 12 Tf 10 100 Td (Page %d) Tj ET", i+1)))
	}
	at := b.Len()
	xref = append(xref, entry{1, at, 0})
	var table bytes.Buffer
	for _, e := range xref {
		_ = binary.Write(&table, binary.BigEndian, struct {
			Kind uint8
			A    uint32
			B    uint16
		}{uint8(e.kind), uint32(e.a), uint16(e.b)}) //nolint:gosec // 用例里的数不大
	}
	fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\nstartxref\n%d\n%%%%EOF\n", len(xref)-1, stream(fmt.Sprintf("/Type /XRef /W [1 4 2] /Size %d /Root 1 0 R", len(xref)), table.String()), at)
	return b.Bytes()
}

// 页树从头到尾只走一遍：页数很多的也很快，几层的按顺序，指回上层的不会没完，认不得的跳过。
func TestPDFPages(t *testing.T) {
	extract := func(data []byte) []string {
		t.Helper()
		var out bytes.Buffer
		if err := extractPDF(bytes.NewReader(data), &out); err != nil {
			t.Fatal(err)
		}
		pages := strings.Split(out.String(), string(PageEnd))
		for i := range pages {
			pages[i] = strings.TrimSpace(pages[i])
		}
		return pages[:len(pages)-1]
	}
	start := time.Now()
	if p := extract(streamPDF(800)); len(p) != 800 || p[0] != "Page 1" || p[799] != "Page 800" || time.Since(start) > 5*time.Second {
		t.Errorf("800 页 = %d 页，用了 %s", len(p), time.Since(start))
	}
	page := func(parent, content int) string {
		return fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 200 200] /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", parent, content)
	}
	text := func(s string) string {
		s = "BT /F1 12 Tf 10 100 Td (" + s + ") Tj ET"
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s), s)
	}
	tree := func(kids, inner string) []byte {
		return joinPDF("", []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [" + kids + "] /Count 3 >>", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
			"<< /Type /Pages /Parent 2 0 R /Kids [" + inner + "] /Count 1 >>", page(2, 6), text("A"), page(4, 8), text("B"), page(2, 10), text("C"), "<< /Type /Other >>"})
	}
	if p := extract(tree("5 0 R 11 0 R 4 0 R 99 0 R 9 0 R", "7 0 R")); fmt.Sprint(p) != "[A B C]" {
		t.Errorf("分层的 = %q", p)
	}
	if p := extract(tree("5 0 R 4 0 R", "7 0 R 2 0 R")); len(p) != pdfDepth || p[0] != "A" || p[1] != "B" {
		t.Errorf("指回上层的 = %d 页 %.20q", len(p), p)
	}
	start = time.Now()
	if p := extract(tree("5 0 R 4 0 R 4 0 R", "2 0 R 2 0 R")); len(p) == 0 || time.Since(start) > 10*time.Second {
		t.Errorf("每层都分两支指回上层的 = %d 页，用了 %s", len(p), time.Since(start))
	}
}

func TestCutUTF8(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{{"中文", 6, "中文"}, {"中文", 5, "中"}, {"中文", 4, "中"}, {"ab", 1, "a"}, {"a\uFFFD", 4, "a\uFFFD"}} {
		if got := string(cutUTF8([]byte(c.in), c.n)); got != c.want {
			t.Errorf("cutUTF8(%q, %d) = %q", c.in, c.n, got)
		}
	}
}

// 不连数据库：从加密存储读出文件抽正文。
func TestExtract(t *testing.T) {
	s := New(Config{Disk: testDisk(t)})
	put := func(data []byte) (BlobID, []byte, int64) {
		t.Helper()
		id, wrapped, err := s.disk.PutBlob(data)
		if err != nil {
			t.Fatal(err)
		}
		return id, wrapped, int64(len(data))
	}
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("季度报告：正文"))
	long := append(bytes.Repeat([]byte("a"), textMax-1), []byte("中文")...) // 截在“中”的中间
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{{"UTF-8", []byte("值班表\n"), "值班表\n"}, {"GBK", gbk, "季度报告：正文"}, {"超过 1 MB", long, strings.Repeat("a", textMax-1)}} {
		got, err := s.plainText(put(c.data))
		if err != nil || string(got) != c.want {
			t.Errorf("%s = %.20q, %v", c.name, got, err)
		}
	}

	ctx, limit := context.Background(), time.Minute
	id, wrapped, size := put(makePDF("Hello PDF text", "", "Page three"))
	got, err := s.pdfText(ctx, id, wrapped, size, limit)
	if p := strings.Split(string(got), string(PageEnd)); err != nil || len(p) != 4 || !strings.Contains(p[0], "Hello PDF text") || !strings.Contains(p[2], "Page three") || p[3] != "" {
		t.Errorf("PDF = %q, %v", got, err)
	}
	zeros := strings.Repeat("00", 32)
	for _, r := range []string{"/V 1 /R 2", "/V 2 /R 3 /Length 128", "/V 2 /R 6 /Length 128", "/V 5 /R 6 /Length 256", "/V 5 /R 5",
		"/V 4 /R 4 /Length 128 /CF << /StdCF << /AuthEvent /DocOpen /CFM /AESV2 /Length 16 >> >> /StmF /StdCF /StrF /StdCF"} {
		did, dw, ds := put(buildPDF(fmt.Sprintf("/ID [<00> <00>] /Encrypt << /Filter /Standard %s /P -4 /O <%s> /U <%s> >>", r, zeros, zeros), "Secret"))
		if got, err := s.pdfText(ctx, did, dw, ds, limit); !errors.Is(err, errLocked) {
			t.Errorf("有密码的 PDF（%s）= %q, %v", r, got, err)
		}
	}
	broken := func(name string, err error) {
		t.Helper()
		var bad badText
		if !errors.As(err, &bad) {
			t.Errorf("%s = %v，应记为抽取失败", name, err)
		}
	}
	_, err = s.pdfText(ctx, BlobID{}, nil, pdfMaxBytes+1, limit)
	broken("太大", err)
	bid, bw, bs := put([]byte("%PDF-1.4 坏的"))
	_, err = s.pdfText(ctx, bid, bw, bs, limit)
	broken("坏的", err)
	// 很小的文件解开以后占用很多内存的，子进程自己退出，不等超时。
	s.pdfCmd = []string{os.Args[0], "extract-pdf-tight"}
	for name, data := range map[string][]byte{"没有结尾的字符串": bombPDF("(", "a", 300), "没有结尾的数组": bombPDF("[", "1 ", 100)} {
		bid, bw, bs := put(data)
		_, err = s.pdfText(ctx, bid, bw, bs, limit)
		if broken(name, err); err == nil || !strings.Contains(err.Error(), "占用内存太多") || len(data) > pdfMaxBytes {
			t.Errorf("%s（%d 字节）= %v", name, len(data), err)
		}
	}
	if got, err := s.pdfText(ctx, id, wrapped, size, limit); err != nil || !strings.Contains(string(got), "Hello PDF text") {
		t.Errorf("正常的 PDF = %q, %v", got, err)
	}
	limit = 300 * time.Millisecond
	for _, mode := range []string{"hang", "crash"} {
		s.pdfCmd = []string{os.Args[0], mode}
		start := time.Now()
		_, err = s.pdfText(ctx, id, wrapped, size, limit)
		broken(mode, err)
		if errors.Is(err, errPDFLate) != (mode == "hang") {
			t.Errorf("%s = %v，是不是超时认错了", mode, err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s 用了 %s，应在超时后被杀掉", mode, d)
		}
	}
}

// 验收：PDF、纯文本的正文由 im-worker 抽取，同一内容只抽取一次；坏文件记为失败。
func TestExtractTextTask(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	upload := func(name string, data []byte) (blob []byte) {
		t.Helper()
		up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: name, Size: int64(len(data)),
			SHA256: hexSum(data), Purpose: "chat", ConvID: conv})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.put(1, up, data, 0); err != nil {
			t.Fatal(err)
		}
		done, err := e.svc.CompleteUpload(ctx, 1, up.UploadID)
		if err != nil {
			t.Fatal(err)
		}
		_ = e.conn.QueryRow("SELECT blob_id FROM files WHERE id = ?", done.File.ID).Scan(&blob)
		return blob
	}
	var told []bool // 通知过的结果：有没有正文
	e.svc.onText = func(_ context.Context, _ *db.Queries, _ BlobID, found bool) error {
		told = append(told, found)
		return nil
	}
	runJob := func(blob []byte, job textJob) {
		t.Helper()
		var tx *sql.Tx
		err := e.svc.extractText(ctx, BlobID(blob), job, func() (*sql.Tx, error) {
			var err error
			tx, err = e.conn.BeginTx(ctx, nil)
			return tx, err
		})
		if tx != nil {
			if err == nil {
				err = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(blob []byte, isPDF bool) { t.Helper(); runJob(blob, textJob{PDF: isPDF}) }
	status := func(blob []byte) (st string, text sql.NullString) {
		_ = e.conn.QueryRow("SELECT text_status, text_blob_id FROM blobs WHERE id = ?", blob).Scan(&st, &text)
		return st, text
	}
	tasks := func() (n int) {
		_ = e.conn.QueryRow("SELECT COUNT(*) FROM outbox WHERE kind = 'file.extract_text'").Scan(&n)
		return n
	}

	if st, _ := status(upload("照片.png", encode(t, "png", 2, 2))); st != "none" || tasks() != 0 {
		t.Fatalf("图片不抽取正文 = %s, %d", st, tasks())
	}
	doc := upload("会议纪要.pdf", makePDF("Meeting notes"))
	upload("会议纪要副本.pdf", makePDF("Meeting notes")) // 同一内容不再安排
	if st, _ := status(doc); st != TextPending || tasks() != 1 {
		t.Fatalf("PDF = %s, 任务 %d 个", st, tasks())
	}
	run(doc, true)
	run(doc, true) // 重复投递无害
	st, text := status(doc)
	if st != TextReady || !text.Valid {
		t.Fatalf("抽取后 = %s %v", st, text.Valid)
	}
	var size int64
	var wrapped []byte
	_ = e.conn.QueryRow("SELECT size, dek_wrapped FROM blobs WHERE id = ?", text.String).Scan(&size, &wrapped)
	if got, err := e.svc.readBlob(BlobID([]byte(text.String)), wrapped, size, size); err != nil || !strings.Contains(string(got), "Meeting notes") {
		t.Errorf("正文 = %q, %v", got, err)
	}

	plain := upload("值班表.txt", []byte("一\f二"))
	run(plain, false)
	if err := e.conn.QueryRow("SELECT t.id, t.dek_wrapped, t.size FROM blobs b JOIN blobs t ON t.id = b.text_blob_id WHERE b.id = ?", plain).Scan(&text, &wrapped, &size); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.ReadText(BlobID([]byte(text.String)), wrapped, size); err != nil || got != "一\n二" {
		t.Errorf("文本里的换页符 = %q, %v", got, err)
	}

	empty := upload("空.txt", []byte("\n"))
	run(empty, false)
	if st, text := status(empty); st != TextReady || text.Valid {
		t.Errorf("只有空白的文本 = %s %v，应为 ready 且不存正文", st, text.Valid)
	}
	// 解析超时的在慢队列里再试一次，时间给 3 倍；再超时才算失败。
	cmd, limit, log := e.svc.pdfCmd, e.svc.pdfTimeout, e.svc.log
	var logs bytes.Buffer
	e.svc.pdfCmd, e.svc.pdfTimeout, e.svc.log = []string{os.Args[0], "hang"}, 200*time.Millisecond, slog.New(slog.NewTextHandler(&logs, nil))
	late := upload("很慢.pdf", makePDF("Late"))
	run(late, true)
	var again string
	if err := e.conn.QueryRow("SELECT payload FROM outbox WHERE kind = 'file.extract_text_slow'").Scan(&again); err != nil {
		t.Fatal(err)
	}
	var job textJob
	if err := json.Unmarshal([]byte(again), &job); err != nil || job != (textJob{Blob: hex.EncodeToString(late), PDF: true, Again: true}) {
		t.Errorf("再试的任务 = %s", again)
	}
	if st, _ := status(late); st != TextPending || len(told) != 3 {
		t.Errorf("第一次超时 = %s，通知 %v", st, told)
	}
	runJob(late, job)
	if st, _ := status(late); st != TextFailed || e.tasks("file.extract_text_slow") != 1 || !strings.Contains(logs.String(), "超过 200ms") || !strings.Contains(logs.String(), "超过 600ms") {
		t.Errorf("又超时 = %s，慢队列 %d 个，日志 %s", st, e.tasks("file.extract_text_slow"), &logs)
	}
	e.svc.pdfCmd, e.svc.pdfTimeout, e.svc.log = cmd, limit, log

	bad := upload("坏.pdf", []byte("%PDF-1.4 坏的"))
	run(bad, true)
	if st, _ := status(bad); st != TextFailed {
		t.Errorf("坏 PDF = %s", st)
	}
	zeros := strings.Repeat("00", 32)
	secret := upload("加密.pdf", buildPDF("/ID [<00> <00>] /Encrypt << /Filter /Standard /V 1 /R 2 /P -4 /O <"+zeros+"> /U <"+zeros+"> >>", "Secret"))
	run(secret, true)
	if st, _ := status(secret); st != TextLocked {
		t.Errorf("有密码的 PDF = %s", st)
	}
	if want := []bool{true, true, false, false, false, false}; !slices.Equal(told, want) {
		t.Errorf("通知 = %v，应为 %v", told, want)
	}

	// 扩展名写成 .txt 的 PDF 照样按 PDF 抽取；Office 文件不当文本解，转成 PDF 以后从那里抽取。
	read := func(blob []byte) string {
		t.Helper()
		if err := e.conn.QueryRow("SELECT t.id, t.dek_wrapped, t.size FROM blobs b JOIN blobs t ON t.id = b.text_blob_id WHERE b.id = ?", blob).Scan(&text, &wrapped, &size); err != nil {
			t.Fatal(err)
		}
		got, err := e.svc.ReadText(BlobID([]byte(text.String)), wrapped, size)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(got)
	}
	told = nil
	wrong := upload("其实是 PDF.txt", makePDF("Duty roster"))
	if run(wrong, false); read(wrong) != "Duty roster" {
		t.Errorf("写成 .txt 的 PDF = %q", read(wrong))
	}
	for i, magic := range []string{zipMagic, oleMagic} {
		office := upload(fmt.Sprintf("其实是 Office %d.txt", i), []byte(magic+" 不是文本"))
		run(office, false)
		if st, text := status(office); st != TextFailed || text.Valid {
			t.Errorf("写成 .txt 的 Office 文件 = %s %v", st, text.Valid)
		}
		if _, err := e.conn.Exec("UPDATE blobs SET text_status = 'pending', preview_status = 'ready', preview_blob_id = ? WHERE id = ?", wrong, office); err != nil {
			t.Fatal(err)
		}
		if run(office, false); read(office) != "Duty roster" {
			t.Errorf("先转好的 Office 文件 = %q", read(office))
		}
	}
	if !slices.Equal(told, []bool{true, false, true, false, true}) {
		t.Errorf("通知 = %v", told)
	}
}
