package file

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

// 应用经开放接口上传的文件（docs/api/open.md「POST /open/v1/files」），由 open 模块调用。用途为 open 的记录只有上传它的应用能引用；
// 发消息时为目标会话新建一条聊天文件记录（同一 blob），接收人按那条记录访问，规则和用户发的文件一样。

// AppMaxFile 是应用上传的大小上限；管理员设的单文件上限更小时按管理员的。
const AppMaxFile = 100 << 20

// Received 是收好、加密存了盘，但还没有登记的内容。
type Received struct {
	blob    BlobID
	wrapped []byte
	sum     [sha256.Size]byte
	Size    int64
}

// watched 记下读的时候出的错，好和写盘的错误分开。
type watched struct {
	r   io.Reader
	err error
}

func (w *watched) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		w.err = err
	}
	return n, err
}

// Receive 边读边加密存下 r 的全部内容，不在盘上留明文。之后要用 SaveApp 登记，或用 Drop 丢掉。
func (s *Service) Receive(ctx context.Context, r io.Reader) (*Received, error) {
	p, err := s.Policy(ctx)
	if err != nil {
		return nil, err
	}
	limit := min(p.MaxFileSize, AppMaxFile)
	src := &watched{r: r}
	body := bufio.NewReader(io.LimitReader(src, limit+1))
	if _, err := body.Peek(1); errors.Is(err, io.EOF) {
		return nil, invalid("file", "empty")
	}
	h := sha256.New()
	rec := &Received{}
	rec.blob, rec.wrapped, rec.Size, err = s.disk.PutBlobFrom(io.TeeReader(body, h))
	switch {
	case src.err != nil:
		return nil, invalid("file", "unreadable")
	case err != nil:
		return nil, err
	case rec.Size > limit:
		s.Drop(ctx, rec)
		return nil, fail(http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge, fmt.Sprintf("文件不能超过 %d MB", limit>>20), map[string]any{"max_size": limit})
	}
	h.Sum(rec.sum[:0])
	return rec, nil
}

// Drop 丢掉收好、没有登记的内容。
func (s *Service) Drop(ctx context.Context, rec *Received) {
	if err := s.disk.RemoveBlob(rec.blob); err != nil {
		s.log.WarnContext(ctx, "删除没有登记的文件内容失败", "blob", rec.blob.String(), "err", err)
	}
}

// SaveApp 检查名称和类型，把收好的内容登记成应用 appID 上传的文件；已有相同内容时引用已有的。不成功时内容已经丢掉。
func (s *Service) SaveApp(ctx context.Context, appID int64, name string, rec *Received) (protocol.FileRef, error) {
	ref := protocol.FileRef{Name: name, Size: rec.Size, Mime: MimeOf(name)}
	used := false
	defer func() {
		if !used {
			s.Drop(ctx, rec)
		}
	}()
	if p := NameProblem(name); p != "" {
		return ref, invalid("name", p)
	}
	if err := s.checkFile(ctx, protocol.FilePurposeOpen, name, rec.Size); err != nil {
		return ref, err
	}
	save := func() error {
		mine := false
		err := s.inTxWith(ctx, func(tx *sql.Tx, q *db.Queries) error {
			now, blob := s.now().UTC(), rec.blob
			have, err := blobBySHA(ctx, q, rec.sum[:])
			if err == nil {
				blob = BlobID(have.ID)
			} else if errors.Is(err, sql.ErrNoRows) {
				mine = true
				err = q.InsertBlob(ctx, db.InsertBlobParams{ID: blob[:], Sha256: sql.NullString{String: string(rec.sum[:]), Valid: true}, Size: rec.Size,
					DekWrapped: rec.wrapped, ThumbStatus: protocol.FileThumbNone, CreatedAt: now})
			}
			if err != nil {
				return err
			}
			if ref.ID, err = q.InsertFile(ctx, db.InsertFileParams{BlobID: blob[:], Name: name, Mime: ref.Mime, UploaderKind: protocol.SenderApp, UploaderID: appID,
				Purpose: protocol.FilePurposeOpen, CreatedAt: now}); err != nil {
				return err
			}
			return s.queueBlob(ctx, q, blob, name, s.laneOf(ctx, byApp(appID)))
		})
		used = err == nil && mine
		return err
	}
	err := save()
	if mysql.IsDuplicateKey(err) { // 同时有人存了相同内容，再来一次就会用上它的
		err = save()
	}
	return ref, err
}

// AppFile 是应用引用的一个文件；Width、Height 只在当作图片引用时有。
type AppFile struct {
	Ref           protocol.FileRef
	Width, Height int
}

// UseApp 取应用 appID 上传的文件；image 为 true 时必须是读得出尺寸的图片。field 是请求里的字段名，写进错误。
func (s *Service) UseApp(ctx context.Context, appID, id int64, image bool, field string) (AppFile, error) {
	f, err := s.q.GetFile(ctx, db.GetFileParams{ID: id})
	if errors.Is(err, sql.ErrNoRows) || err == nil && (f.Purpose != protocol.FilePurposeOpen || f.UploaderKind != protocol.SenderApp || f.UploaderID != appID) {
		return AppFile{}, fail(http.StatusNotFound, protocol.CodeNotFound, "引用的文件不存在，或不是本应用上传的", nil)
	} else if err != nil {
		return AppFile{}, err
	}
	out := AppFile{Ref: protocol.FileRef{ID: f.ID, Name: f.Name, Size: f.Size, Mime: f.Mime}}
	if !image {
		return out, nil
	}
	if !IsImage(f.Name) {
		return out, invalid(field, "not_image")
	}
	out.Width, out.Height, err = s.imageSize(f)
	var e *Error
	if errors.As(err, &e) {
		err = invalid(field, "not_image")
	}
	return out, err
}

// AttachApp 在写消息的事务 q 里，把应用上传的文件 id 放进会话 convID 的消息 msgID：新建一条聊天文件记录，返回它的 ID。
// 原来的记录记为用过，不再按“7 天没用掉”清理，以后还能再引用。
func (s *Service) AttachApp(ctx context.Context, q *db.Queries, appID, convID int64, msgID []byte, id int64) (int64, error) {
	now := s.now().UTC()
	if err := q.MarkFileUsed(ctx, db.MarkFileUsedParams{BoundAt: sql.NullTime{Time: now, Valid: true}, ID: id}); err != nil {
		return 0, err
	}
	return s.copyFile(ctx, q, protocol.SenderApp, appID, convID, msgID, id, now)
}
