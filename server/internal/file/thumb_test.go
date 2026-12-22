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
	"testing"

	"golang.org/x/image/bmp"

	"im/server/internal/protocol"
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

// 不连数据库：从加密存储读出原图生成缩略图。
func TestMakeThumb(t *testing.T) {
	s := New(Config{Disk: testDisk(t)})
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
		{"坏的", []byte("not an image"), 0, 0, true},
	} {
		id, wrapped, err := s.disk.PutBlob(c.data)
		if err != nil {
			t.Fatal(err)
		}
		jpg, err := s.makeThumb(id, wrapped, int64(len(c.data)))
		var bad badImage
		if c.broken {
			if !errors.As(err, &bad) {
				t.Errorf("%s = %v，应为 badImage", c.name, err)
			}
			continue
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(jpg))
		if err != nil || format != "jpeg" || cfg.Width != c.w || cfg.Height != c.h {
			t.Errorf("%s = %s %d×%d, %v", c.name, format, cfg.Width, cfg.Height, err)
		}
	}
	if _, err := s.makeThumb(BlobID{}, nil, thumbMaxBytes+1); !errors.As(err, new(badImage)) {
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
		err := e.svc.thumbnail(ctx, BlobID(blob), func() (*sql.Tx, error) {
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
}
