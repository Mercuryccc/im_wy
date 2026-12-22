package im

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// Files 是消息里的文件，由文件模块（server/internal/file）实现，见 docs/api/http/files.md「在消息里使用文件」。
type Files interface {
	// Use 校验 userID 能在会话 convID 的 kind 消息里使用文件 id，返回补全的引用和能否直接绑定。
	Use(ctx context.Context, userID, convID int64, kind string, id int64) (protocol.FileRef, bool, error)
	// Attach 在写消息的事务 q 里把文件放进消息：能绑定的绑定，否则为会话新建文件记录；返回消息里要写的文件 ID。
	Attach(ctx context.Context, q *db.Queries, userID, convID int64, msgID []byte, id int64, bind bool, now time.Time) (int64, error)
}

// prepareFunc 在写消息的事务里、分配序号之后、写入之前调用，可以改写 m.Content。
type prepareFunc func(ctx context.Context, q *db.Queries, m *Message) error

// fileErr 把文件模块的业务错误原样转成 im 的错误。
func fileErr(err error) error {
	var fe interface {
		HTTPStatus() int
		ProtocolError() protocol.Error
	}
	if errors.As(err, &fe) {
		return &Error{Status: fe.HTTPStatus(), Body: fe.ProtocolError()}
	}
	return err
}

// fileContent 校验并补全 image、file、sticker 的内容（docs/api/messages.md），返回存库的内容、检索文本（文件名；表情没有），
// 以及写消息时在同一事务里绑定文件或为本会话新建文件记录、写回文件 ID 的 prepare。
func (s *Service) fileContent(ctx context.Context, conv Conv, me Member, req protocol.MsgSendRequest) (
	json.RawMessage, string, prepareFunc, error) {
	var in struct {
		File   *protocol.FileRef  `json:"file"`
		Width  int                `json:"width"`
		Height int                `json:"height"`
		Quote  *protocol.MsgQuote `json:"quote"`
	}
	if len(req.Content) == 0 || json.Unmarshal(req.Content, &in) != nil {
		return nil, "", nil, invalid("content", "invalid")
	}
	fields := map[string]string{}
	if in.File == nil || in.File.ID <= 0 {
		fields["content.file.id"] = "required"
	}
	if req.Kind != protocol.MsgKindFile && in.Width <= 0 {
		fields["content.width"] = "required"
	}
	if req.Kind != protocol.MsgKindFile && in.Height <= 0 {
		fields["content.height"] = "required"
	}
	if req.Kind == protocol.MsgKindSticker && in.Quote != nil {
		fields["content.quote"] = "not_allowed"
	}
	if len(fields) > 0 {
		return nil, "", nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
	}
	var quote *protocol.MsgQuote
	if in.Quote != nil {
		q, err := s.quote(ctx, conv.ID, me, in.Quote.MsgID)
		if err != nil {
			return nil, "", nil, err
		}
		quote = q
	}
	if s.files == nil {
		return nil, "", nil, fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在或你无权使用", nil)
	}
	ref, bind, err := s.files.Use(ctx, me.UserID, conv.ID, req.Kind, in.File.ID)
	if err != nil {
		return nil, "", nil, fileErr(err)
	}
	var v any
	var at *protocol.FileRef // v 里的文件引用，写库前改成入库用的 ID
	text := ref.Name
	switch req.Kind {
	case protocol.MsgKindImage:
		c := &protocol.ImageContent{File: ref, Width: in.Width, Height: in.Height, Quote: quote}
		v, at = c, &c.File
	case protocol.MsgKindFile:
		c := &protocol.FileContent{File: ref, Quote: quote}
		v, at = c, &c.File
	default:
		c := &protocol.StickerContent{File: ref, Width: in.Width, Height: in.Height}
		v, at, text = c, &c.File, ""
	}
	content, err := json.Marshal(v)
	prepare := func(ctx context.Context, q *db.Queries, m *Message) error {
		id, err := s.files.Attach(ctx, q, me.UserID, conv.ID, m.ID[:], ref.ID, bind, m.CreatedAt)
		if err != nil {
			return err
		}
		at.ID = id
		m.Content, err = json.Marshal(v)
		return err
	}
	return content, text, prepare, err
}
