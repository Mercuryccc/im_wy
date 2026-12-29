package im

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
)

// Files 是消息里的文件，由文件模块（server/internal/file）实现，见 docs/api/http/files.md「在消息里使用文件」。
type Files interface {
	// Use 校验 userID 能在会话 convID 的 kind 消息里使用文件 id，返回补全的引用和能否直接绑定。
	Use(ctx context.Context, userID, convID int64, kind string, id int64) (file.Used, error)
	// Attach 在写消息的事务 q 里把文件放进消息：能绑定的绑定，否则为会话新建文件记录；返回消息里要写的文件 ID。
	Attach(ctx context.Context, q *db.Queries, userID, convID int64, msgID []byte, id int64, bind bool, now time.Time) (int64, error)
	// UseUploaded 校验文件 id 是 userID 为会话 convID 上传的聊天文件，和文件描述一致，能以描述里的文件名用在 kind 消息里；返回能否直接绑定。
	UseUploaded(ctx context.Context, userID, convID int64, kind string, id int64, d protocol.OfflineFileDesc) (bool, error)
	// Rename 在写消息的事务 q 里改消息 msgID 的文件 id 的名称和类型。
	Rename(ctx context.Context, q *db.Queries, id int64, msgID []byte, name string) error
}

// prepareFunc 在写消息的事务里、分配序号之后、写入之前调用，可以改写 m.Content。
type prepareFunc func(ctx context.Context, q *db.Queries, m *Message) error

// moduleErr 把别的模块的业务错误原样转成 im 的错误。
func moduleErr(err error) error {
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
	used, err := s.files.Use(ctx, me.UserID, conv.ID, req.Kind, in.File.ID)
	if err != nil {
		return nil, "", nil, moduleErr(err)
	}
	if !used.Bind && req.Kind != protocol.MsgKindSticker { // 表情没有正文
		if err := s.reuseFile(ctx, me.UserID); err != nil {
			return nil, "", nil, err
		}
	}
	ref := used.Ref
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
		c := &protocol.StickerContent{File: ref, Width: used.Width, Height: used.Height} // 打开会话就按原图显示，宽高不用发送端填的
		v, at, text = c, &c.File, ""
	}
	content, err := json.Marshal(v)
	prepare := func(ctx context.Context, q *db.Queries, m *Message) error {
		id, err := s.files.Attach(ctx, q, me.UserID, conv.ID, m.ID[:], ref.ID, used.Bind, m.CreatedAt)
		if err != nil {
			return moduleErr(err)
		}
		at.ID = id
		m.Content, err = json.Marshal(v)
		return err
	}
	return content, text, prepare, err
}

// limitFiles 给 userID 算上 n 个要新建文件记录的文件、图片，见 limitForwardFiles。
func (s *Service) limitFiles(ctx context.Context, userID int64, n int, msg string) error {
	return s.rateLimitN(ctx, "conv.forward_files", strconv.FormatInt(userID, 10), limitForwardFiles, n, msg)
}

// reuseFile 在消息里用已经发过的文件、不是刚上传的那一次时调用：和转发一样要新建一条文件记录、写一次搜索索引，合用一份限额。
func (s *Service) reuseFile(ctx context.Context, userID int64) error {
	return s.limitFiles(ctx, userID, 1, "发送的文件太多，请稍后再试")
}

// hasFile 报告 kind 消息的内容本身就是文件（链接的配图、聊天记录条目里的文件不算，见 mapFiles）。
func hasFile(kind string) bool {
	return kind == protocol.MsgKindImage || kind == protocol.MsgKindFile || kind == protocol.MsgKindSticker
}

// mapFiles 解开 kind 消息的内容，对其中每个文件引用调用 fn（chat_record 是各条目里的，链接的配图按图片），再编回去；
// dropQuote 时顺便去掉图片、文件的引用回复（转发）。没有文件的类型原样返回。
func mapFiles(kind string, content json.RawMessage, dropQuote bool, fn func(kind string, ref *protocol.FileRef) error) (
	json.RawMessage, error) {
	var v any
	var ref *protocol.FileRef
	switch kind {
	case protocol.MsgKindImage:
		c := &protocol.ImageContent{}
		v, ref = c, &c.File
	case protocol.MsgKindFile:
		c := &protocol.FileContent{}
		v, ref = c, &c.File
	case protocol.MsgKindSticker:
		c := &protocol.StickerContent{}
		v, ref = c, &c.File
	case protocol.MsgKindLink:
		var c protocol.LinkContent
		if err := json.Unmarshal(content, &c); err != nil || c.Image == nil {
			return content, err
		}
		if err := fn(protocol.MsgKindImage, c.Image); err != nil {
			return nil, err
		}
		return json.Marshal(c)
	case protocol.MsgKindChatRecord:
		var rc protocol.ChatRecordContent
		if err := json.Unmarshal(content, &rc); err != nil {
			return nil, err
		}
		for i, it := range rc.Items {
			if it.Kind != protocol.MsgKindChatRecord { // 嵌套的只有标题
				c, err := mapFiles(it.Kind, it.Content, false, fn)
				if err != nil {
					return nil, err
				}
				rc.Items[i].Content = c
			}
		}
		return json.Marshal(rc)
	default:
		return content, nil
	}
	if err := json.Unmarshal(content, v); err != nil {
		return nil, err
	}
	if dropQuote {
		switch c := v.(type) {
		case *protocol.ImageContent:
			c.Quote = nil
		case *protocol.FileContent:
			c.Quote = nil
		}
	}
	if err := fn(kind, ref); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// forwardFilesOK 报告转发人能否使用消息里的全部文件（files.md「访问权限」）：没接文件模块、
// 文件还没补传（id 为 0）、无权访问或已过期的，这条消息都不能转发。
func (s *Service) forwardFilesOK(ctx context.Context, userID, convID int64, m Message) (bool, error) {
	ok := true
	_, err := mapFiles(m.Kind, m.Content, false, func(kind string, ref *protocol.FileRef) error {
		if s.files == nil || ref.ID <= 0 {
			ok = false
			return nil
		}
		_, err := s.files.Use(ctx, userID, convID, kind, ref.ID)
		var fe interface{ ProtocolError() protocol.Error }
		if errors.As(err, &fe) { // 业务错误：不能用
			ok = false
			return nil
		}
		return err
	})
	return ok, err
}

// copyFiles 是转发写入目标会话时的 prepare：为目标会话复制内容里的每个文件（同一 blob），写回新记录的 ID。
func (s *Service) copyFiles(userID int64) prepareFunc {
	return func(ctx context.Context, q *db.Queries, m *Message) error {
		c, err := mapFiles(m.Kind, m.Content, false, func(_ string, ref *protocol.FileRef) error {
			id, err := s.files.Attach(ctx, q, userID, m.ConvID, m.ID[:], ref.ID, false, m.CreatedAt)
			ref.ID = id
			return moduleErr(err)
		})
		if err == nil {
			m.Content = c
		}
		return err
	}
}
