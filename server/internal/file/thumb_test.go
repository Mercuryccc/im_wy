package file

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/bmp"

	"im/server/internal/protocol"
	"im/server/internal/task"
)

// withExif 在 JPEG 的 SOI 后面插一个带方向标签的 EXIF 段。
func withExif(jpg []byte, o uint16, bo binary.ByteOrder) []byte {
	tiff := make([]byte, 26)
	copy(tiff, map[binary.ByteOrder]string{binary.BigEndian: "MM", binary.LittleEndian: "II"}[bo])
	bo.PutUint16(tiff[2:], 42)
	bo.PutUint32(tiff[4:], 8)
	bo.PutUint16(tiff[8:], 1)       // 一个条目
	bo.PutUint16(tiff[10:], 0x0112) // 方向
	bo.PutUint16(tiff[12:], 3)      // SHORT
	bo.PutUint32(tiff[14:], 1)
	bo.PutUint16(tiff[18:], o)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := []byte{0xff, 0xe1, 0, 0}
	binary.BigEndian.PutUint16(app1[2:], uint16(len(seg)+2)) //nolint:gosec // 几十字节
	return append(append(append([]byte{0xff, 0xd8}, app1...), seg...), jpg[2:]...)
}

func encodeImage(t *testing.T, img image.Image, kind string) []byte {
	t.Helper()
	var b bytes.Buffer
	var err error
	switch kind {
	case "jpeg":
		err = jpeg.Encode(&b, img, nil)
	case "bmp":
		err = bmp.Encode(&b, img)
	default:
		err = png.Encode(&b, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestScaleAndOrient(t *testing.T) {
	for _, c := range []struct{ w, h, dw, dh int }{{1000, 500, 400, 200}, {300, 900, 133, 400}, {50, 20, 50, 20}, {4000, 3, 400, 1}} {
		if got := scaleDown(image.NewGray(image.Rect(0, 0, c.w, c.h)), thumbEdge).Rect; got.Dx() != c.dw || got.Dy() != c.dh {
			t.Errorf("%d×%d → %v，应为 %d×%d", c.w, c.h, got, c.dw, c.dh)
		}
	}
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1)) // 全透明、半透明的红
	src.SetNRGBA(1, 0, color.NRGBA{R: 255, A: 128})
	out := scaleDown(src, thumbEdge)
	if p, q := out.RGBAAt(0, 0), out.RGBAAt(1, 0); p != (color.RGBA{255, 255, 255, 255}) || q.R != 255 || q.G < 126 || q.G > 128 {
		t.Errorf("透明处填白色 = %v %v", p, q)
	}

	plain := encodeImage(t, image.NewGray(image.Rect(0, 0, 4, 2)), "jpeg")
	for _, bo := range []binary.ByteOrder{binary.BigEndian, binary.LittleEndian} {
		if o := orientation(withExif(plain, 6, bo)); o != 6 {
			t.Errorf("%v 方向 = %d", bo, o)
		}
	}
	if orientation(plain) != 1 || orientation([]byte("not a jpeg")) != 1 {
		t.Error("没有 EXIF 时应为 1")
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255}) // 左上角
	for o, want := range map[int]image.Point{1: {0, 0}, 2: {3, 0}, 3: {3, 1}, 4: {0, 1}, 5: {0, 0}, 6: {1, 0}, 7: {1, 3}, 8: {0, 3}} {
		r := orient(img, o)
		if (o >= 5) != (r.Rect.Dx() == 2) || r.RGBAAt(want.X, want.Y).R != 255 {
			t.Errorf("方向 %d：%v，左上角的点应在 %v", o, r.Rect, want)
		}
	}
}

// tinyWebP 是 1×1 的无损 WebP。
var tinyWebP, _ = base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")

// scanJPEG 生成 w×h、comps 个分量、每块都没有系数的 JPEG。scans 是每次扫描哪几个分量；渐进式里几个分量一起的扫描是直流，单个的是交流。
func scanJPEG(progressive bool, w, h, comps int, scans ...[]byte) []byte {
	be := func(v int) []byte { return []byte{byte(v >> 8), byte(v)} } //nolint:gosec // 用例里的宽高不超过 65535
	b := append([]byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}, bytes.Repeat([]byte{1}, 64)...)
	if comps == 4 {
		b = append(b, "\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00\x00"...)
	}
	sof, end := byte(0xc0), byte(0x00) // 交流表里的 0 表示这一块到此为止
	if progressive {
		sof, end = 0xc2, 0x70 // 表示接下来 128–255 个块都没有系数，后面跟 7 位个数
	}
	b = append(append(append(b, 0xff, sof), be(8+3*comps)...), 8)
	b = append(append(append(b, be(h)...), be(w)...), byte(comps)) //nolint:gosec // 最多 4
	for c := range comps {
		b = append(b, byte(c+1), 0x11, 0) //nolint:gosec // 最多 4
	}
	for _, table := range [][2]byte{{0x00, 0}, {0x10, end}} { // 直流、交流各一个霍夫曼表，都只有一个编码的 0
		b = append(append(b, 0xff, 0xc4, 0, 20, table[0], 1), make([]byte, 15)...)
		b = append(b, table[1])
	}
	blocks := ((w + 7) / 8) * ((h + 7) / 8)
	for _, s := range scans {
		b = append(append(append(b, 0xff, 0xda), be(6+2*len(s))...), byte(len(s))) //nolint:gosec // 最多 4
		for _, c := range s {
			b = append(b, c, 0)
		}
		switch {
		case !progressive: // 每块直流、交流各 1 位
			b = append(append(b, 0, 63, 0), make([]byte, (blocks*len(s)*2+7)/8)...)
		case len(s) > 1: // 每块 1 位
			b = append(append(b, 0, 0, 0), make([]byte, (blocks*len(s)+7)/8)...)
		default:
			b = append(append(b, 1, 63, 0), bytes.Repeat([]byte{0x7f}, (blocks+254)/255)...)
		}
	}
	return append(b, 0xff, 0xd9)
}

// progressive 生成 w×h 的灰度渐进式 JPEG，共 scans 次扫描，每次扫描的内容都是空的。
func progressive(w, h, scans int) []byte {
	return scanJPEG(true, w, h, 1, slices.Repeat([][]byte{{1}}, scans)...)
}

// webpChunk 是 WebP 里的一块，长度要是偶数。
func webpChunk(kind string, d []byte) []byte {
	return append(binary.LittleEndian.AppendUint32([]byte(kind), uint32(len(d))), d...) //nolint:gosec // 几 KB
}

// alphaWebP 是 32×24 的有损 WebP，带没有压缩的透明层；画布写 w×h，透明层按画布的大小。
func alphaWebP(w, h byte) []byte {
	frame, _ := base64.StdEncoding.DecodeString("EAMAnQEqIAAYAD/N4utuP7cxKigIA/A5iWUAzuwWpxQAAP6uDs9vgSVqzCA58AAA")
	alpha := make([]byte, 2+int(w)*int(h)) // 1 字节的头，末尾多 1 字节凑成偶数
	return webpChunk("RIFF", slices.Concat([]byte("WEBP"), webpChunk("VP8X", []byte{0x10, 0, 0, 0, w - 1, 0, 0, h - 1, 0, 0}),
		webpChunk("ALPH", alpha), webpChunk("VP8 ", frame)))
}

// bigFrameWebP 的画布写 16×16，里面的帧写 w×h。
func bigFrameWebP(kind string, w, h uint32) []byte {
	frame := binary.LittleEndian.AppendUint32([]byte{0x2f}, w-1|(h-1)<<14)
	if kind == "VP8 " {
		frame = binary.LittleEndian.AppendUint32([]byte{0x10, 0, 0, 0x9d, 0x01, 0x2a}, w|h<<16)
	}
	body := append([]byte("WEBP"), webpChunk("VP8X", []byte{0, 0, 0, 0, 15, 0, 0, 15, 0, 0})...)
	return webpChunk("RIFF", append(body, webpChunk(kind, append(frame, make([]byte, 21)...))...))
}

// 扫描次数只数主图的：EXIF 里的小图、图像数据里转义过的 0xff、EOI 后面附的内容都不算。
func TestImageHeaders(t *testing.T) {
	sos := bytes.Repeat([]byte{0xff, 0xda}, 300)
	pic := progressive(64, 64, 3)
	app := append([]byte{0xff, 0xd8, 0xff, 0xe1, 2, 90}, sos...) // 段长 602
	for _, c := range []struct {
		name string
		data []byte
		want JPEG
	}{
		{"主图", pic, JPEG{true, 1, 3, 3}},
		{"EXIF 里的和附在后面的", append(append(app, pic[2:]...), sos...), JPEG{true, 1, 3, 3}},
		{"普通的，3 个分量一起", scanJPEG(false, 64, 64, 3, []byte{1, 2, 3}), JPEG{false, 3, 1, 3}},
		{"渐进式，4 个分量", scanJPEG(true, 64, 64, 4, []byte{1, 2, 3, 4}, []byte{2}), JPEG{true, 4, 2, 5}},
		{"转义、重启标记和填充", []byte{0xff, 0xd8, 0xff, 0xda, 0, 3, 1, 0xff, 0, 0xda, 0xff, 0xd0, 0xda, 0xff, 0xff, 0xff, 0xda, 0, 2}, JPEG{Scans: 2, ScanComps: 1}},
		{"数到上限就停", append([]byte{0xff, 0xd8}, bytes.Repeat([]byte{0xff, 0xda, 0, 2}, 1000)...), JPEG{Scans: maxJPEGScans + 1}},
		{"不是 JPEG", sos, JPEG{}},
	} {
		if j := ReadJPEG(c.data); j != c.want {
			t.Errorf("%s：%+v，应为 %+v", c.name, j, c.want)
		}
	}
	for i := range pic { // 截断在哪里都不出错
		ReadJPEG(pic[:i])
	}
	web := bigFrameWebP("VP8 ", 300, 200)
	if f, clash := webpFrames(web); len(f) != 1 || f[0] != image.Pt(300, 200) || clash {
		t.Errorf("WebP 的帧 = %v %v", f, clash)
	}
	if f, _ := webpFrames(tinyWebP); len(f) != 1 || f[0] != image.Pt(1, 1) {
		t.Errorf("无损 WebP 的帧 = %v", f)
	}
	for i := range web {
		webpFrames(web[:i])
	}
	for size, want := range map[byte]bool{24: false, 23: true, 25: true} {
		if f, clash := webpFrames(alphaWebP(32, size)); len(f) != 1 || clash != want {
			t.Errorf("带透明层，画布 32×%d = %v %v", size, f, clash)
		}
	}
}

// 解得太慢的图按时停下来，算图片的问题；任务自己到期的照旧返回普通错误，由任务重试。
func TestDecodeLimit(t *testing.T) {
	slow := progressive(8000, 8000, 20)
	start := time.Now()
	_, err := decodeImage(context.Background(), slow, 50*time.Millisecond)
	var bad badImage
	if !errors.As(err, &bad) || !errors.Is(bad.error, context.DeadlineExceeded) {
		t.Errorf("太慢 = %v，应为 badImage", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("过了 %v 才停下", d)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := decodeImage(ctx, slow, time.Minute); errors.As(err, new(badImage)) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("任务到期 = %v，应为普通错误", err)
	}
}

// 占内存多的图一次只解一张：名额占着时等到任务到期就重试，不算图片的问题；别的图照常解。
func TestHeavyThumbs(t *testing.T) {
	for _, c := range []struct {
		name  string
		jpg   JPEG
		model color.Model
		want  int64
	}{
		{"普通彩色照片", JPEG{Comps: 3}, color.YCbCrModel, 7},
		{"渐进式彩色照片", JPEG{Comps: 3, Progressive: true}, color.YCbCrModel, 19},
		{"渐进式，4 个分量", JPEG{Comps: 4, Progressive: true}, color.CMYKModel, 24},
		{"灰度", JPEG{Comps: 1}, color.GrayModel, 1},
		{"调色板", JPEG{}, color.Palette{color.Black}, 8},
		{"16 位的 PNG", JPEG{}, color.NRGBA64Model, 16},
	} {
		if n := pixelBytes(c.jpg, c.model); n != c.want {
			t.Errorf("%s每像素 %d 字节，应为 %d", c.name, n, c.want)
		}
	}
	s := New(Config{Disk: testDisk(t)})
	heavy, light := encodeImage(t, image.NewGray(image.Rect(0, 0, 8192, 8192)), "png"), encodeImage(t, image.NewGray(image.Rect(0, 0, 800, 600)), "png")
	s.thumbSlot <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := s.renderThumb(ctx, heavy, true); errors.As(err, new(badImage)) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("名额占着 = %v，应为普通错误", err)
	}
	if _, err := s.renderThumb(context.Background(), heavy, false); !errors.Is(err, errThumbBusy) {
		t.Errorf("快队列里名额占着 = %v，应当不等", err)
	}
	stop := make(chan struct{})
	close(stop)
	if _, err := s.renderThumb(task.WithStop(context.Background(), stop), heavy, true); !errors.Is(err, task.ErrStopped) {
		t.Errorf("等的时候要停 = %v", err)
	}
	if _, err := s.renderThumb(context.Background(), light, false); err != nil {
		t.Errorf("小图 = %v", err)
	}
	<-s.thumbSlot
	for range 20 { // 名额空着也不再开始新的
		if _, err := s.renderThumb(task.WithStop(context.Background(), stop), heavy, true); !errors.Is(err, task.ErrStopped) {
			t.Fatalf("名额空着、要停 = %v", err)
		}
	}
	if _, err := s.renderThumb(context.Background(), heavy, true); err != nil || len(s.thumbSlot) != 0 {
		t.Errorf("放出名额以后 = %v，还占着 %d 个", err, len(s.thumbSlot))
	}
}

// 不连数据库：从加密存储读出原图生成缩略图。
func TestMakeThumb(t *testing.T) {
	s := New(Config{Disk: testDisk(t)})
	image.RegisterFormat("boom", "BOOM", func(io.Reader) (image.Image, error) { panic("越界") },
		func(io.Reader) (image.Config, error) { return image.Config{Width: 1, Height: 1}, nil })
	for _, c := range []struct {
		name   string
		data   []byte
		w, h   int
		broken bool
	}{
		{"PNG", encodeImage(t, image.NewGray(image.Rect(0, 0, 800, 600)), "png"), 400, 300, false},
		{"转正", withExif(encodeImage(t, image.NewGray(image.Rect(0, 0, 800, 400)), "jpeg"), 6, binary.BigEndian), 200, 400, false},
		{"BMP", encodeImage(t, image.NewGray(image.Rect(0, 0, 300, 900)), "bmp"), 133, 400, false},
		{"WebP", tinyWebP, 1, 1, false},
		{"带透明的 WebP", alphaWebP(32, 24), 32, 24, false},
		{"带透明的 WebP，画布比帧小", alphaWebP(16, 16), 0, 0, true},
		{"带透明的 WebP，画布比帧大", alphaWebP(64, 48), 0, 0, true},
		{"解码库越界", []byte("BOOM"), 0, 0, true},
		{"渐进式", progressive(800, 600, 60), 400, 300, false},
		{"小图扫描 100 次", progressive(640, 480, 100), 400, 300, false},
		{"大图扫描 20 次", progressive(8192, 8192, 20), 400, 400, false},
		{"大图扫描 21 次", progressive(8192, 8192, 21), 0, 0, true},
		{"扫描次数太多", progressive(8, 8, 400), 0, 0, true},
		{"普通的，3 个分量一起", scanJPEG(false, 800, 600, 3, []byte{1, 2, 3}), 400, 300, false},
		{"普通的，3 个分量分 3 次", scanJPEG(false, 800, 600, 3, []byte{1}, []byte{2}, []byte{3}), 400, 300, false},
		{"普通的，4 个分量", scanJPEG(false, 800, 600, 4, []byte{1, 2, 3, 4}), 400, 300, false},
		{"普通的，分量重复扫描", scanJPEG(false, 800, 600, 4, []byte{1, 2, 3, 4}, []byte{1, 2, 3, 4}), 0, 0, true},
		{"彩色渐进式扫描 10 次", scanJPEG(true, 4000, 3000, 3, append([][]byte{{1, 2, 3}, {1, 2, 3}, {1, 2, 3}}, slices.Repeat([][]byte{{1}, {2}, {3}}, 2)...)...), 400, 300, false},
		{"彩色渐进式，合计的分量太多", scanJPEG(true, 8192, 8192, 3, slices.Repeat([][]byte{{1, 2, 3}}, 7)...), 0, 0, true},
		{"像素太多", progressive(20000, 20000, 1), 0, 0, true},
		{"像素太多，WebP 的画布小", bigFrameWebP("VP8L", 16384, 16384), 0, 0, true},
		{"像素太多，有损 WebP 的画布小", bigFrameWebP("VP8 ", 16383, 16383), 0, 0, true},
		{"坏的", []byte("not an image"), 0, 0, true},
	} {
		id, wrapped, err := s.disk.PutBlob(c.data)
		if err != nil {
			t.Fatal(err)
		}
		jpg, err := s.makeThumb(context.Background(), id, wrapped, int64(len(c.data)), false)
		var bad badImage
		if c.broken {
			if !errors.As(err, &bad) || strings.HasPrefix(c.name, "像素") != strings.HasSuffix(err.Error(), " 像素，超过上限") {
				t.Errorf("%s = %v，应为 badImage", c.name, err)
			}
			continue
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(jpg))
		if err != nil || format != "jpeg" || cfg.Width != c.w || cfg.Height != c.h {
			t.Errorf("%s = %s %d×%d, %v", c.name, format, cfg.Width, cfg.Height, err)
		}
	}
	if _, err := s.makeThumb(context.Background(), BlobID{}, nil, thumbMaxBytes+1, false); !errors.As(err, new(badImage)) {
		t.Errorf("太大 = %v", err)
	}
}

// 验收：上传完成的图片由 im-worker 生成缩略图，同一内容只生成一次。
func TestThumbnailTask(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	upload := func(name string, data []byte) *protocol.FileInfo {
		t.Helper()
		up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: name, Size: int64(len(data)),
			SHA256: hexSum(data), Purpose: "chat", ConvID: conv})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.put(1, up, data, 0); err != nil {
			t.Fatal(err)
		}
		done, err := e.svc.CompleteUpload(ctx, 1, up.UploadID)
		if err != nil {
			t.Fatal(err)
		}
		return done.File
	}
	run := func(f *protocol.FileInfo) {
		t.Helper()
		var blob []byte
		if err := e.conn.QueryRow("SELECT blob_id FROM files WHERE id = ?", f.ID).Scan(&blob); err != nil {
			t.Fatal(err)
		}
		var tx *sql.Tx
		err := e.svc.thumbnail(ctx, BlobID(blob), false, func() (*sql.Tx, error) {
			var err error
			tx, err = e.conn.BeginTx(ctx, nil)
			return tx, err
		})
		if tx != nil {
			if err == nil {
				err = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	status := func(f *protocol.FileInfo) string {
		info, err := e.svc.Info(ctx, 1, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		return info.ThumbStatus
	}
	outbox := func() (n int) {
		_ = e.conn.QueryRow("SELECT COUNT(*) FROM outbox WHERE kind = 'file.thumbnail'").Scan(&n)
		return n
	}

	pic := encodeImage(t, image.NewGray(image.Rect(0, 0, 1200, 300)), "png")
	asData := upload("图.dat", pic)
	if status(asData) != protocol.FileThumbNone || outbox() != 0 {
		t.Fatalf("不是图片的名称 = %s, %d", status(asData), outbox())
	}
	f := upload("图.png", pic) // 同一内容换成图片的名称：这时才安排
	if status(f) != protocol.FileThumbPending || outbox() != 1 {
		t.Fatalf("图片 = %s, 任务 %d 个", status(f), outbox())
	}
	upload("图2.png", pic) // 已安排过，不再写任务
	run(f)
	run(f) // 重复投递无害
	if status(f) != protocol.FileThumbReady || outbox() != 1 {
		t.Fatalf("生成后 = %s, 任务 %d 个", status(f), outbox())
	}
	row, err := e.svc.access(ctx, 1, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.thumbBlob(ctx, row)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.disk.OpenBlob(b.id, b.wrapped, b.size)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_, _ = r.Copy(&out, 0, b.size)
	_ = r.Close()
	if cfg, err := jpeg.DecodeConfig(&out); err != nil || cfg.Width != 400 || cfg.Height != 100 {
		t.Errorf("缩略图 = %+v, %v", cfg, err)
	}

	broken := upload("坏.gif", []byte("GIF89a 坏的"))
	run(broken)
	if status(broken) != protocol.FileThumbFailed {
		t.Errorf("坏图片 = %s", status(broken))
	}

	// 占内存多的图没有轮到名额时改排到慢队列，这个任务算做完，不占着快队列；普通的图照常生成。
	e.svc.thumbSlot <- struct{}{}
	big, small := upload("大.png", encodeImage(t, image.NewGray(image.Rect(0, 0, 8192, 8191)), "png")), upload("小.png", encodeImage(t, image.NewGray(image.Rect(0, 0, 30, 20)), "png"))
	run(big)
	run(small)
	if status(big) != protocol.FileThumbPending || e.tasks("file.thumbnail_slow") != 1 || status(small) != protocol.FileThumbReady {
		t.Errorf("没有名额时 = %s，慢队列 %d 个；普通的 = %s", status(big), e.tasks("file.thumbnail_slow"), status(small))
	}
	<-e.svc.thumbSlot
	if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
		return e.svc.thumbnail(ctx, e.blobOf(t, big.ID), true, begin)
	}); err != nil || status(big) != protocol.FileThumbReady {
		t.Errorf("慢队列 = %s, %v", status(big), err)
	}

	// 解得太慢的也记为 failed，任务算做完，不再重试。
	e.svc.thumbLimit = 50 * time.Millisecond
	for name, data := range map[string][]byte{"扫描太多.jpg": progressive(64, 64, 400), "太慢.jpg": progressive(8000, 8000, 20)} {
		f := upload(name, data)
		run(f)
		if status(f) != protocol.FileThumbFailed {
			t.Errorf("%s = %s", name, status(f))
		}
	}
}
