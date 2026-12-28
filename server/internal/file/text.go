package file

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"os/exec"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"golang.org/x/text/encoding/simplifiedchinese"

	"im/server/internal/db"
	"im/server/internal/hanzi"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 正文抽取（计划「文件上传、加密存储与下载」，给「服务端搜索」检索文件内容）：建文件记录时，名称是 PDF 或纯文本的，
// blob 的 text_status 从 none 改为 pending，在同一事务里写任务；im-worker 解密原文件，取前 1 MB 文字（UTF-8），
// 加密存成派生 blob，记在 blobs.text_blob_id。Office 文件在转成 PDF 后（见 office.go）从那份 PDF 里抽取。
//
// PDF 用 github.com/ledongthuc/pdf 解析。它是个人维护的库，解析放在子进程里（本程序的 extract-pdf 子命令）：
// 只给它 64 MB 以内的文件，占用内存太多就自己退出，10 秒没完成就杀掉，崩溃也只影响子进程；这些情况都只记为抽取失败，
// 只有超时的在慢队列里再试一次，给 30 秒：页数很多，或者当时服务器忙。
//
// PDF 每页的文字后面有一个换页符 PageEnd，AI 知识库按它算页码；纯文本文件没有页。

// KindExtractText 是抽取正文的任务。
var KindExtractText = task.Kind{Name: "file.extract_text", Queue: "file.text", Summary: textSummary}

// KindExtractTextSlow 同 KindExtractText，排在慢队列里（derive.go）。
var KindExtractTextSlow = task.Kind{Name: "file.extract_text_slow", Queue: "file.text_slow", Summary: textSummary}

func textSummary(p []byte) string {
	var job textJob
	_ = json.Unmarshal(p, &job)
	return "blob " + job.Blob
}

// 正文抽取的状态（blobs.text_status），none 是没安排过。Office 文件转换不了时也记在这里。
const (
	TextNone    = "none"
	TextPending = "pending"
	TextReady   = "ready" // 没有文字的（如扫描件）没有 text_blob_id
	TextFailed  = "failed"
	TextLocked  = "locked" // 文件有密码
)

// PageEnd 是抽取好的正文里每一页结束的标记。
const PageEnd = '\f'

// exitLocked 是 extract-pdf 子命令遇到有密码的 PDF 时的退出码。
const exitLocked = 3

// exitMemory 是 extract-pdf 子命令占用内存超过 pdfHeapMax 时的退出码。
const exitMemory = 4

var (
	errLocked  = errors.New("文件有密码")
	errPDFLate = errors.New("解析超时")
)

const (
	textMax     = 1 << 20 // 只取前 1 MB 文字
	pdfMaxBytes = 64 << 20
	pdfMemLimit = 512 << 20 // 子进程的内存软上限：接近时垃圾回收更勤快，拦不住确实在用的
	pdfTimeout  = 10 * time.Second
	pdfAgain    = 3       // 再试的那一次给几倍的时间
	pdfDepth    = 64      // 页树最多看几层
	pdfNodes    = 100_000 // 页树最多看几个节点：指回上层的不会没完
)

// pdfHeapMax 是子进程在用的堆内存上限，超过就退出。切片扩容时新旧两份同时在，实际峰值会高出不少。用例里改小。
var pdfHeapMax uint64 = 768 << 20

type textJob struct {
	Blob string `json:"blob"` // blob ID，32 位十六进制
	PDF  bool   `json:"pdf"`  // 按 PDF 解析；否则按纯文本
	// Preview 表示从 Office 文件转换出来的 PDF（blobs.preview_blob_id）里抽取，不是从 blob 本身。
	Preview bool `json:"preview,omitempty"`
	Again   bool `json:"again,omitempty"` // 上次解析 PDF 超时了，这是再试的一次
}

// badText 是文件本身的问题（格式不对、太大、解析超时或崩溃），重试也不会好，记为 failed。
type badText struct{ error }

func (e badText) Unwrap() error { return e.error }

// queueText 在事务 q 里给 blob 安排正文抽取：名称是 PDF 或纯文本、blob 还是 none 时改为 pending 并写任务。
func (s *Service) queueText(ctx context.Context, q *db.Queries, blob BlobID, name string, slow func() bool) error {
	isPDF := Ext(name) == "pdf"
	if !isPDF && !textExts[Ext(name)] {
		return nil
	}
	return s.enqueueText(ctx, q, blob, textJob{PDF: isPDF}, slow)
}

// enqueueText 给还没安排过正文抽取的、以前按不对的扩展名处理而没抽出来的 blob 写任务，slow 决定进哪条队列。
func (s *Service) enqueueText(ctx context.Context, q *db.Queries, blob BlobID, job textJob, slow func() bool) error {
	n, err := q.MarkTextPending(ctx, blob[:])
	if err != nil || n == 0 {
		return err
	}
	job.Blob = hex.EncodeToString(blob[:])
	kind := KindExtractText
	if slow() {
		kind = KindExtractTextSlow
	}
	_, err = task.EnqueueTo(ctx, q, kind, job, s.now())
	return err
}

func (s *Service) handleText(ctx context.Context, t *task.Task) error {
	var job textJob
	if err := t.Decode(&job); err != nil {
		return err
	}
	id, err := hex.DecodeString(job.Blob)
	if err != nil || len(id) != len(BlobID{}) {
		return task.Permanent(fmt.Errorf("file: 正文抽取任务的 blob ID 不对：%q", job.Blob))
	}
	return s.extractText(ctx, BlobID(id), job, func() (*sql.Tx, error) { return t.Tx(ctx) })
}

// extractText 抽取 blob 的正文。begin 取任务的事务（由任务框架提交）。blob 已删除或已处理过时什么都不做。
func (s *Service) extractText(ctx context.Context, id BlobID, job textJob, begin func() (*sql.Tx, error)) error {
	b, err := s.q.GetBlob(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) || (err == nil && b.TextStatus != TextPending) {
		return nil
	} else if err != nil {
		return err
	}
	var cause error
	if !job.PDF { // 扩展名写错的：PDF 照样按 PDF 抽，Office 文件等转成 PDF 再抽，都不能当文本解
		head, err := s.readBlob(id, b.DekWrapped, b.Size, 5)
		if err != nil {
			return err
		}
		if string(head) == "%PDF-" {
			job.PDF = true
		} else if h := string(head[:min(4, len(head))]); h == zipMagic || h == oleMagic {
			if job.PDF, job.Preview = true, true; !b.PreviewBlobID.Valid {
				cause = badText{errors.New("不是文本")}
			}
		}
	}
	src := b
	if job.Preview && cause == nil {
		if src, err = s.q.GetBlob(ctx, []byte(b.PreviewBlobID.String)); err != nil {
			return err
		}
	}
	var text []byte
	switch {
	case cause != nil:
		err = cause
	case job.PDF:
		limit := s.pdfTimeout
		if job.Again {
			limit *= pdfAgain
		}
		text, err = s.pdfText(ctx, BlobID(src.ID), src.DekWrapped, src.Size, limit)
	default:
		text, err = s.plainText(BlobID(src.ID), src.DekWrapped, src.Size)
		text = bytes.ReplaceAll(text, []byte{PageEnd}, []byte("\n")) // 文本没有页
	}
	var bad badText
	if err != nil && !errors.As(err, &bad) {
		return err
	}
	tx, txErr := begin()
	if txErr != nil {
		return txErr
	}
	q := s.q.WithTx(tx)
	if status, err := q.LockText(ctx, id[:]); err != nil || status != TextPending {
		return err // 期间被别的任务处理了
	}
	switch {
	case errors.Is(bad.error, errPDFLate) && !job.Again:
		s.log.InfoContext(ctx, "extract text again", "blob", hex.EncodeToString(id[:]), "err", bad.error)
		job.Blob, job.Again = hex.EncodeToString(id[:]), true
		_, err := task.EnqueueTo(ctx, q, KindExtractTextSlow, job, s.now())
		return err
	case bad.error != nil:
		s.log.WarnContext(ctx, "extract text failed", "blob", hex.EncodeToString(id[:]), "err", bad.error)
		return s.noText(ctx, q, id, bad.error)
	case len(bytes.TrimSpace(text)) == 0: // 没有文字（如扫描件），只有空白也算
		return s.noText(ctx, q, id, nil)
	}
	out, wrapped, err := s.disk.PutBlob(text)
	if err != nil {
		return err
	}
	err = q.InsertBlob(ctx, db.InsertBlobParams{ID: out[:], Size: int64(len(text)), DekWrapped: wrapped,
		ThumbStatus: protocol.FileThumbNone, CreatedAt: s.now().UTC()})
	if err == nil {
		err = q.SetText(ctx, db.SetTextParams{TextStatus: TextReady, TextBlobID: sql.NullString{String: string(out[:]), Valid: true}, ID: id[:]})
	}
	if err == nil && s.onText != nil {
		err = s.onText(ctx, q, id, true)
	}
	if err != nil {
		return errors.Join(err, s.disk.RemoveBlob(out))
	}
	return nil
}

// noText 记下 blob 没有正文：cause 是抽不出来的原因，nil 是文件里没有文字。
func (s *Service) noText(ctx context.Context, q *db.Queries, id BlobID, cause error) error {
	status := TextReady
	if errors.Is(cause, errLocked) {
		status = TextLocked
	} else if cause != nil {
		status = TextFailed
	}
	err := q.SetText(ctx, db.SetTextParams{TextStatus: status, ID: id[:]})
	if err == nil && s.onText != nil {
		err = s.onText(ctx, q, id, false)
	}
	return err
}

// HasText 报告这个名称的文件能不能抽出文字：PDF、Office 文件、纯文本。
func HasText(name string) bool {
	ext := Ext(name)
	return ext == "pdf" || officeExts[ext] || textExts[ext]
}

// QueueText 给还没安排过正文抽取的 blob 补排（Office 文件先排转换，转好了的从转出来的 PDF 抽取），返回以后会不会有结果：
// 没有可排的、Office 文件以前转换失败或超时的返回 false。知识库成批调用，都进慢队列。
func (s *Service) QueueText(ctx context.Context, blob BlobID, name string) (coming bool, err error) {
	err = s.inTxWith(ctx, func(_ *sql.Tx, q *db.Queries) error {
		b, err := q.GetBlob(ctx, blob[:])
		if err != nil {
			return err
		}
		switch {
		case !officeExts[Ext(name)]:
			err = s.queueText(ctx, q, blob, name, always(true))
		case b.PreviewBlobID.Valid:
			err = s.enqueueText(ctx, q, blob, textJob{PDF: true, Preview: true}, always(true))
		default:
			err = s.queueOffice(ctx, q, blob, name, always(true))
		}
		if err != nil {
			return err
		}
		b, err = q.GetBlob(ctx, blob[:]) // 没排上的，可能是别处已经排了，也可能是排不了
		coming = b.TextStatus != TextNone && b.TextStatus != TextFailed || waiting(b.PreviewStatus.String)
		return err
	})
	return coming, err
}

// ReadText 读抽取好的正文：id、wrapped、size 是 text_blob_id 指向的 blob 的。
func (s *Service) ReadText(id BlobID, wrapped []byte, size int64) (string, error) {
	b, err := s.readBlob(id, wrapped, size, size)
	return string(b), err
}

// readBlob 解密读出 blob 的前 n 字节。
func (s *Service) readBlob(id BlobID, wrapped []byte, size, n int64) ([]byte, error) {
	r, err := s.disk.OpenBlob(id, wrapped, size)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	_, err = r.Copy(&buf, 0, min(n, size))
	return buf.Bytes(), errors.Join(err, r.Close())
}

// plainText 取纯文本文件的前 1 MB：是合法 UTF-8 时照用，否则按 GB18030 解码（files.md「文本预览的编码」）。
func (s *Service) plainText(id BlobID, wrapped []byte, size int64) ([]byte, error) {
	raw, err := s.readBlob(id, wrapped, size, textMax)
	if err != nil {
		return nil, err
	}
	return cutUTF8(decodeText(raw, size > textMax), textMax), nil
}

// decodeText 把文本转成 UTF-8：本来就是合法 UTF-8 时照用，否则按 GB18030 解码，解不出的字节换成 U+FFFD。
// cut 表示 raw 只是文件的开头，截在字符中间时去掉末尾不完整的字符。
func decodeText(raw []byte, cut bool) []byte {
	t := raw
	if cut {
		t = cutUTF8(raw, len(raw))
	}
	if utf8.Valid(t) {
		return t
	}
	out := make([]byte, 3*len(raw))                                             // 每个字节最多变成 3 字节
	n, _, _ := simplifiedchinese.GB18030.NewDecoder().Transform(out, raw, !cut) // 只会因末尾字符不完整而报错
	return out[:n]
}

// cutUTF8 把 b 截到不超过 n 字节，并去掉末尾不完整的字符。
func cutUTF8(b []byte, n int) []byte {
	b = b[:min(len(b), n)]
	for i := 0; i < utf8.UTFMax && len(b) > 0; i++ {
		if r, size := utf8.DecodeLastRune(b); r != utf8.RuneError || size > 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return b
}

// pdfText 在子进程里抽 PDF 的正文，最多 limit 这么久。
func (s *Service) pdfText(ctx context.Context, id BlobID, wrapped []byte, size int64, limit time.Duration) ([]byte, error) {
	if size > pdfMaxBytes {
		return nil, badText{fmt.Errorf("PDF 有 %d 字节，超过 %d", size, pdfMaxBytes)}
	}
	data, err := s.readBlob(id, wrapped, size, size)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.pdfCmd[0], s.pdfCmd[1:]...) //nolint:gosec // 命令是本程序自己
	cmd.Stdin = bytes.NewReader(data)
	var out bytes.Buffer
	cmd.Stdout = &out // 子进程最多写 1 MB；stderr 不收，免得文件内容进日志
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if ctx.Err() != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			err = fmt.Errorf("%w，超过 %s 没完成：%w", errPDFLate, limit, err)
		} else if errors.As(err, &exit) && exit.ExitCode() == exitLocked {
			err = errLocked
		} else if exit != nil && exit.ExitCode() == exitMemory {
			err = errors.New("解析时占用内存太多")
		}
		return nil, badText{err}
	}
	return cutUTF8(bytes.ToValidUTF8(out.Bytes(), nil), textMax), nil
}

// ExtractPDF 是 extract-pdf 子命令（只由 im-worker 在子进程里调用），返回退出码：从 in 读 PDF（最多 64 MB），
// 把前 1 MB 正文写到 out。占用内存太多时直接结束进程（exitMemory），所以只能在单独的进程里调用。
func ExtractPDF(in io.Reader, out io.Writer) int {
	switch err := extractPDF(in, out); {
	case err == nil:
		return 0
	case errors.Is(err, pdf.ErrInvalidPassword),
		strings.HasPrefix(err.Error(), "unsupported PDF: encryption"),           // 这个库不会解的加密
		strings.HasPrefix(err.Error(), "malformed PDF: 256-bit encryption key"): // AES-256 也不会解，它先看的是密钥长度
		return exitLocked
	}
	return 1
}

// extractPDF 在 PDF 格式不对时返回错误；库内部崩溃转成错误。
func extractPDF(in io.Reader, out io.Writer) (err error) {
	debug.SetMemoryLimit(pdfMemLimit)
	stop := make(chan struct{})
	defer close(stop)
	go watchHeap(stop)
	data, err := io.ReadAll(io.LimitReader(in, pdfMaxBytes+1))
	if err != nil {
		return err
	}
	if len(data) > pdfMaxBytes {
		return errors.New("PDF 太大")
	}
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("PDF 格式不对：%v", e)
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	var b strings.Builder
	for p := range pages(r.Trailer().Key("Root").Key("Pages")) {
		t, err := p.GetPlainText(nil)
		if err != nil {
			return err
		}
		b.WriteString(strings.ReplaceAll(t, string(PageEnd), " "))
		b.WriteRune(PageEnd)
		if b.Len() >= textMax {
			break
		}
	}
	_, err = out.Write(cutUTF8([]byte(hanzi.Unradical(b.String())), textMax))
	return err
}

// pages 按顺序给出页树 root 里的每一页。库的 Reader.Page(i) 每次都从第一页数起，每数一页解析一次页对象，几百页的就要十几秒。
// 和库一样，类型不是 Pages、Page 的跳过。
func pages(root pdf.Value) iter.Seq[pdf.Page] {
	left := pdfNodes
	var walk func(v pdf.Value, depth int, yield func(pdf.Page) bool) bool
	walk = func(v pdf.Value, depth int, yield func(pdf.Page) bool) bool {
		if v.Key("Type").Name() != "Pages" || depth == pdfDepth {
			return true
		}
		kids := v.Key("Kids")
		for i := range kids.Len() {
			if left--; left < 0 {
				return false
			}
			kid := kids.Index(i)
			if kid.Key("Type").Name() == "Page" && !yield(pdf.Page{V: kid}) || !walk(kid, depth+1, yield) {
				return false
			}
		}
		return true
	}
	return func(yield func(pdf.Page) bool) { walk(root, 0, yield) }
}

// watchHeap 每 20 毫秒看一次在用的堆内存，超过 pdfHeapMax 就结束进程：解析库对没有结尾的字符串、数组不设上限。
func watchHeap(stop <-chan struct{}) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	m := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			if metrics.Read(m); m[0].Value.Uint64() > pdfHeapMax {
				os.Exit(exitMemory)
			}
		}
	}
}

// defaultPDFCmd 是抽 PDF 正文的子进程：本程序的 extract-pdf 子命令。
func defaultPDFCmd() []string {
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	return []string{exe, "extract-pdf"}
}
