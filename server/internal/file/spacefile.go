package file

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 文件库用的文件记录（docs/api/http/spaces.md）：space 模块调用，写操作都在它的事务里。

// SpaceSource 是要登记到文件库的文件。
type SpaceSource struct {
	ID      int64
	Name    string
	Size    int64
	SpaceID int64 // 上传到的空间；聊天文件为 0
	Own     bool  // 本人上传的
}

func errNoSource() error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在，或你无权下载", nil)
}

// SpaceSource 取 userID 要登记到文件库的文件：本人能下载的聊天文件和文件库文件，其他的（含已撤回的）一律 not_found。
func (s *Service) SpaceSource(ctx context.Context, userID, id int64) (*SpaceSource, error) {
	f, err := s.access(ctx, userID, id)
	var e *Error
	if errors.As(err, &e) || err == nil && f.Purpose != protocol.FilePurposeChat && f.Purpose != protocol.FilePurposeSpace {
		return nil, errNoSource()
	} else if err != nil {
		return nil, err
	}
	return &SpaceSource{ID: f.ID, Name: f.Name, Size: f.Size, SpaceID: f.SpaceID.Int64,
		Own: f.UploaderKind == protocol.SenderUser && f.UploaderID == userID}, nil
}

// BindSpaceFile 把上传到空间、还没登记的文件记录 id 登记为名称 name。
func (s *Service) BindSpaceFile(ctx context.Context, tx *sql.Tx, id int64, name string, now time.Time) error {
	if err := s.q.WithTx(tx).MarkFileUsed(ctx, db.MarkFileUsedParams{BoundAt: sql.NullTime{Time: now, Valid: true}, ID: id}); err != nil {
		return err
	}
	return s.RenameSpaceFile(ctx, tx, id, name)
}

// CopySpaceFile 为空间新建一条文件记录，内容和文件记录 from 相同（不重复存储），返回新记录的 ID。
func (s *Service) CopySpaceFile(ctx context.Context, tx *sql.Tx, from, spaceID, userID int64, name string, now time.Time) (int64, error) {
	res, err := s.q.WithTx(tx).CopyFileToSpace(ctx, db.CopyFileToSpaceParams{Name: name, Mime: MimeOf(name), UploaderID: userID,
		SpaceID: sql.NullInt64{Int64: spaceID, Valid: true}, BoundAt: sql.NullTime{Time: now, Valid: true}, CreatedAt: now, ID: from})
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 { // 原记录在校验之后被删了
		return 0, errors.Join(err, errNoSource())
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, s.queueDerived(ctx, tx, id, name)
}

// RenameSpaceFile 改文件记录的名称，类型跟着扩展名变；改成图片、PDF、文本的名称时补排缩略图和正文抽取。
func (s *Service) RenameSpaceFile(ctx context.Context, tx *sql.Tx, id int64, name string) error {
	if err := s.q.WithTx(tx).RenameFile(ctx, db.RenameFileParams{Name: name, Mime: MimeOf(name), ID: id}); err != nil {
		return err
	}
	return s.queueDerived(ctx, tx, id, name)
}

// queueDerived 按名称的类型排缩略图、Office 转换和正文抽取，这份内容已经排过的不重复。
func (s *Service) queueDerived(ctx context.Context, tx *sql.Tx, id int64, name string) error {
	raw, err := s.q.WithTx(tx).FileBlobID(ctx, id)
	if err != nil {
		return err
	}
	blob, err := blobIDFrom(raw)
	if err != nil {
		return err
	}
	return s.queueBlob(ctx, tx, blob, name)
}

// queueBlob 按名称的类型给 blob 排缩略图、Office 转换和正文抽取。
func (s *Service) queueBlob(ctx context.Context, tx *sql.Tx, blob BlobID, name string) error {
	if err := s.queueThumb(ctx, tx, blob, name); err != nil {
		return err
	}
	if err := s.queueOffice(ctx, tx, blob, name); err != nil {
		return err
	}
	return s.queueText(ctx, tx, blob, name)
}
