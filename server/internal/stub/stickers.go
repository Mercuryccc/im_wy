package stub

// 收藏表情：docs/api/http/stickers.md 的接口桩。表情图片是 s.files 里用途为 sticker 的文件记录。

import (
	"bytes"
	"encoding/binary"
	"image"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const stickerModName = "sticker"

// stickerExts 是收藏表情接受的图片格式（扩展名）。
var stickerExts = fileExtSet("gif png jpg jpeg webp")

func init() {
	registerModule(module{name: stickerModName, seed: stickerSeed, routes: stickerRoutes})
}

func stickerRoutes(s *Server, _, authed *gin.RouterGroup) {
	authed.GET("/api/v1/stickers", s.stickerHandleList)
	authed.POST("/api/v1/stickers", s.stickerHandleAdd)
	authed.PUT("/api/v1/stickers/order", s.stickerHandleOrder)
	authed.DELETE("/api/v1/stickers/:sticker_id", s.stickerHandleDelete)
}

type stickerItem struct {
	id        int64
	fileID    int64
	width     int
	height    int
	createdAt time.Time
}

type stickerState struct {
	lists map[int64][]*stickerItem // 用户 ID → 收藏表情，按本人排好的顺序
	owner map[int64]int64          // 收藏表情 ID → 用户 ID；删除后保留，区分“已经删除”和“不是你的”
}

// stickerSt 返回收藏表情模块的状态。调用方持有 mu。
func (s *Server) stickerSt() *stickerState {
	st := modState[stickerState](s, stickerModName)
	if st.lists == nil {
		st.lists, st.owner = map[int64][]*stickerItem{}, map[int64]int64{}
	}
	return st
}

// stickerSeed：王强收藏了示例文件 5300“收到.gif”。
func stickerSeed(s *Server) {
	st := s.stickerSt()
	f := s.files[5300]
	if f == nil {
		return
	}
	w, h, _ := stickerImageSize(f.info.Name, f.data)
	st.lists[9] = []*stickerItem{{id: 501, fileID: f.info.ID, width: w, height: h, createdAt: f.info.CreatedAt}}
	st.owner[501] = 9
}

// stickerImageSize 读图片头得到宽高；不是 GIF、PNG、JPG、WebP 或读不出来时返回 false。
func stickerImageSize(name string, data []byte) (int, int, bool) {
	ext := fileExt(name)
	if !stickerExts[ext] {
		return 0, 0, false
	}
	if ext == "webp" {
		return stickerWebPSize(data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 { // GIF 第一帧比画布大的看不出来，正式服务端会看
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

// stickerWebPSize 从 WebP 文件头读宽高（标准库没有 WebP 解码器）。
func stickerWebPSize(b []byte) (int, int, bool) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(b[12:16]) {
	case "VP8 ": // 有损：3 字节帧标记、起始码 9d 01 2a，之后是 14 位的宽、高
		if b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(b[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(b[28:30]) & 0x3fff)
		return w, h, w > 0 && h > 0
	case "VP8L": // 无损：签名 0x2f，之后是 14 位的宽减 1、14 位的高减 1
		if b[20] != 0x2f {
			return 0, 0, false
		}
		v := binary.LittleEndian.Uint32(b[21:25])
		return int(v&0x3fff) + 1, int(v>>14&0x3fff) + 1, true
	case "VP8X": // 扩展：24 位的画布宽减 1、高减 1
		w := int(b[24]) | int(b[25])<<8 | int(b[26])<<16
		h := int(b[27]) | int(b[28])<<8 | int(b[29])<<16
		return w + 1, h + 1, true
	}
	return 0, 0, false
}

func (s *Server) stickerView(it *stickerItem) protocol.Sticker {
	ref := protocol.FileRef{ID: it.fileID}
	if f := s.files[it.fileID]; f != nil {
		ref.Name, ref.Size, ref.Mime = f.info.Name, f.info.Size, f.info.Mime
	}
	return protocol.Sticker{ID: it.id, File: ref, Width: it.width, Height: it.height, CreatedAt: it.createdAt}
}

// stickerChanged 推 stickers_changed 给本人的全部在线终端（含发起修改的终端）。
func (s *Server) stickerChanged(userID int64) {
	s.pushEvent([]int64{userID}, protocol.StickersChangedEvent{Kind: protocol.EventStickersChanged})
}

func (s *Server) stickerHandleList(c *gin.Context) {
	items := []protocol.Sticker{}
	for _, it := range s.stickerSt().lists[s.curUser(c).id] {
		items = append(items, s.stickerView(it))
	}
	reply(c, http.StatusOK, protocol.StickerListResponse{Items: items}, nil)
}

func (s *Server) stickerHandleAdd(c *gin.Context) {
	var req protocol.StickerAddRequest
	if !bindJSON(c, &req) {
		return
	}
	it, created, e := s.stickerAdd(s.curUser(c), req.FileID)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	reply(c, status, s.stickerView(it), nil)
}

func (s *Server) stickerAdd(u *user, fileID int64) (*stickerItem, bool, *apiError) {
	if fileID <= 0 {
		return nil, false, badField("file_id", "required")
	}
	f := s.files[fileID]
	if f == nil || s.fileAccess(f, u) != nil {
		return nil, false, notFoundMsg("文件不存在，或你无权下载")
	}
	w, h, ok := stickerImageSize(f.info.Name, f.data)
	if !ok {
		return nil, false, badField("file_id", "not_image")
	}
	if f.info.Size > protocol.StickerMaxBytes {
		return nil, false, fail(http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge, "表情图片不能超过 1 MB",
			map[string]any{"max_size": protocol.StickerMaxBytes})
	}
	if max(w, h) > protocol.StickerMaxEdge {
		return nil, false, badField("file_id", "too_large_dimensions")
	}
	st := s.stickerSt()
	list := st.lists[u.id]
	for _, it := range list { // 内容相同的已在列表里：返回已有的，不改顺序
		if g := s.files[it.fileID]; g != nil && g.info.SHA256 == f.info.SHA256 {
			return it, false, nil
		}
	}
	if len(list) >= protocol.StickerMaxCount {
		return nil, false, fail(http.StatusConflict, protocol.CodeStickerFull, "收藏的表情已达上限，请先删除一些",
			details(protocol.StickerFullDetails{MaxCount: protocol.StickerMaxCount}))
	}
	now := s.now().UTC().Truncate(time.Millisecond)
	own := f.info.Purpose == protocol.FilePurposeSticker && f.info.UploaderKind == protocol.SenderUser && f.info.UploaderID == u.id
	if !own { // 从消息添加：为本人新建一条用途为 sticker 的文件记录，内容不重复存储
		f = s.addFile(0, f.info.Name, protocol.FilePurposeSticker, protocol.SenderUser, u.id, 0, 0, f.data, now)
	}
	it := &stickerItem{id: s.newID(), fileID: f.info.ID, width: w, height: h, createdAt: now}
	st.lists[u.id] = append([]*stickerItem{it}, list...)
	st.owner[it.id] = u.id
	s.stickerChanged(u.id)
	return it, true, nil
}

func (s *Server) stickerHandleDelete(c *gin.Context) {
	u := s.curUser(c)
	st := s.stickerSt()
	id, e := pathID(c, "sticker_id")
	if e != nil || st.owner[id] != u.id {
		reply(c, 0, nil, notFoundMsg("收藏表情不存在"))
		return
	}
	list := st.lists[u.id]
	for i, it := range list {
		if it.id == id {
			st.lists[u.id] = append(list[:i:i], list[i+1:]...)
			s.stickerChanged(u.id)
			break
		}
	}
	c.Status(http.StatusNoContent) // 已经删除的也返回 204
}

func (s *Server) stickerHandleOrder(c *gin.Context) {
	var req protocol.StickerOrderRequest
	if !bindJSON(c, &req) {
		return
	}
	u := s.curUser(c)
	st := s.stickerSt()
	list := st.lists[u.id]
	byID := map[int64]*stickerItem{}
	expected := make([]int64, 0, len(list))
	for _, it := range list {
		byID[it.id] = it
		expected = append(expected, it.id)
	}
	reason := ""
	if req.IDs == nil {
		reason = "required"
	} else if len(req.IDs) != len(list) {
		reason = "mismatch"
	}
	next := make([]*stickerItem, 0, len(list))
	for _, id := range req.IDs {
		it := byID[id]
		if it == nil { // 不是你的、重复，或不在当前列表里
			reason = "mismatch"
			break
		}
		delete(byID, id)
		next = append(next, it)
	}
	if reason != "" {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "表情列表已变化，请刷新后再调整顺序",
			map[string]any{"fields": map[string]any{"ids": reason}, "expected": expected}))
		return
	}
	st.lists[u.id] = next
	s.stickerChanged(u.id)
	c.Status(http.StatusNoContent)
}
