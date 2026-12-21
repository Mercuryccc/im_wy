package file

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

// 头像图片（docs/api/http/org.md「PUT /api/v1/org/me/avatar」）：用途为 avatar 的文件记录，由 org 模块调用，
// 本人以外谁能看由 org 按通讯录可见性判断。同一内容不重复存储；头像不生成缩略图，也不随保留期清理。

// SaveAvatar 把头像图片（org 已校验过格式和尺寸）加密存成本人的文件记录，记为已用掉，返回文件 ID。
func (s *Service) SaveAvatar(ctx context.Context, userID int64, mime string, data []byte) (int64, error) {
	name := map[string]string{"image/png": "avatar.png", "image/jpeg": "avatar.jpg"}[mime]
	if name == "" {
		return 0, fmt.Errorf("file: 头像类型 %q 不支持", mime)
	}
	sum := sha256.Sum256(data)
	var id int64
	var err error
	for range 2 { // 同时有人存了相同内容（唯一键冲突）时，第二次用已有的
		var placed *BlobID
		err = s.inTx(ctx, func(q *db.Queries) error {
			now := s.now().UTC()
			blob, err := q.GetBlobBySHA(ctx, sql.NullString{String: string(sum[:]), Valid: true})
			if errors.Is(err, sql.ErrNoRows) {
				b, wrapped, err := s.disk.PutBlob(data)
				if err != nil {
					return err
				}
				placed, blob.ID = &b, b[:]
				err = q.InsertBlob(ctx, db.InsertBlobParams{ID: b[:], Sha256: sql.NullString{String: string(sum[:]), Valid: true},
					Size: int64(len(data)), DekWrapped: wrapped, ThumbStatus: protocol.FileThumbNone, CreatedAt: now})
				if err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if id, err = q.InsertFile(ctx, db.InsertFileParams{BlobID: blob.ID, Name: name, Mime: mime,
				UploaderKind: protocol.SenderUser, UploaderID: userID, Purpose: protocol.FilePurposeAvatar, CreatedAt: now}); err != nil {
				return err
			}
			return q.MarkFileUsed(ctx, db.MarkFileUsedParams{BoundAt: sql.NullTime{Time: now, Valid: true}, ID: id})
		})
		if err != nil && placed != nil { // 登记没成，写好的 blob 文件没人引用
			err = errors.Join(err, s.disk.RemoveBlob(*placed))
		}
		if !mysql.IsDuplicateKey(err) {
			break
		}
	}
	return id, err
}

// OpenAvatar 读出头像文件的内容和类型（不超过 512 KB，整个读进内存）；记录不在时返回 fs.ErrNotExist。
func (s *Service) OpenAvatar(ctx context.Context, fileID int64) ([]byte, string, error) {
	f, err := s.q.GetAvatarFile(ctx, fileID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", fs.ErrNotExist
	} else if err != nil {
		return nil, "", err
	}
	r, err := s.disk.OpenBlob(BlobID(f.BlobID), f.DekWrapped, f.Size)
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	_, err = r.Copy(&buf, 0, f.Size)
	if err = errors.Join(err, r.Close()); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), f.Mime, nil
}

// DropAvatar 删除换下来的头像文件记录；blob 没有别的记录引用时由无引用清理删除。
func (s *Service) DropAvatar(ctx context.Context, fileID int64) error {
	return s.q.DeleteAvatarFile(ctx, fileID)
}
