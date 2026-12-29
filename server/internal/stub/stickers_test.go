package stub

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// stickerExpectPush 要求下一帧是 stickers_changed 事件。
func stickerExpectPush(t *testing.T, c *client) {
	t.Helper()
	f := c.read()
	if ev := decode[protocol.StickersChangedEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventStickersChanged {
		t.Fatalf("want stickers_changed, got %+v", f)
	}
}

func stickerList(t *testing.T, srv *httptest.Server, token string) []protocol.Sticker {
	t.Helper()
	r := call(t, srv, http.MethodGet, "/api/v1/stickers", token, "", nil)
	if r.status != http.StatusOK {
		t.Fatalf("list = %d %s", r.status, r.body)
	}
	return decode[protocol.StickerListResponse](t, r.body).Items
}

func TestStickerAddDeleteOrder(t *testing.T) {
	_, srv := newTestServer(t, fileUnboundNotice)
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	zw := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	ws := connect(t, srv, "IT0021", protocol.PlatformWindows)
	list := func() []protocol.Sticker { return stickerList(t, srv, wq) }
	add := func(fileID int64) result {
		return call(t, srv, http.MethodPost, "/api/v1/stickers", wq, "", protocol.StickerAddRequest{FileID: fileID})
	}

	items := list()
	if len(items) != 1 || items[0].ID != 501 || items[0].File.ID != 5300 || items[0].File.Name != "收到.gif" ||
		items[0].Width != 120 || items[0].Height != 120 {
		t.Fatalf("seed = %+v", items)
	}

	// 从聊天图片添加：为本人新建一条用途为 sticker 的文件记录，排在最前面。
	r := add(5202)
	st := decode[protocol.Sticker](t, r.body)
	if r.status != http.StatusCreated || st.File.ID == 5202 || st.File.Name != "机房照片.png" || st.Width != 640 || st.Height != 480 {
		t.Fatalf("add = %d %s", r.status, r.body)
	}
	stickerExpectPush(t, ws)
	if items = list(); len(items) != 2 || items[0].ID != st.ID || items[1].ID != 501 {
		t.Fatalf("after add = %+v", items)
	}
	if info := decode[protocol.FileInfo](t, call(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/files/%d", st.File.ID), wq, "", nil).body); info.Purpose != protocol.FilePurposeSticker {
		t.Fatalf("copy = %+v", info)
	}
	// 内容相同的再加一次：返回已有的，200。
	if r := add(5202); r.status != http.StatusOK || decode[protocol.Sticker](t, r.body).ID != st.ID {
		t.Fatalf("duplicate = %d %s", r.status, r.body)
	}

	e := apiErr(t, add(5203), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fields, _ := e.Details["fields"].(map[string]any); fields["file_id"] != "not_image" {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, add(0), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, add(5122), http.StatusNotFound, protocol.CodeNotFound) // 看不到的公告附件
	apiErr(t, add(9999), http.StatusNotFound, protocol.CodeNotFound)

	// 排序：必须恰好是当前的全部。
	order := func(ids []int64) result {
		return call(t, srv, http.MethodPut, "/api/v1/stickers/order", wq, "", protocol.StickerOrderRequest{IDs: ids})
	}
	for _, ids := range [][]int64{nil, {501}, {501, 501}, {501, 999}} {
		e := apiErr(t, order(ids), http.StatusBadRequest, protocol.CodeInvalidRequest)
		if exp, _ := e.Details["expected"].([]any); len(exp) != 2 || exp[0] != float64(st.ID) {
			t.Fatalf("%v: details = %v", ids, e.Details)
		}
	}
	if r := order([]int64{501, st.ID}); r.status != http.StatusNoContent {
		t.Fatalf("order = %d %s", r.status, r.body)
	}
	stickerExpectPush(t, ws)
	if items = list(); items[0].ID != 501 || items[1].ID != st.ID {
		t.Fatalf("after order = %+v", items)
	}

	// 删除：别人的返回 404；自己的删两次都是 204。
	apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/stickers/501", zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	for range 2 {
		if r := call(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/stickers/%d", st.ID), wq, "", nil); r.status != http.StatusNoContent {
			t.Fatalf("delete = %d %s", r.status, r.body)
		}
	}
	stickerExpectPush(t, ws)
	if items = list(); len(items) != 1 || items[0].ID != 501 {
		t.Fatalf("after delete = %+v", items)
	}
}

func TestStickerLimitsAndOwnUpload(t *testing.T) {
	// 会话 2048 里一张超过 1 MB 的图片（随机像素，压不小）。
	big := image.NewNRGBA(image.Rect(0, 0, 640, 640))
	_, _ = rand.Read(big.Pix)
	for i := 3; i < len(big.Pix); i += 4 {
		big.Pix[i] = 0xff
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, big); err != nil || buf.Len() <= protocol.StickerMaxBytes {
		t.Fatalf("encode: %v %d", err, buf.Len())
	}
	s, srv := newTestServer(t, func(s *Server) {
		s.addFile(99002, "很宽.png", protocol.FilePurposeChat, protocol.SenderUser, 17, 2048, 0, samplePNG(2049, 1), time.Now())
		s.addFile(99001, "大图.png", protocol.FilePurposeChat, protocol.SenderUser, 17, 2048, 0, buf.Bytes(), time.Now())
	})
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	zw := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	add := func(token string, fileID int64) result {
		return call(t, srv, http.MethodPost, "/api/v1/stickers", token, "", protocol.StickerAddRequest{FileID: fileID})
	}

	e := apiErr(t, add(wq, 99001), http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge)
	if e.Details["max_size"] != float64(protocol.StickerMaxBytes) {
		t.Fatalf("details = %v", e.Details)
	}

	e = apiErr(t, add(wq, 99002), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fields, _ := e.Details["fields"].(map[string]any); fields["file_id"] != "too_large_dimensions" {
		t.Fatalf("太宽 = %v", e.Details)
	}

	// 本人上传的 sticker 文件直接用，不再复制。
	data := samplePNG(48, 32)
	f := fileUploadAll(t, srv, zw, fileReq("我的表情.png", data, protocol.FilePurposeSticker), data)
	r := add(zw, f.ID)
	if st := decode[protocol.Sticker](t, r.body); r.status != http.StatusCreated || st.File.ID != f.ID || st.Width != 48 || st.Height != 32 {
		t.Fatalf("own = %d %s", r.status, r.body)
	}
	apiErr(t, add(wq, f.ID), http.StatusNotFound, protocol.CodeNotFound) // 别人的收藏图片看不到

	// 收藏满 300 个。
	s.mu.Lock()
	st := s.stickerSt()
	for i := range protocol.StickerMaxCount - 1 {
		st.lists[9] = append(st.lists[9], &stickerItem{id: int64(800000 + i), fileID: int64(900000 + i)})
	}
	s.mu.Unlock()
	e = apiErr(t, add(wq, 5202), http.StatusConflict, protocol.CodeStickerFull)
	if e.Details["max_count"] != float64(protocol.StickerMaxCount) {
		t.Fatalf("details = %v", e.Details)
	}
}
