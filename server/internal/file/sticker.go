package file

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif" // 注册解码器，读表情图片的宽高
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

// 收藏表情（docs/api/http/stickers.md）：每人一个列表，只有本人能看到和修改，改完推 stickers_changed。

// Pusher 推给用户的全部在线终端，由网关实现。
type Pusher interface {
	Push(userIDs []int64, t string, d any, except *gateway.Conn) int
}

func (s *Service) stickersChanged(userID int64) {
	if s.pusher != nil {
		s.pusher.Push([]int64{userID}, protocol.FrameEventPush, protocol.StickersChangedEvent{Kind: protocol.EventStickersChanged}, nil)
	}
}

func stickerView(r db.ListStickersRow) protocol.Sticker {
	return protocol.Sticker{ID: r.ID, File: protocol.FileRef{ID: r.FileID, Name: r.Name, Size: r.Size, Mime: r.Mime},
		Width: int(r.Width), Height: int(r.Height), CreatedAt: r.CreatedAt.UTC()}
}

// Stickers 是本人的全部收藏表情，按排好的顺序（新加的在最前）。
func (s *Service) Stickers(ctx context.Context, userID int64) (*protocol.StickerListResponse, error) {
	rows, err := s.q.ListStickers(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &protocol.StickerListResponse{Items: make([]protocol.Sticker, len(rows))}
	for i, r := range rows {
		out.Items[i] = stickerView(r)
	}
	return out, nil
}

// AddSticker 把文件 fileID 加进本人的收藏表情；内容相同的已在列表里时返回已有的那个，created 为 false。
// 依次检查：file_id → 本人能访问 → 格式（扩展名）→ 大小 → 读得出宽高 → 已在列表里 → 数量上限。
func (s *Service) AddSticker(ctx context.Context, userID, fileID int64) (_ *protocol.Sticker, created bool, err error) {
	if fileID <= 0 {
		return nil, false, invalid("file_id", "required")
	}
	f, err := s.access(ctx, userID, fileID)
	var e *Error
	if errors.As(err, &e) {
		return nil, false, fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在，或你无权下载", nil)
	} else if err != nil {
		return nil, false, err
	}
	if !stickerExt(Ext(f.Name)) {
		return nil, false, invalid("file_id", "not_image")
	}
	if f.Size > protocol.StickerMaxBytes {
		return nil, false, fail(http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge, "表情图片不能超过 1 MB",
			map[string]any{"max_size": protocol.StickerMaxBytes})
	}
	w, h, err := s.stickerSize(f, "file_id")
	if err != nil {
		return nil, false, err
	}
	var id int64
	err = s.inTx(ctx, func(q *db.Queries) error {
		list, err := q.LockStickers(ctx, userID)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(list, func(r db.LockStickersRow) bool { return bytes.Equal(r.BlobID, f.BlobID) }); i >= 0 {
			id = list[i].ID // 内容相同的已在列表里：返回已有的，不改顺序
			return nil
		}
		if len(list) >= protocol.StickerMaxCount {
			return fail(http.StatusConflict, protocol.CodeStickerFull, "收藏的表情已达上限，请先删除一些",
				map[string]any{"max_count": protocol.StickerMaxCount})
		}
		now := s.now().UTC().Truncate(time.Millisecond)
		file := f.ID
		if f.Purpose != protocol.FilePurposeSticker { // 从消息添加：为本人新建一条用途为 sticker 的文件记录，内容不重复存储
			if file, err = q.InsertFile(ctx, db.InsertFileParams{BlobID: f.BlobID, Name: f.Name, Mime: f.Mime,
				UploaderKind: protocol.SenderUser, UploaderID: userID, Purpose: protocol.FilePurposeSticker, CreatedAt: now}); err != nil {
				return err
			}
		}
		if err := q.MarkFileUsed(ctx, db.MarkFileUsedParams{BoundAt: sql.NullTime{Time: now, Valid: true}, ID: file}); err != nil {
			return err
		}
		pos := int64(0)
		if len(list) > 0 { // 按 position 排好的，第一个最小
			pos = list[0].Position - 1
		}
		created = true
		id, err = q.InsertSticker(ctx, db.InsertStickerParams{UserID: userID, FileID: file, BlobID: f.BlobID,
			Width: int32(w), Height: int32(h), Position: pos, CreatedAt: now}) //nolint:gosec // 宽高不超过 1 MB 图片的范围
		return err
	})
	if err != nil {
		return nil, false, err
	}
	if created {
		s.stickersChanged(userID)
	}
	list, err := s.Stickers(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	if i := slices.IndexFunc(list.Items, func(st protocol.Sticker) bool { return st.ID == id }); i >= 0 {
		return &list.Items[i], created, nil
	}
	return nil, false, errors.New("file: 刚加入的收藏表情不见了") // 同时被另一个终端删了
}

// stickerSize 读出表情图片的宽高，读不出来、太大时返回错误，field 是请求里的字段名。
func (s *Service) stickerSize(f db.GetFileRow, field string) (w, h int, err error) {
	w, h, err = s.imageSize(f)
	var e *Error
	switch {
	case errors.As(err, &e):
		return 0, 0, invalid(field, "not_image")
	case err == nil && max(w, h) > protocol.StickerMaxEdge:
		return 0, 0, invalid(field, "too_large_dimensions")
	}
	return w, h, err
}

// imageSize 从图片开头的 1 MB 里读出宽高，JPEG 按 EXIF 方向转正（和缩略图、显示的方向一致）；读不出来时按格式不对处理。
func (s *Service) imageSize(f db.GetFileRow) (int, int, error) {
	r, err := s.disk.OpenBlob(BlobID(f.BlobID), f.DekWrapped, f.Size)
	if err != nil {
		return 0, 0, err
	}
	var buf bytes.Buffer
	_, err = r.Copy(&buf, 0, min(f.Size, SegmentSize))
	if err = errors.Join(err, r.Close()); err != nil {
		return 0, 0, err
	}
	if w, h, ok := webpSize(buf.Bytes()); ok {
		return w, h, nil
	}
	if bytes.HasPrefix(buf.Bytes(), []byte("GIF8")) {
		w, h, ok := gifSize(buf.Bytes())
		if !ok {
			return 0, 0, invalid("file_id", "not_image")
		}
		return w, h, nil
	}
	turned := orientation(buf.Bytes()) >= 5
	cfg, _, err := image.DecodeConfig(&buf)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, invalid("file_id", "not_image")
	}
	if turned {
		return cfg.Height, cfg.Width, nil
	}
	return cfg.Width, cfg.Height, nil
}

// gifLoops 是写循环次数的扩展。浏览器把名称后面的第一段一律当成次数跳过，长度为 0 也不算扩展结束。
var gifLoops = []string{"NETSCAPE2.0", "ANIMEXTS1.0"}

// gifSize 读 GIF 的宽高：第一帧伸到画布外面时浏览器会把画布撑大，标准库只给画布的大小，所以取两者里大的。
// 块和块之间多出来的字节跳过，和浏览器一样。没有图像时返回 false。
func gifSize(b []byte) (w, h int, ok bool) {
	if len(b) < 13 {
		return 0, 0, false
	}
	at := func(i int) int { return int(binary.LittleEndian.Uint16(b[i:])) }
	w, h = at(6), at(8)
	i := 13
	if b[10]&0x80 != 0 { // 全局颜色表
		i += 3 << (b[10]&7 + 1)
	}
	for i < len(b) {
		switch b[i] {
		case 0x21: // 扩展：标签，然后是各段“长度加内容”，长度为 0 时结束
			if i += 2; i+12 < len(b) && b[i-1] == 0xFF && b[i] == 11 && slices.Contains(gifLoops, string(b[i+1:i+12])) {
				i += 12
				i += int(b[i]) + 1
			}
			for ; i < len(b) && b[i] != 0; i += int(b[i]) + 1 {
			}
		case 0x2C: // 图像：左、上、宽、高
			if i+9 > len(b) {
				return 0, 0, false
			}
			w, h = max(w, at(i+1)+at(i+5)), max(h, at(i+3)+at(i+7))
			return w, h, w > 0 && h > 0
		case 0x3B: // 结束
			return 0, 0, false
		}
		i++
	}
	return 0, 0, false
}

// webpSize 从 WebP 文件头读出宽高（RIFF 容器里的 VP8X、VP8 或 VP8L 块），标准库没有 WebP 解码器。
func webpSize(b []byte) (int, int, bool) {
	if len(b) < 30 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	u24 := func(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 }
	switch string(b[12:16]) {
	case "VP8X": // 画布宽高减 1，各 24 位
		return u24(b[24:]) + 1, u24(b[27:]) + 1, true
	case "VP8 ": // 关键帧：3 字节帧标记、起始码 9d 01 2a，然后各 14 位的宽高
		if b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0, false
		}
		return int(binary.LittleEndian.Uint16(b[26:]) & 0x3fff), int(binary.LittleEndian.Uint16(b[28:]) & 0x3fff), true
	case "VP8L": // 签名 0x2f，然后各 14 位的宽高减 1
		if b[20] != 0x2f {
			return 0, 0, false
		}
		v := binary.LittleEndian.Uint32(b[21:])
		return int(v&0x3fff) + 1, int(v>>14&0x3fff) + 1, true
	}
	return 0, 0, false
}

// DeleteSticker 删除本人的一个收藏表情；已经删除的也算成功，别人的回 not_found。
func (s *Service) DeleteSticker(ctx context.Context, userID, id int64) error {
	res, err := s.q.DeleteSticker(ctx, db.DeleteStickerParams{ID: id, UserID: userID})
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		if err == nil {
			s.stickersChanged(userID)
		}
		return err
	}
	if other, err := s.q.StickerExists(ctx, id); err != nil || other {
		return errors.Join(err, fail(http.StatusNotFound, protocol.CodeNotFound, "收藏表情不存在", nil))
	}
	return nil
}

// OrderStickers 整体调整顺序：ids 必须恰好是当前的全部，否则回 invalid_request，details.expected 是当前的全部 ID。
func (s *Service) OrderStickers(ctx context.Context, userID int64, ids []int64) error {
	err := s.inTx(ctx, func(q *db.Queries) error {
		list, err := q.LockStickers(ctx, userID)
		if err != nil {
			return err
		}
		expected := make([]int64, len(list))
		for i, r := range list {
			expected[i] = r.ID
		}
		reason := ""
		sorted := slices.Sorted(slices.Values(ids))
		switch {
		case ids == nil:
			reason = "required"
		case !slices.Equal(sorted, slices.Sorted(slices.Values(expected))): // 不完整、重复或有别人的
			reason = "mismatch"
		}
		if reason != "" {
			return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "表情列表已变化，请刷新后再调整顺序",
				map[string]any{"fields": map[string]string{"ids": reason}, "expected": expected})
		}
		order := make([]string, len(ids))
		for i, id := range ids {
			order[i] = strconv.FormatInt(id, 10)
		}
		return q.OrderStickers(ctx, db.OrderStickersParams{Ids: strings.Join(order, ","), UserID: userID})
	})
	if err == nil {
		s.stickersChanged(userID)
	}
	return err
}

const stickerConcurrency = 6 // 每人同时改收藏的请求：每个占一条数据库连接，还要排队等本人的收藏

func (h *Handler) registerStickers(r *gin.Engine) {
	g := r.Group("/api/v1/stickers", h.requireLogin)
	w := g.Group("", h.rl.ConcurrentBy("sticker.write", stickerConcurrency, time.Minute, func(c *gin.Context) string { return strconv.FormatInt(h.userID(c), 10) }))
	g.GET("", func(c *gin.Context) {
		list, err := h.svc.Stickers(c.Request.Context(), h.userID(c))
		h.reply(c, http.StatusOK, list, err)
	})
	w.POST("", func(c *gin.Context) {
		var req protocol.StickerAddRequest
		if !h.bindJSON(c, &req) {
			return
		}
		st, created, err := h.svc.AddSticker(c.Request.Context(), h.userID(c), req.FileID)
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		h.reply(c, status, st, err)
	})
	w.DELETE("/:sticker_id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("sticker_id"), 10, 64)
		if err != nil || id <= 0 {
			h.fail(c, fail(http.StatusNotFound, protocol.CodeNotFound, "收藏表情不存在", nil))
			return
		}
		h.noContent(c, h.svc.DeleteSticker(c.Request.Context(), h.userID(c), id))
	})
	w.PUT("/order", func(c *gin.Context) {
		var req protocol.StickerOrderRequest
		if h.bindJSON(c, &req) {
			h.noContent(c, h.svc.OrderStickers(c.Request.Context(), h.userID(c), req.IDs))
		}
	})
}

func (h *Handler) noContent(c *gin.Context, err error) {
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
