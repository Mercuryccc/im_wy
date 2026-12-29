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
	"slices"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/gotenberg"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// Office 转换（files.md「GET /api/v1/files/{file_id}/preview」，技术设计「Office 转换」）：建文件记录时，名称是 Office 文档、
// 不超过 100 MB 的，blob 的 preview_status 改为 queued，在同一事务里写任务；im-worker 解密原文件交给 Gotenberg，
// 得到的 PDF 加密存成派生 blob，记在 blobs.preview_blob_id，再安排从 PDF 里抽取正文。没排过的，第一次请求预览时补排。

// KindPreview 是把 Office 文档转成 PDF 的任务。
var KindPreview = task.Kind{Name: "file.preview", Queue: "file.preview", Summary: officeSummary}

// KindPreviewSlow 同 KindPreview，排在慢队列里（derive.go）。
var KindPreviewSlow = task.Kind{Name: "file.preview_slow", Queue: "file.preview_slow", Summary: officeSummary}

func officeSummary(p []byte) string {
	var job officeJob
	_ = json.Unmarshal(p, &job)
	return "blob " + job.Blob
}

// Office 转换的状态（blobs.preview_status），NULL 是没排过。queued、converting、ready、failed 同 protocol 的
// 预览状态；超时单独记，接口上是 failed + convert_timeout。
const previewTimeout = "timeout"

const (
	officeMaxBytes = 100 << 20
	// officeAttempts 是 Gotenberg 出错（5xx）时最多转几次。文档让 LibreOffice 崩溃时它也返回 500，和服务本身的问题分不开，
	// 所以多试几次，仍不行就当作文档的问题。
	officeAttempts = 3
)

// Converter 把 Office 文档转成 PDF，由 gotenberg.Client 实现。
type Converter interface {
	Convert(ctx context.Context, ext string, size int64, write func(io.Writer) error, read func(io.Reader) error) error
}

type officeJob struct {
	Blob string `json:"blob"`          // blob ID，32 位十六进制
	Ext  string `json:"ext"`           // 文件名的扩展名，小写、不带点
	Who  string `json:"who,omitempty"` // 用时算在谁头上（lane.who）
	// Tried 是改排到慢队列以前失败过几次。
	Tried int `json:"tried,omitempty"`
}

// queueOffice 在事务 q 里给 blob 安排转换：名称是 Office 文档、不超过 100 MB、还没排过时改为 queued 并写任务，slow 决定进哪条队列。
func (s *Service) queueOffice(ctx context.Context, q *db.Queries, blob BlobID, name string, slow lane) error {
	ext := Ext(name)
	if s.office == nil || !officeExts[ext] {
		return nil
	}
	n, err := q.MarkPreviewQueued(ctx, db.MarkPreviewQueuedParams{ID: blob[:], Size: officeMaxBytes})
	if err != nil || n == 0 {
		return err
	}
	kind := KindPreview
	if slow.office() {
		kind = KindPreviewSlow
	}
	_, err = task.EnqueueTo(ctx, q, kind, officeJob{Blob: hex.EncodeToString(blob[:]), Ext: ext, Who: slow.who}, s.now())
	return err
}

func (s *Service) handleOffice(ctx context.Context, t *task.Task, slow bool) error {
	var job officeJob
	if err := t.Decode(&job); err != nil {
		return err
	}
	id, err := hex.DecodeString(job.Blob)
	if err != nil || len(id) != len(BlobID{}) || !officeExts[job.Ext] {
		return task.Permanent(fmt.Errorf("file: Office 转换任务的内容不对：%q %q", job.Blob, job.Ext))
	}
	return s.convertOffice(ctx, BlobID(id), job, t.Attempts, slow, func() (*sql.Tx, error) { return t.Tx(ctx) })
}

// convertOffice 把 blob 转成 PDF。attempts 是之前失败过几次；slow 是任务来自慢队列，转好以后的正文抽取也进慢队列；
// begin 取任务的事务（由任务框架提交）。blob 已删除或已处理过时什么都不做。快队列里轮到时本人用掉的时间已经超了的，改排到慢队列。
func (s *Service) convertOffice(ctx context.Context, id BlobID, job officeJob, attempts int, slow bool, begin func() (*sql.Tx, error)) error {
	if s.office == nil {
		return errors.New("file: 没有设置 IM_GOTENBERG_URL（Gotenberg 地址），不能转换 Office 文件")
	}
	if !slow && s.officeOver(ctx, job.Who) { // 等位置以前就让：拿到位置再让的话，每让一个都要等慢队列转完一个
		tx, err := begin()
		if err != nil {
			return err
		}
		job.Tried += attempts // 新任务的失败次数从 0 算起
		_, err = task.EnqueueTo(ctx, s.q.WithTx(tx), KindPreviewSlow, job, s.now())
		return err
	}
	select { // 等另一条队列正在转的那一个；轮到以后才显示转换中
	case s.officeSlot <- struct{}{}:
		defer func() { <-s.officeSlot }()
	case <-task.Stopping(ctx):
		return task.ErrStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	select { // 两个同时有时上面是随便选的
	case <-task.Stopping(ctx):
		return task.ErrStopped
	default:
	}
	b, err := s.q.GetBlob(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !waiting(b.PreviewStatus.String)) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.q.SetPreviewConverting(ctx, id[:]); err != nil {
		return err
	}
	start := s.now()
	out, wrapped, size, err := s.officePDF(ctx, id, b.DekWrapped, b.Size, job.Ext)
	s.addOfficeUsed(ctx, job.Who, s.now().Sub(start))
	status := protocol.FilePreviewStatusReady
	var se *gotenberg.StatusError
	switch {
	case err == nil:
	case errors.Is(err, gotenberg.ErrTimeout):
		status = previewTimeout
	case errors.Is(err, errLocked), errors.Is(err, gotenberg.ErrDocument), errors.As(err, &se) && se.Status >= 500 && job.Tried+attempts+1 >= officeAttempts:
		status = protocol.FilePreviewStatusFailed
	default: // 可以重试：退回排队中。im-worker 退出时 ctx 已取消，也要能写
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(err, s.q.SetPreviewRequeued(back, id[:]))
	}
	if err != nil {
		s.log.WarnContext(ctx, "office convert failed", "blob", hex.EncodeToString(id[:]), "err", err)
	}
	if done, err := s.finishOffice(ctx, id, status, err, out, wrapped, size, slow, begin); err != nil || !done {
		if status == protocol.FilePreviewStatusReady {
			err = errors.Join(err, s.disk.RemoveBlob(out))
		}
		return err
	}
	return nil
}

func waiting(status string) bool {
	return status == protocol.FilePreviewStatusQueued || status == protocol.FilePreviewStatusConverting
}

// finishOffice 在任务的事务里记下结果；转好的再安排抽取正文，没转成的（原因是 cause）也就没有正文，以前按别的扩展名没抽出来的再通知一次。期间已被别的任务处理了时返回 false。
func (s *Service) finishOffice(ctx context.Context, id BlobID, status string, cause error, out BlobID, wrapped []byte, size int64, slow bool, begin func() (*sql.Tx, error)) (bool, error) {
	tx, err := begin()
	if err != nil {
		return false, err
	}
	q := s.q.WithTx(tx)
	if st, err := q.LockPreview(ctx, id[:]); errors.Is(err, sql.ErrNoRows) || (err == nil && !waiting(st.String)) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	set := db.SetPreviewParams{PreviewStatus: sql.NullString{String: status, Valid: true}, ID: id[:]}
	if status != protocol.FilePreviewStatusReady {
		if err := q.SetPreview(ctx, set); err != nil {
			return true, err
		}
		if text, err := q.LockText(ctx, id[:]); err != nil || text != TextNone && text != TextFailed {
			return true, err
		}
		return true, s.noText(ctx, q, id, cause)
	}
	if err := q.InsertBlob(ctx, db.InsertBlobParams{ID: out[:], Size: size, DekWrapped: wrapped,
		ThumbStatus: protocol.FileThumbNone, CreatedAt: s.now().UTC()}); err != nil {
		return false, err
	}
	set.PreviewBlobID = sql.NullString{String: string(out[:]), Valid: true}
	if err := q.SetPreview(ctx, set); err != nil {
		return false, err
	}
	return true, s.enqueueText(ctx, q, id, textJob{PDF: true, Preview: true}, always(slow))
}

// officePDF 解密原文件、转换，把得到的 PDF 加密存成新的 blob；明文不落盘。
func (s *Service) officePDF(ctx context.Context, id BlobID, wrapped []byte, size int64, ext string) (out BlobID, outWrapped []byte, outSize int64, err error) {
	r, err := s.disk.OpenBlob(id, wrapped, size)
	if err != nil {
		return out, nil, 0, err
	}
	defer func() { _ = r.Close() }()
	if ext, err = officeExt(ext, r.Reader, size); err != nil {
		return out, nil, 0, err
	}
	err = s.office.Convert(ctx, ext, size, func(w io.Writer) error {
		_, err := r.Copy(w, 0, size)
		return err
	}, func(pdf io.Reader) error {
		out, outWrapped, outSize, err = s.disk.PutBlobFrom(pdf)
		return err
	})
	if errors.Is(err, gotenberg.ErrDocument) { // 转不了才看是不是有密码：Excel 的“保护工作簿”也会加密，但不用密码就能打开
		if yes, lerr := locked(ext, r.Reader, size); lerr != nil {
			err = lerr
		} else if yes {
			err = errLocked
		}
	}
	return out, outWrapped, outSize, err
}

// officeExt 是发给 Gotenberg 的扩展名。它不认 WPS 的 et、dps，wps 又会当成微软 Works 的文档；WPS 存的其实是
// Office 97–2003（OLE）或 OOXML（ZIP）格式，按文件头换成对应的 Office 扩展名。
func officeExt(ext string, r *Reader, size int64) (string, error) {
	old, ok := map[string]string{"wps": "doc", "et": "xls", "dps": "ppt"}[ext]
	if !ok {
		return ext, nil
	}
	var head headWriter
	if _, err := r.Copy(&head, 0, min(size, 4)); err != nil {
		return "", err
	}
	if string(head) == zipMagic {
		return old + "x", nil
	}
	return old, nil
}

// oleMagic 是 OLE 文件的文件头。docx、xlsx、pptx 本来是 ZIP，加了密码以后外面是一个 OLE 文件，里面有名为 lockedName 的流。
const (
	oleMagic = "\xD0\xCF\x11\xE0"
	zipMagic = "PK\x03\x04"
)

var lockedName = func() (b []byte) {
	for _, c := range []byte("EncryptedPackage") {
		b = append(b, c, 0) // 目录里的名字是 UTF-16
	}
	return b
}()

// locked 报告 docx、xlsx、pptx 是不是加了密码。旧格式（doc、xls、ppt）加了密码认不出来，转换时会失败。
func locked(ext string, r *Reader, size int64) (bool, error) {
	if !strings.HasSuffix(ext, "x") {
		return false, nil
	}
	var head headWriter
	if _, err := r.Copy(&head, 0, min(size, 4)); err != nil || string(head) != oleMagic {
		return false, err
	}
	find := finder{want: lockedName}
	_, err := r.Copy(&find, 0, size)
	return find.found, err
}

// finder 在写进来的内容里找 want。
type finder struct {
	want, tail []byte
	found      bool
}

func (f *finder) Write(p []byte) (int, error) {
	if !f.found {
		buf := append(f.tail, p...)
		f.found = bytes.Contains(buf, f.want)
		f.tail = slices.Clone(buf[max(0, len(buf)-len(f.want)+1):]) // 可能正好分在两次里
	}
	return len(p), nil
}

type headWriter []byte

func (h *headWriter) Write(p []byte) (int, error) {
	*h = append(*h, p...)
	return len(p), nil
}

// officePreview 是 Office 文件的预览状态；还没排过的显示排队中，由 ensureOffice 补排。
func (s *Service) officePreview(f db.GetFileRow) protocol.FilePreview {
	p := protocol.FilePreview{Kind: protocol.FilePreviewKindOffice, Status: f.PreviewStatus.String}
	switch {
	case p.Status == protocol.FilePreviewStatusReady && f.PreviewBlobID.Valid:
		p.ContentType = "application/pdf"
	case p.Status == previewTimeout:
		p.Status, p.Reason = protocol.FilePreviewStatusFailed, protocol.FilePreviewReasonConvertTimeout
	case p.Status == protocol.FilePreviewStatusFailed, p.Status == protocol.FilePreviewStatusReady:
		p.Status, p.Reason = protocol.FilePreviewStatusFailed, protocol.FilePreviewReasonConvertFailed
	case f.Size > officeMaxBytes:
		p.Status, p.Reason = protocol.FilePreviewStatusUnsupported, protocol.FilePreviewReasonTooLarge
	case s.office == nil:
		p.Status, p.Reason = protocol.FilePreviewStatusUnsupported, protocol.FilePreviewReasonTypeUnsupported
	case !f.PreviewStatus.Valid:
		p.Status = protocol.FilePreviewStatusQueued
	}
	return p
}

// ensureOffice 给还没排过转换的 Office 文件补排（例如接上转换之前上传的），算在请求预览的 userID 头上；已经排过的什么都不做。
func (s *Service) ensureOffice(ctx context.Context, userID int64, f db.GetFileRow, p protocol.FilePreview) error {
	if f.PreviewStatus.Valid || p.Kind != protocol.FilePreviewKindOffice || p.Status != protocol.FilePreviewStatusQueued {
		return nil
	}
	return s.inTxWith(ctx, func(_ *sql.Tx, q *db.Queries) error {
		return s.queueOffice(ctx, q, BlobID(f.BlobID), f.Name, s.laneOf(ctx, byUser(userID)))
	})
}
