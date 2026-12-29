package org

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// 头像（docs/api/http/org.md「PUT /api/v1/org/me/avatar」「DELETE …」「GET /api/v1/org/users/{user_id}/avatar」）：
// 图片由文件模块加密存成用途为 avatar 的文件记录，users 表记文件和版本，换头像取新的组织变更序号并推 org_changed。

const (
	avatarMaxBytes = 512 << 10
	avatarMinSide  = 64
	avatarMaxSide  = 512
)

// Avatars 存取头像图片，由「文件与截图 · 文件上传、加密存储与下载」的文件模块提供。
type Avatars interface {
	// SaveAvatar 把图片加密存成本人的、用途为 avatar 的文件记录，返回文件 ID。
	SaveAvatar(ctx context.Context, userID int64, mime string, data []byte) (int64, error)
	// OpenAvatar 读出头像文件的内容和类型；记录不在时返回 fs.ErrNotExist。
	OpenAvatar(ctx context.Context, fileID int64) ([]byte, string, error)
	// DropAvatar 删除换下来的头像文件记录。
	DropAvatar(ctx context.Context, fileID int64) error
}

// 频率限制，都按用户计数；上传和删除共用一个计数。
var (
	limitAvatarRead  = ratelimit.PerMinute("org.avatar", 300)
	limitAvatarWrite = ratelimit.PerHour("org.avatar_write", 10)
)

func payloadTooLarge() *Error {
	return &Error{Status: http.StatusRequestEntityTooLarge, Body: protocol.Error{Code: protocol.CodePayloadTooLarge, Msg: "头像不能超过 512 KB"}}
}

// PutAvatar 校验图片（PNG 或 JPEG、边长 64–512 像素的正方形）后换上本人的头像，返回新的头像版本。
func (s *Service) PutAvatar(ctx context.Context, userID int64, mime string, data []byte) (*protocol.OrgAvatarResponse, error) {
	var cfg image.Config
	var err error
	switch mime {
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	default:
		return nil, invalidRequest(map[string]string{"content_type": "invalid"})
	}
	switch {
	case len(data) > avatarMaxBytes:
		return nil, payloadTooLarge()
	case err != nil:
		return nil, invalidRequest(map[string]string{"body": "invalid_image"})
	case cfg.Width != cfg.Height:
		return nil, invalidRequest(map[string]string{"body": "not_square"})
	case cfg.Width < avatarMinSide || cfg.Width > avatarMaxSide:
		return nil, invalidRequest(map[string]string{"body": "size_out_of_range"})
	}
	if mime == "image/jpeg" {
		data = mainImage(data)
	}
	fileID, err := s.avatars.SaveAvatar(ctx, userID, mime, data)
	if err != nil {
		return nil, err
	}
	ver, old, err := s.store.SetAvatar(ctx, userID, fileID, s.now().UTC())
	if err != nil {
		return nil, errors.Join(s.avatarErr(userID, err), s.avatars.DropAvatar(ctx, fileID))
	}
	s.dropAvatar(ctx, old)
	s.notifier.OrgChanged(ctx)
	return &protocol.OrgAvatarResponse{AvatarVer: ver}, nil
}

// mainImage 返回只剩主图的 JPEG：附加的图（例如 HDR 增益图）在文件里什么位置，写在 APP2 段开头的 MPF 标记后面，
// 把标记的第一个字节改成 0，显示的一方就不认了。长度不变，不重新编码，拍摄方向等信息都在。
func mainImage(data []byte) []byte {
	mark := []byte("MPF\x00")
	out := bytes.Clone(data)
	for i := 0; ; i++ {
		n := bytes.Index(out[i:], mark)
		if n < 0 {
			return out
		}
		// 标记前面是 ff e2 和两个字节的段长。别处碰巧一样的不能动
		if i += n; i >= 4 && out[i-4] == 0xff && out[i-3] == 0xe2 {
			out[i] = 0
		}
	}
}

// DeleteAvatar 删除本人的头像，恢复姓氏首字头像；本来就没有的不推送。
func (s *Service) DeleteAvatar(ctx context.Context, userID int64) (*protocol.OrgAvatarResponse, error) {
	_, old, err := s.store.SetAvatar(ctx, userID, 0, s.now().UTC())
	if err != nil {
		return nil, s.avatarErr(userID, err)
	}
	if old != 0 {
		s.dropAvatar(ctx, old)
		s.notifier.OrgChanged(ctx)
	}
	return &protocol.OrgAvatarResponse{}, nil
}

func (s *Service) avatarErr(userID int64, err error) error {
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("改头像时没有已登录的用户 %d", userID)
	}
	return err
}

// dropAvatar 删除换下来的头像文件记录；失败只记日志（头像已经换好，留下的记录不再被引用）。
func (s *Service) dropAvatar(ctx context.Context, fileID int64) {
	if fileID == 0 {
		return
	}
	if err := s.avatars.DropAvatar(ctx, fileID); err != nil {
		s.log.WarnContext(ctx, "drop old avatar failed", "file_id", fileID, "err", err)
	}
}

// Avatar 是 GET /api/v1/org/users/{user_id}/avatar：对方可见或同在某个会话里、账号没停用、有头像时返回图片和类型，
// 否则 not_found（客户端显示姓氏首字）。
func (s *Service) Avatar(ctx context.Context, viewerID, userID int64) ([]byte, string, error) {
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return nil, "", err
	}
	target, ok := v.s.User(userID)
	if !ok || target.Disabled || target.AvatarFile == 0 {
		return nil, "", notFound("没有头像")
	}
	if !v.CanSee(userID) {
		if shares, err := s.convs.SharesConv(ctx, viewerID, userID); err != nil || !shares {
			return nil, "", errors.Join(err, notFound("没有头像"))
		}
	}
	data, mime, err := s.avatars.OpenAvatar(ctx, target.AvatarFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", notFound("没有头像")
	}
	return data, mime, err
}

func (h *Handler) registerAvatar(g *gin.RouterGroup, byUser func(*gin.Context) string) {
	write := h.rl.By(limitAvatarWrite, byUser)
	g.GET("/users/:user_id/avatar", h.rl.By(limitAvatarRead, byUser), h.avatar)
	g.PUT("/me/avatar", httpapi.BodyWithin(httpapi.UploadTimeout), write, h.putAvatar)
	g.DELETE("/me/avatar", write, func(c *gin.Context) {
		resp, err := h.svc.DeleteAvatar(c.Request.Context(), h.userID(c))
		h.reply(c, resp, err)
	})
}

func (h *Handler) putAvatar(c *gin.Context) {
	if c.Request.ContentLength > avatarMaxBytes { // 不读请求体
		h.fail(c, payloadTooLarge())
		return
	}
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, avatarMaxBytes+1))
	if err != nil {
		h.fail(c, invalidRequest(map[string]string{"body": "unreadable"}))
		return
	}
	resp, err := h.svc.PutAvatar(c.Request.Context(), h.userID(c), c.ContentType(), data)
	h.reply(c, resp, err)
}

func (h *Handler) avatar(c *gin.Context) {
	id, ok := pathID(c, "user_id")
	if !ok {
		h.fail(c, notFound("没有头像"))
		return
	}
	data, mime, err := h.svc.Avatar(c.Request.Context(), h.userID(c), id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, mime, data)
}
