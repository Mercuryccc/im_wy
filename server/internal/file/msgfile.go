package file

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 在消息里使用文件（files.md「在消息里使用文件」）：im 发消息、转发时调用。

// HTTPStatus 和 ProtocolError 让其他模块（im）原样转出文件模块的业务错误。
func (e *Error) HTTPStatus() int               { return e.Status }
func (e *Error) ProtocolError() protocol.Error { return e.Body }

// Used 是消息里要用的文件：Ref 补全了文件名、大小和类型；Bind 报告它是这个会话里还没被消息引用的聊天文件，写消息时可以
// 直接绑定，否则写消息时为这个会话新建一条文件记录，表情一律新建；Width、Height 是从表情图片里读出来的，别的为 0。
type Used struct {
	Ref           protocol.FileRef
	Bind          bool
	Width, Height int
}

// Use 校验 userID 能在会话 convID 的 kind 消息（image、file、sticker）里使用文件 id（messages.md「文件引用」）。
func (s *Service) Use(ctx context.Context, userID, convID int64, kind string, id int64) (u Used, err error) {
	f, err := s.access(ctx, userID, id)
	var e *Error
	if errors.As(err, &e) { // 已撤回的也一样不能用
		return u, fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在或你无权使用", nil)
	} else if err != nil {
		return u, err
	}
	ext := Ext(f.Name)
	switch {
	case kind == protocol.MsgKindImage && !imageExts[ext], kind == protocol.MsgKindSticker && !stickerExt(ext):
		return u, invalid("content.file.id", "not_image")
	case kind == protocol.MsgKindSticker && f.Size > protocol.StickerMaxBytes:
		return u, invalid("content.file.id", "too_large")
	case kind == protocol.MsgKindSticker:
		if u.Width, u.Height, err = s.stickerSize(f, "content.file.id"); err != nil {
			return u, err
		}
	}
	u.Ref = protocol.FileRef{ID: f.ID, Name: f.Name, Size: f.Size, Mime: f.Mime}
	u.Bind = kind != protocol.MsgKindSticker && f.Purpose == protocol.FilePurposeChat && f.ConvID.Int64 == convID && !f.MsgID.Valid
	return u, nil
}

// UseUploaded 校验补传降级消息时带的文件：必须是 userID 为会话 convID 上传的聊天文件，SHA-256 和大小与签名里的描述 d 一致，
// 能用在 kind 消息里；以后用的是签名里的文件名，所以它也要符合现在的文件策略。返回值同 Used.Bind。
func (s *Service) UseUploaded(ctx context.Context, userID, convID int64, kind string, id int64, d protocol.OfflineFileDesc) (bool, error) {
	u, err := s.Use(ctx, userID, convID, kind, id)
	if err != nil {
		return false, err
	}
	f, err := s.q.GetFile(ctx, db.GetFileParams{UserID: userID, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return false, errFileNotFound()
	} else if err != nil {
		return false, err
	}
	if f.UploaderKind != protocol.SenderUser || f.UploaderID != userID || f.Purpose != protocol.FilePurposeChat || f.ConvID.Int64 != convID ||
		f.Size != d.Size || hex.EncodeToString([]byte(f.Sha256.String)) != d.SHA256 {
		return false, errFileNotFound()
	}
	p, err := s.Policy(ctx)
	if err != nil {
		return false, err
	}
	if ext := Ext(d.Name); !p.Allows(ext) || kind == protocol.MsgKindImage && !imageExts[ext] {
		return false, errFileNotFound()
	}
	return u.Bind, nil
}

// Rename 在写消息的事务 q 里把消息 msgID 的文件 id 改名（类型跟着文件名定），搜索和下载用的就是这个名称；
// 按新的类型补排缩略图、转换和正文抽取。都进慢队列：调用方拿着会话的行锁，不为了选队列等 Redis，而且只有上传时换了扩展名的才会真的排上。
func (s *Service) Rename(ctx context.Context, q *db.Queries, id int64, msgID []byte, name string) error {
	if err := q.RenameMsgFile(ctx, db.RenameMsgFileParams{Name: name, Mime: MimeOf(name), ID: id, MsgID: sql.NullString{String: string(msgID), Valid: true}}); err != nil {
		return err
	}
	return s.queueDerived(ctx, q, id, name, always(true))
}

func stickerExt(ext string) bool { return slices.Contains(stickerExts, ext) }

// Attach 在写消息的事务 q 里把文件 id 放进会话 convID 的消息 msgID（发送者 userID），返回消息里要写的文件 ID。
// bind 时直接绑定；已被别的消息抢先绑定时，和 bind 为 false 一样为这个会话新建一条文件记录（同一 blob，不重复存储）。
func (s *Service) Attach(ctx context.Context, q *db.Queries, userID, convID int64, msgID []byte, id int64, bind bool,
	now time.Time) (int64, error) {
	if bind {
		res, err := q.BindFile(ctx, db.BindFileParams{MsgID: sql.NullString{String: string(msgID), Valid: true}, BoundAt: sql.NullTime{Time: now, Valid: true}, ID: id,
			ConvID: sql.NullInt64{Int64: convID, Valid: true}})
		if err != nil {
			return 0, err
		}
		if n, err := res.RowsAffected(); err != nil || n == 1 {
			return id, err
		}
	}
	return s.copyFile(ctx, q, protocol.SenderUser, userID, convID, msgID, id, now)
}

// copyFile 为会话新建一条属于消息 msgID 的聊天文件记录，和文件 id 引用同一 blob；返回新记录的 ID。
func (s *Service) copyFile(ctx context.Context, q *db.Queries, kind string, uploader, convID int64, msgID []byte, id int64, now time.Time) (int64, error) {
	res, err := q.CopyFile(ctx, db.CopyFileParams{UploaderKind: kind, UploaderID: uploader, ConvID: sql.NullInt64{Int64: convID, Valid: true},
		MsgID: sql.NullString{String: string(msgID), Valid: true}, BoundAt: sql.NullTime{Time: now, Valid: true}, CreatedAt: now, ID: id})
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 { // 原记录在校验之后被删了
		return 0, errors.Join(err, errFileNotFound())
	}
	return res.LastInsertId()
}
