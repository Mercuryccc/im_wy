package open

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// 应用上传文件，和在消息里引用它们（docs/api/open.md「POST /open/v1/files」）。

// Files 是应用上传的文件，由 file.Service 实现。
type Files interface {
	Receive(ctx context.Context, r io.Reader) (*file.Received, error)
	SaveApp(ctx context.Context, appID int64, name string, rec *file.Received) (protocol.FileRef, error)
	Drop(ctx context.Context, rec *file.Received)
	UseApp(ctx context.Context, appID, id int64, image bool, field string) (file.AppFile, error)
	AttachApp(ctx context.Context, q *db.Queries, appID, convID int64, msgID []byte, id int64) (int64, error)
}

// uploadFile 边收边加密存盘。不用 FormFile：它把大文件的明文写进系统的临时目录。
func (s *Service) uploadFile(x *call) (int, any, error) {
	httpapi.BodyWithin(httpapi.UploadTimeout)(x.Context)
	bad := func(field, reason string) error { return invalidFields(map[string]string{field: reason}) }
	x.Request.Body = http.MaxBytesReader(x.Writer, x.Request.Body, file.AppMaxFile+1<<20)
	form, err := x.Request.MultipartReader()
	if err != nil {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求体要用 multipart/form-data", nil)
	}
	var rec *file.Received
	defer func() {
		if rec != nil {
			s.Files.Drop(x.ctx, rec)
		}
	}()
	var name, filename string
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return 0, nil, bad("file", "unreadable")
		}
		switch part.FormName() {
		case "file":
			if rec != nil {
				return 0, nil, bad("file", "too_many")
			}
			filename = part.FileName()
			if rec, err = s.Files.Receive(x.ctx, part); err != nil {
				return 0, nil, err
			}
		case "name":
			raw, err := io.ReadAll(io.LimitReader(part, 4<<10)) // 比 255 个字符长得多，超长的由 SaveApp 报错
			if err != nil {
				return 0, nil, bad("name", "unreadable")
			}
			name = string(raw)
		}
	}
	if rec == nil {
		return 0, nil, bad("file", "required")
	}
	if name == "" {
		name = filename
	}
	got := rec
	rec = nil // 从这里起由 SaveApp 负责丢掉
	ref, err := s.Files.SaveApp(x.ctx, x.app.ID, name, got)
	if err != nil {
		return 0, nil, err
	}
	x.target, x.label, x.detail["size"] = fmt.Sprintf("file:%d", ref.ID), ref.Name, ref.Size
	x.summary += " · " + ref.Name
	return http.StatusCreated, protocol.OpenFileUploadResponse{FileID: ref.ID, Name: ref.Name, Size: ref.Size, Mime: ref.Mime}, nil
}

// fillFile 补全内容里引用的文件（名称、大小、类型，图片没写宽高时补上），并安排写消息时为目标会话新建文件记录。内容里没有文件时什么也不做。
func (s *Service) fillFile(x *call, content any, am *im.AppMessage) error {
	var ref *protocol.FileRef
	field, image := "content.file.id", true
	switch c := content.(type) {
	case *protocol.ImageContent:
		ref = &c.File
	case *protocol.FileContent:
		ref, image = &c.File, false
	case *protocol.LinkContent:
		ref, field = c.Image, "content.image.id"
	}
	if ref == nil {
		return nil
	}
	f, err := s.Files.UseApp(x.ctx, x.app.ID, ref.ID, image, field)
	if err != nil {
		return err
	}
	if *ref = f.Ref; am.Kind != protocol.MsgKindLink {
		am.Text = f.Ref.Name
	}
	if c, ok := content.(*protocol.ImageContent); ok && (c.Width <= 0 || c.Height <= 0) {
		c.Width, c.Height = f.Width, f.Height
	}
	am.Prepare = func(ctx context.Context, q *db.Queries, m *im.Message) error {
		id, err := s.Files.AttachApp(ctx, q, x.app.ID, m.ConvID, m.ID[:], f.Ref.ID)
		if err != nil {
			return err
		}
		ref.ID = id
		m.Content, err = json.Marshal(content)
		return err
	}
	return nil
}
