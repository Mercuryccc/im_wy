package file

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

func errUnavailable(reason string) error {
	return fail(http.StatusConflict, protocol.CodeFilePreviewUnavailable, "暂不支持预览，请下载查看", map[string]any{"reason": reason})
}

// Preview 是预览状态（files.md「GET /api/v1/files/{file_id}/preview」）。
func (s *Service) Preview(ctx context.Context, userID, fileID int64) (*protocol.FilePreview, error) {
	f, err := s.access(ctx, userID, fileID)
	if err != nil {
		return nil, err
	}
	p := previewOf(f)
	return &p, nil
}

// thumbBlob 是文件的缩略图（files.md「GET /api/v1/files/{file_id}/thumbnail」），随 blob 共享。
func (s *Service) thumbBlob(ctx context.Context, f db.GetFileRow) (blobRef, error) {
	switch {
	case f.ThumbStatus == protocol.FileThumbPending:
		return blobRef{}, fail(http.StatusConflict, protocol.CodeFilePreviewNotReady, "缩略图还在生成",
			map[string]any{"status": protocol.FileThumbPending})
	case f.ThumbStatus == protocol.FileThumbFailed || (f.ThumbStatus == protocol.FileThumbReady && !f.ThumbBlobID.Valid):
		return blobRef{}, errUnavailable(protocol.FilePreviewReasonConvertFailed)
	case f.ThumbStatus != protocol.FileThumbReady:
		return blobRef{}, errUnavailable(protocol.FilePreviewReasonTypeUnsupported)
	}
	b, err := s.q.GetBlob(ctx, []byte(f.ThumbBlobID.String))
	if err != nil {
		return blobRef{}, err
	}
	return blobRef{id: BlobID(b.ID), wrapped: b.DekWrapped, size: b.Size, etag: `"` + hex.EncodeToString(b.ID) + `"`}, nil
}

func (h *Handler) preview(c *gin.Context) {
	if id, ok := h.fileID(c); ok {
		p, err := h.svc.Preview(c.Request.Context(), h.userID(c), id)
		h.reply(c, http.StatusOK, p, err)
	}
}

func (h *Handler) thumbnail(c *gin.Context) {
	id, ok := h.fileID(c)
	if !ok {
		return
	}
	f, err := h.svc.access(c.Request.Context(), h.userID(c), id)
	var b blobRef
	if err == nil {
		b, err = h.svc.thumbBlob(c.Request.Context(), f)
	}
	if err != nil {
		h.fail(c, err)
		return
	}
	h.serve(c, f.Name, b, "image/jpeg", func() {}) // 缩略图不记操作日志
}

// textBlob 是文本文件的预览内容：前 1 MB 转成 UTF-8。ETag 在原文件的后面加 -text，和下载原文件的区分开。
func (s *Service) textBlob(f db.GetFileRow) (blobRef, error) {
	b := mainBlob(f)
	raw, err := s.readBlob(b.id, b.wrapped, b.size, textMax)
	if err != nil {
		return blobRef{}, err
	}
	b.data = decodeText(raw, f.Size > textMax)
	b.size, b.etag = int64(len(b.data)), strings.TrimSuffix(b.etag, `"`)+`-text"`
	return b, nil
}

// previewContent 是预览内容（files.md「GET /api/v1/files/{file_id}/preview/content」）：图片、PDF 返回原文件，
// 文本返回转成 UTF-8 的前 1 MB；写操作日志 file.preview。
func (h *Handler) previewContent(c *gin.Context) {
	id, ok := h.fileID(c)
	if !ok {
		return
	}
	userID, deviceID := h.caller(c)
	f, err := h.svc.access(c.Request.Context(), userID, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	p := previewOf(f)
	if p.Status != protocol.FilePreviewStatusReady {
		h.fail(c, errUnavailable(p.Reason))
		return
	}
	b := mainBlob(f)
	if p.Kind == protocol.FilePreviewKindText {
		if b, err = h.svc.textBlob(f); err != nil {
			h.fail(c, err)
			return
		}
	}
	h.serve(c, f.Name, b, p.ContentType, func() {
		h.svc.audit(c.Request.Context(), auditPreview, userID, deviceID, c.ClientIP(), f, false)
	})
}
