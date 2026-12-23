package file

import (
	"context"
	"database/sql"

	"im/server/internal/db"
)

// 文件库用的文件记录（docs/api/http/spaces.md）：space 模块在自己的事务里调用。

// RenameSpaceFile 在事务 tx 里改文件记录的名称，类型跟着扩展名变；改成图片、PDF、文本的名称时补排缩略图和正文抽取。
func (s *Service) RenameSpaceFile(ctx context.Context, tx *sql.Tx, id int64, name string) error {
	q := s.q.WithTx(tx)
	if err := q.RenameFile(ctx, db.RenameFileParams{Name: name, Mime: MimeOf(name), ID: id}); err != nil {
		return err
	}
	raw, err := q.FileBlobID(ctx, id)
	if err != nil {
		return err
	}
	blob, err := blobIDFrom(raw)
	if err != nil {
		return err
	}
	if err := s.queueThumb(ctx, tx, blob, name); err != nil {
		return err
	}
	return s.queueText(ctx, tx, blob, name)
}
