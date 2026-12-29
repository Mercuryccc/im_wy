package im

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
)

// 补传带文件的降级消息：签名里只有文件描述（名称、大小、SHA-256），文件由补传的人恢复后先上传，再用 file_id 绑定；
// 还没人上传时照常入库，file.id 为 0，以后有人带着文件补传同一条消息时补上。

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// offlineFileBody 是 image、file 消息签名里的内容。
type offlineFileBody struct {
	File   protocol.OfflineFileDesc `json:"file"`
	Width  int                      `json:"width"`
	Height int                      `json:"height"`
	Quote  *protocol.MsgQuote       `json:"quote"`
}

func (b offlineFileBody) valid(kind string) bool {
	return file.NameProblem(b.File.Name) == "" && b.File.Size > 0 && sha256Pattern.MatchString(b.File.SHA256) &&
		(kind == protocol.MsgKindFile || b.Width > 0 && b.Height > 0)
}

// content 是存库的内容。文件名用签名里的，不用补传的人上传时的：消息显示成发送者发的，别人不能改名。
func (b offlineFileBody) content(kind string, fileID int64, quote *protocol.MsgQuote) (json.RawMessage, error) {
	ref := protocol.FileRef{ID: fileID, Name: b.File.Name, Size: b.File.Size, Mime: file.MimeOf(b.File.Name)}
	if kind == protocol.MsgKindImage {
		return json.Marshal(protocol.ImageContent{File: ref, Width: b.Width, Height: b.Height, Quote: quote})
	}
	return json.Marshal(protocol.FileContent{File: ref, Quote: quote})
}

// offlineFile 校验图片、文件消息，返回存库的内容、文件名，和写消息时绑定文件的 prepare（没带 file_id 时为 nil）。
func (s *Service) offlineFile(ctx context.Context, conv Conv, sender Member, submitter int64, m protocol.OfflineSignedMessage, fileID int64) (
	json.RawMessage, string, prepareFunc, error) {
	var b offlineFileBody
	if json.Unmarshal(m.Content, &b) != nil || !b.valid(m.Kind) {
		return nil, "", nil, rejected(protocol.OfflineRejectInvalidContent)
	}
	quote, err := s.offlineQuote(ctx, conv.ID, sender, b.Quote)
	if err != nil {
		return nil, "", nil, err
	}
	content, err := b.content(m.Kind, 0, quote)
	if err != nil || fileID == 0 {
		return content, b.File.Name, nil, err
	}
	bind, err := s.offlineUse(ctx, submitter, conv.ID, m.Kind, b.File, fileID)
	if err != nil {
		return nil, "", nil, err
	}
	return content, b.File.Name, func(ctx context.Context, q *db.Queries, x *Message) error {
		id, err := s.offlineBind(ctx, q, submitter, *x, b.File, fileID, bind, x.CreatedAt)
		if err != nil {
			return err
		}
		x.Content, err = b.content(m.Kind, id, quote)
		return err
	}, nil
}

// offlineUse 核对文件是 submitter 为这个会话上传的、和文件描述一致，返回能不能直接绑定；不一致时返回 file_mismatch。
// 用已经发过的文件太多时返回 rate_limited，不算拒绝，终端过一会儿重传。
func (s *Service) offlineUse(ctx context.Context, submitter, convID int64, kind string, d protocol.OfflineFileDesc, fileID int64) (bool, error) {
	if s.files == nil {
		return false, rejected(protocol.OfflineRejectFileMismatch)
	}
	bind, err := s.files.UseUploaded(ctx, submitter, convID, kind, fileID, d)
	if err == nil && !bind {
		return false, s.reuseFile(ctx, submitter)
	}
	return bind, mismatch(err)
}

// offlineBind 在事务 q 里把 submitter 上传的文件放进消息 x，名称改成签名里的，返回消息里要写的文件 ID。
func (s *Service) offlineBind(ctx context.Context, q *db.Queries, submitter int64, x Message, d protocol.OfflineFileDesc, fileID int64, bind bool,
	now time.Time) (int64, error) {
	id, err := s.files.Attach(ctx, q, submitter, x.ConvID, x.ID[:], fileID, bind, now)
	if err != nil {
		return 0, mismatch(err)
	}
	return id, s.files.Rename(ctx, q, id, x.ID[:], d.Name)
}

// mismatch 把文件模块的业务错误（没有这个文件、无权使用、类型不允许、不是图片）都转成 file_mismatch。
func mismatch(err error) error {
	var e *Error
	if errors.As(moduleErr(err), &e) {
		return rejected(protocol.OfflineRejectFileMismatch)
	}
	return err
}

// offlineAttach 给已入库、还缺文件的降级消息补上 submitter 上传的文件，返回有没有补上；文件不对时不算错误。
func (s *Service) offlineAttach(ctx context.Context, old Message, submitter, fileID int64) (bool, error) {
	if fileID == 0 || s.files == nil || old.Origin != protocol.MsgOriginP2P || !hasFile(old.Kind) || fileIDOf(old) != 0 {
		return false, nil
	}
	if me, err := s.store.Member(ctx, old.ConvID, submitter); errors.Is(err, ErrNotFound) || err == nil && me.Status != protocol.ConvStatusActive {
		return false, nil
	} else if err != nil {
		return false, err
	}
	// 按入库时存下的原始字节串核对，不信这次提交的。
	src, err := s.store.q.GetMessageP2P(ctx, old.ID[:])
	if err != nil {
		return false, err
	}
	var m protocol.OfflineSignedMessage
	var b offlineFileBody
	if err := json.Unmarshal(src.Raw, &m); err != nil {
		return false, err
	}
	if err := json.Unmarshal(m.Content, &b); err != nil {
		return false, err
	}
	var why rejected
	bind, err := s.offlineUse(ctx, submitter, old.ConvID, old.Kind, b.File, fileID)
	if errors.As(err, &why) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	done := false
	err = s.store.inTx(ctx, func(q *db.Queries) error {
		r, err := q.LockMessage(ctx, old.ID[:])
		if err != nil {
			return err
		}
		x := messageFromDB(db.Message(r))
		if x.RecalledAt != nil || fileIDOf(x) != 0 { // 别人先补上了
			return nil
		}
		id, err := s.offlineBind(ctx, q, submitter, x, b.File, fileID, bind, s.now().UTC())
		if err != nil {
			return err
		}
		if x.Content, err = mapFiles(x.Kind, x.Content, false, func(_ string, ref *protocol.FileRef) error { ref.ID = id; return nil }); err != nil {
			return err
		}
		if err := q.SetMessageContent(ctx, db.SetMessageContentParams{Content: x.Content, ContentText: x.ContentText, ConvID: x.ConvID, Seq: x.Seq}); err != nil {
			return err
		}
		done = true
		return s.store.changed(ctx, q, x)
	})
	if errors.As(err, &why) {
		return false, nil
	}
	return done && err == nil, err
}

// fileIDOf 是图片、文件消息里的文件 ID。
func fileIDOf(m Message) int64 {
	var c struct {
		File protocol.FileRef `json:"file"`
	}
	_ = json.Unmarshal(m.Content, &c)
	return c.File.ID
}
