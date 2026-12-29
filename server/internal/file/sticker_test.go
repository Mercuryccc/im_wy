package file

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

type pushRec struct{ users []int64 }

func (p *pushRec) Push(users []int64, _ string, _ any, _ *gateway.Conn) int {
	p.users = append(p.users, users...)
	return len(users)
}

func TestWebpSize(t *testing.T) {
	head := func(chunk string, rest ...byte) []byte {
		b := append([]byte("RIFF\x00\x00\x00\x00WEBP"+chunk+"\x00\x00\x00\x00"), rest...)
		return append(b, make([]byte, 30)...)
	}
	for _, c := range []struct {
		name string
		b    []byte
		w, h int
	}{
		{"VP8X", head("VP8X", 0, 0, 0, 0, 0xff, 0x01, 0, 0x2b, 0x01, 0), 512, 300},
		{"VP8", head("VP8 ", 0, 0, 0, 0x9d, 0x01, 0x2a, 0x40, 0x01, 0xf0, 0x00), 320, 240},
		{"VP8L", head("VP8L", 0x2f, 0x3f, 0x80, 0x0f, 0x00), 64, 63},
	} {
		if w, h, ok := webpSize(c.b); !ok || w != c.w || h != c.h {
			t.Errorf("%s = %d×%d %v", c.name, w, h, ok)
		}
	}
	if _, _, ok := webpSize([]byte("GIF89a")); ok {
		t.Error("不是 WebP 应读不出")
	}
	// 不连数据库：从加密存储里读出图片再取宽高
	s := New(Config{Disk: testDisk(t)})
	for _, c := range []struct {
		data []byte
		w, h int
	}{{encode(t, "png", 7, 3), 7, 3}, {encode(t, "gif", 2, 9), 2, 9}, {[]byte("坏的"), 0, 0}} {
		id, wrapped, err := s.disk.PutBlob(c.data)
		if err != nil {
			t.Fatal(err)
		}
		w, h, err := s.imageSize(db.GetFileRow{BlobID: id[:], DekWrapped: wrapped, Size: int64(len(c.data))})
		if w != c.w || h != c.h || (c.w == 0) != (err != nil) {
			t.Errorf("imageSize = %d×%d, %v，应为 %d×%d", w, h, err, c.w, c.h)
		}
	}
}

// 对方打开会话就按原图显示表情，所以画面不能太大。GIF 第一帧伸到画布外面时，浏览器按第一帧算。
func TestStickerEdge(t *testing.T) {
	// 画布 240×240，扩展块后面多一个 0，第一帧 8000×8000：59 字节，标准库读出来是 240×240。
	odd := "GIF89a\xf0\x00\xf0\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff" + "!\xff\x0bNETSCAPE2.0\x00\x00" + ",\x00\x00\x00\x00\x40\x1f\x40\x1f\x00" + "\x02\x02\x4c\x01\x00" + ";"
	if cfg, err := gif.DecodeConfig(strings.NewReader(odd)); err != nil || cfg.Width != 240 || len(odd) > 60 {
		t.Fatalf("样例不对：%+v %v，%d 字节", cfg, err, len(odd))
	}
	// 名称后面先是长度为 0 的一段，再是 15 个字节的一段，里面写着像一帧 240×240 的内容；真正的第一帧 8000×8000。
	loop := strings.Replace(odd, "2.0\x00\x00", "2.0\x00\x0f"+",\x00\x00\x00\x00\xf0\x00\xf0\x00\x00"+"\x02\x02\x4c\x01\x00"+"\x00", 1)
	anim := strings.Replace(loop, "NETSCAPE2.0", "ANIMEXTS1.0", 1)
	for name, c := range map[string]struct {
		data string
		w, h int
	}{
		"循环次数后面还有一段": {loop, 8000, 8000},
		"另一种循环次数":    {anim, 8000, 8000},
		"别的扩展":       {strings.Replace(loop, "NETSCAPE2.0", "OTHERAPP1.0", 1), 240, 240},
		"断在循环次数里":    {loop[:33], 0, 0},
		"第一帧比画布大":    {odd, 8000, 8000},
		"第一帧偏到画布外面":  {strings.Replace(odd, ",\x00\x00\x00\x00\x40\x1f\x40\x1f", ",\xc8\x00\x01\x00\x64\x00\x02\x00", 1), 300, 240},
		"没有图像":       {odd[:19] + ";", 0, 0},
		"断在图像头里":     {odd[:40], 0, 0},
		"扩展块没有结束":    {odd[:34], 0, 0},
		"只有开头":       {"GIF89a", 0, 0},
	} {
		if w, h, ok := gifSize([]byte(c.data)); w != c.w || h != c.h || ok != (c.w > 0) {
			t.Errorf("%s = %d×%d %v", name, w, h, ok)
		}
	}

	e := newEnv(t)
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"正好.png":   {encode(t, "png", 2048, 1), ""},
		"太宽.png":   {encode(t, "png", 2049, 1), "too_large_dimensions"},
		"太高.gif":   {encode(t, "gif", 1, 2049), "too_large_dimensions"},
		"帧太大.gif":  {[]byte(odd), "too_large_dimensions"},
		"循环.gif":   {[]byte(loop), "too_large_dimensions"},
		"没有图像.gif": {[]byte(odd[:19] + ";"), "not_image"},
	} {
		id := e.file(t, 1, "sticker", 0, c.data)
		e.exec(t, "UPDATE files SET name = ? WHERE id = ?", name, id)
		_, _, err := e.svc.AddSticker(t.Context(), 1, id)
		used, sendErr := e.svc.Use(t.Context(), 1, 1, protocol.MsgKindSticker, id)
		if c.want == "" {
			if err != nil || sendErr != nil || used.Width != 2048 || used.Height != 1 {
				t.Errorf("%s = %v，%+v %v", name, err, used, sendErr)
			}
			continue
		}
		if a, b := wantCode(t, err, protocol.CodeInvalidRequest), wantCode(t, sendErr, protocol.CodeInvalidRequest); fmt.Sprint(a, b) != fmt.Sprintf("map[fields:map[file_id:%s]] map[fields:map[content.file.id:%[1]s]]", c.want) {
			t.Errorf("%s = %v %v", name, a, b)
		}
	}
}

func encode(t *testing.T, kind string, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black})
	var err error
	if kind == "gif" {
		err = gif.Encode(&b, img, nil)
	} else {
		err = png.Encode(&b, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// 验收：表情同步到本人的其他终端（stickers_changed）；同一内容不重复收藏；从消息添加的另建记录。
func TestStickers(t *testing.T) {
	e := newEnv(t)
	push := &pushRec{}
	e.svc.pusher = push
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active", 2: "active"})
	named := func(id int64, name string) int64 {
		e.exec(t, "UPDATE files SET name = ? WHERE id = ?", name, id)
		return id
	}
	own := named(e.file(t, 1, "sticker", 0, encode(t, "png", 3, 2)), "赞.png")
	got, created, err := e.svc.AddSticker(ctx, 1, own)
	if err != nil || !created || got.File.ID != own || got.Width != 3 || got.Height != 2 || got.File.Name != "赞.png" {
		t.Fatalf("本机上传的 = %+v %v, %v", got, created, err)
	}
	if again, created, err := e.svc.AddSticker(ctx, 1, own); err != nil || created || again.ID != got.ID {
		t.Fatalf("再加一次 = %+v %v, %v", again, created, err)
	}
	gifID := named(e.file(t, 2, "chat", conv, encode(t, "gif", 5, 4)), "收到.gif")
	e.bind(t, gifID, conv, 1, false)
	fromMsg, created, err := e.svc.AddSticker(ctx, 1, gifID)
	if err != nil || !created || fromMsg.File.ID == gifID || fromMsg.Width != 5 {
		t.Fatalf("从消息添加 = %+v %v, %v", fromMsg, created, err)
	}
	if f, err := e.svc.Info(ctx, 1, fromMsg.File.ID); err != nil || f.Purpose != "sticker" || f.UploaderID != 1 {
		t.Errorf("新建的表情文件 = %+v, %v", f, err)
	}
	list, _ := e.svc.Stickers(ctx, 1)
	if len(list.Items) != 2 || list.Items[0].ID != fromMsg.ID || list.Items[1].ID != got.ID {
		t.Fatalf("列表 = %+v，新加的在最前", list.Items)
	}
	var unused int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM files WHERE id IN (?, ?) AND bound_at IS NULL", got.File.ID, fromMsg.File.ID).Scan(&unused); err != nil || unused != 0 {
		t.Errorf("收藏的表情文件应记下 bound_at：%d 条没记, %v", unused, err)
	}
	if len(push.users) != 2 || push.users[0] != 1 {
		t.Errorf("推送 = %v，再加一次已有的不推", push.users)
	}

	for _, c := range []struct {
		name string
		id   int64
		code string
	}{
		{"没填", 0, protocol.CodeInvalidRequest},
		{"不是图片", named(e.file(t, 1, "chat", conv, []byte("x")), "说明.txt"), protocol.CodeInvalidRequest},
		{"读不出宽高", named(e.file(t, 1, "chat", conv, []byte("not a png")), "坏.png"), protocol.CodeInvalidRequest},
		{"太大", named(e.file(t, 1, "chat", conv, randBytes(protocol.StickerMaxBytes+1)), "大.png"), protocol.CodeFileTooLarge},
		{"别人还没发出的", named(e.file(t, 2, "chat", conv, encode(t, "png", 1, 1)), "草稿.png"), protocol.CodeNotFound},
	} {
		_, _, err := e.svc.AddSticker(ctx, 1, c.id)
		if d := wantCode(t, err, c.code); c.code == protocol.CodeFileTooLarge && d["max_size"] != protocol.StickerMaxBytes {
			t.Errorf("%s details = %v", c.name, d)
		}
	}

	// 排序：必须恰好是当前的全部
	if err := e.svc.OrderStickers(ctx, 1, []int64{got.ID, fromMsg.ID}); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.svc.Stickers(ctx, 1); list.Items[0].ID != got.ID {
		t.Errorf("排序后 = %+v", list.Items)
	}
	for _, ids := range [][]int64{nil, {got.ID}, {got.ID, got.ID}, {got.ID, fromMsg.ID + 99}} {
		d := wantCode(t, e.svc.OrderStickers(ctx, 1, ids), protocol.CodeInvalidRequest)
		if b, _ := json.Marshal(d["expected"]); string(b) != "["+strconv.FormatInt(got.ID, 10)+","+strconv.FormatInt(fromMsg.ID, 10)+"]" {
			t.Errorf("%v 的 expected = %s", ids, b)
		}
	}
	// 删除：重复删除也成功，别人的是 not_found
	wantCode(t, e.svc.DeleteSticker(ctx, 2, got.ID), protocol.CodeNotFound)
	for range 2 {
		if err := e.svc.DeleteSticker(ctx, 1, got.ID); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := e.svc.Stickers(ctx, 1); len(list.Items) != 1 {
		t.Errorf("删除后 = %+v", list.Items)
	}

	// 上限
	for i := range protocol.StickerMaxCount {
		e.exec(t, "INSERT INTO user_stickers (user_id, file_id, blob_id, width, height, position, created_at) VALUES (3, 1, ?, 1, 1, ?, ?)",
			randBytes(16), i, t0)
	}
	e.exec(t, "UPDATE conversation_members SET user_id = 3 WHERE conv_id = ? AND user_id = 1", conv)
	_, _, err = e.svc.AddSticker(ctx, 3, gifID)
	if d := wantCode(t, err, protocol.CodeStickerFull); d["max_count"] != protocol.StickerMaxCount {
		t.Errorf("上限 details = %v", d)
	}
	h := e.router()
	if w := do(t, h, "GET", "/api/v1/stickers", nil, map[string]string{"X-User": "1"}); w.Code != 200 {
		t.Errorf("GET = %d", w.Code)
	}
	if w := do(t, h, "DELETE", "/api/v1/stickers/x", nil, nil); w.Code != 404 {
		t.Errorf("坏 ID = %d", w.Code)
	}
}
