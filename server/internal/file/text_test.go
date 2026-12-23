package file

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"im/server/internal/protocol"
)

// TestMain 让测试程序也能当抽 PDF 的子进程用（同 imserver extract-pdf），另有卡死、崩溃两种模拟。
func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "extract-pdf":
			if ExtractPDF(os.Stdin, os.Stdout) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "hang":
			time.Sleep(time.Hour)
		case "crash":
			panic("模拟库崩溃")
		}
	}
	os.Exit(m.Run())
}

// makePDF 生成一页、用 Helvetica 写一行 ASCII 文字的 PDF。
func makePDF(text string) []byte {
	content := fmt.Sprintf("BT /F1 12 Tf 10 100 Td (%s) Tj ET", text)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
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
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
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

	ctx := context.Background()
	id, wrapped, size := put(makePDF("Hello PDF text"))
	if got, err := s.pdfText(ctx, id, wrapped, size); err != nil || !strings.Contains(string(got), "Hello PDF text") || !utf8.Valid(got) {
		t.Errorf("PDF = %q, %v", got, err)
	}
	broken := func(name string, err error) {
		t.Helper()
		var bad badText
		if !errors.As(err, &bad) {
			t.Errorf("%s = %v，应记为抽取失败", name, err)
		}
	}
	_, err := s.pdfText(ctx, BlobID{}, nil, pdfMaxBytes+1)
	broken("太大", err)
	bid, bw, bs := put([]byte("%PDF-1.4 坏的"))
	_, err = s.pdfText(ctx, bid, bw, bs)
	broken("坏的", err)
	s.pdfTimeout = 300 * time.Millisecond
	for _, mode := range []string{"hang", "crash"} {
		s.pdfCmd = []string{os.Args[0], mode}
		start := time.Now()
		_, err = s.pdfText(ctx, id, wrapped, size)
		broken(mode, err)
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
	run := func(blob []byte, isPDF bool) {
		t.Helper()
		var tx *sql.Tx
		err := e.svc.extractText(ctx, BlobID(blob), textJob{PDF: isPDF}, func() (*sql.Tx, error) {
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
	if st, _ := status(doc); st != textPending || tasks() != 1 {
		t.Fatalf("PDF = %s, 任务 %d 个", st, tasks())
	}
	run(doc, true)
	run(doc, true) // 重复投递无害
	st, text := status(doc)
	if st != textReady || !text.Valid {
		t.Fatalf("抽取后 = %s %v", st, text.Valid)
	}
	var size int64
	var wrapped []byte
	_ = e.conn.QueryRow("SELECT size, dek_wrapped FROM blobs WHERE id = ?", text.String).Scan(&size, &wrapped)
	if got, err := e.svc.readBlob(BlobID([]byte(text.String)), wrapped, size, size); err != nil || !strings.Contains(string(got), "Meeting notes") {
		t.Errorf("正文 = %q, %v", got, err)
	}

	empty := upload("空.txt", []byte("\n"))
	run(empty, false)
	if st, text := status(empty); st != textReady || text.Valid {
		t.Errorf("只有空白的文本 = %s %v，应为 ready 且不存正文", st, text.Valid)
	}
	bad := upload("坏.pdf", []byte("%PDF-1.4 坏的"))
	run(bad, true)
	if st, _ := status(bad); st != textFailed {
		t.Errorf("坏 PDF = %s", st)
	}
}
