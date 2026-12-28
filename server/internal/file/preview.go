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
	p := s.previewOf(f)
	return &p, s.ensureOffice(ctx, userID, f, p)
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
	return derivedBlob(b), nil
}

// derivedBlob 是缩略图、转换出来的 PDF 这类派生 blob，ETag 是它的 ID。
func derivedBlob(b db.GetBlobRow) blobRef {
	return blobRef{id: BlobID(b.ID), wrapped: b.DekWrapped, size: b.Size, etag: `"` + hex.EncodeToString(b.ID) + `"`}
}

// previewBlob 是 userID 要看的预览内容和类型；还在转换的回 preview_not_ready，不能预览的回 preview_unavailable。
func (s *Service) previewBlob(ctx context.Context, userID int64, f db.GetFileRow) (blobRef, string, error) {
	p := s.previewOf(f)
	if err := s.ensureOffice(ctx, userID, f, p); err != nil {
		return blobRef{}, "", err
	}
	switch {
	case waiting(p.Status):
		return blobRef{}, "", fail(http.StatusConflict, protocol.CodeFilePreviewNotReady, "预览还在生成",
			map[string]any{"status": p.Status})
	case p.Status != protocol.FilePreviewStatusReady:
		return blobRef{}, "", errUnavailable(p.Reason)
	case p.Kind == protocol.FilePreviewKindText:
		b, err := s.textBlob(f)
		return b, p.ContentType, err
	case p.Kind == protocol.FilePreviewKindOffice:
		b, err := s.q.GetBlob(ctx, []byte(f.PreviewBlobID.String))
		if err != nil {
			return blobRef{}, "", err
		}
		return derivedBlob(b), p.ContentType, nil
	}
	return mainBlob(f), p.ContentType, nil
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
// Office 返回转换出来的 PDF，文本返回转成 UTF-8 的前 1 MB；写操作日志 file.preview。
func (h *Handler) previewContent(c *gin.Context) {
	id, ok := h.fileID(c)
	if !ok {
		return
	}
	userID, deviceID := h.caller(c)
	f, err := h.svc.access(c.Request.Context(), userID, id)
	var b blobRef
	var contentType string
	if err == nil {
		b, contentType, err = h.svc.previewBlob(c.Request.Context(), userID, f)
	}
	if err != nil {
		h.fail(c, err)
		return
	}
	h.serve(c, f.Name, b, contentType, func() {
		h.svc.audit(c.Request.Context(), auditPreview, userID, deviceID, c.ClientIP(), f, false)
	})
}
