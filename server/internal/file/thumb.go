package file

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"slices"
	"time"

	_ "golang.org/x/image/bmp" // 注册解码器
	_ "golang.org/x/image/webp"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 缩略图（files.md「GET /api/v1/files/{file_id}/thumbnail」，技术设计「缩略图与预览」）：
// 建文件记录时，名称是 JPG、PNG、GIF、WebP、BMP 的，blob 的 thumb_status 从 none 改为 pending，在同一事务里写任务；
// im-worker 解密原图（GIF 取第一帧），按 EXIF 方向转正，缩到最长边 400 像素（小图不放大），透明处填白色，存成 JPEG 派生 blob。
// WebP、BMP 用 golang.org/x/image 解码；动图 WebP 它解不了，记为 failed。

// KindThumbnail 是生成缩略图的任务。
var KindThumbnail = task.Kind{Name: "file.thumbnail", Queue: "file.thumbnail", Summary: func(p []byte) string {
	var job thumbJob
	_ = json.Unmarshal(p, &job)
	return "blob " + job.Blob
}}

// 缩略图的限制。原图太大、像素太多时不生成（记为 failed），免得解码占满内存。
const (
	thumbEdge      = 400
	thumbQuality   = 85
	thumbMaxBytes  = 64 << 20
	thumbMaxPixels = 64 << 20 // 约 6700 万像素，手机的 5000 万像素照片也在内
)

var thumbExts = []string{"jpg", "jpeg", "png", "gif", "webp", "bmp"}

type thumbJob struct {
	Blob string `json:"blob"` // blob ID，32 位十六进制
}

// RegisterTasks 登记文件模块的异步任务和定时任务：im-worker 消费，im-server 统计队列。
func (s *Service) RegisterTasks(reg *task.Registry) {
	reg.AddJob(task.Job{Kind: jobUploads, Label: "清理过期的上传", At: uploadsAt, Run: s.cleanUploads})
	reg.AddJob(task.Job{Kind: protocol.MonitorJobBlobGC, Label: "回收没有引用的文件", At: gcAt, Run: s.collect})
	reg.AddQueue(task.QueueConfig{Name: KindThumbnail.Queue, Label: "缩略图", Concurrency: 2, Timeout: 2 * time.Minute})
	reg.AddQueue(task.QueueConfig{Name: KindExtractText.Queue, Label: "正文抽取", Concurrency: 1, Timeout: 2 * time.Minute})
	// 技术设计写的是同时最多 2 个；Gotenberg 里的 LibreOffice 一次只转一个，第 2 个的等待时间会算进它的 120 秒，所以只用 1 个。
	reg.AddQueue(task.QueueConfig{Name: KindPreview.Queue, Label: "文件预览转换", Concurrency: 1, Timeout: 4 * time.Minute})
	reg.Handle(KindPreview, s.handleOffice)
	reg.Handle(KindExtractText, s.handleText)
	reg.Handle(KindThumbnail, func(ctx context.Context, t *task.Task) error {
		var job thumbJob
		if err := t.Decode(&job); err != nil {
			return err
		}
		id, err := hex.DecodeString(job.Blob)
		if err != nil || len(id) != len(BlobID{}) {
			return task.Permanent(fmt.Errorf("file: 缩略图任务的 blob ID 不对：%q", job.Blob))
		}
		return s.thumbnail(ctx, BlobID(id), func() (*sql.Tx, error) { return t.Tx(ctx) })
	})
}

// queueThumb 在事务 tx 里给 blob 安排缩略图：名称是能生成缩略图的图片、blob 还是 none 时改为 pending 并写任务。
func (s *Service) queueThumb(ctx context.Context, tx *sql.Tx, blob BlobID, name string) error {
	if !slices.Contains(thumbExts, Ext(name)) {
		return nil
	}
	n, err := s.q.WithTx(tx).MarkThumbPending(ctx, blob[:])
	if err != nil || n == 0 {
		return err
	}
	_, err = task.Enqueue(ctx, tx, KindThumbnail, thumbJob{Blob: hex.EncodeToString(blob[:])}, s.now())
	return err
}

// badImage 是图片本身的问题（读不出、太大），重试也不会好，缩略图记为 failed。
type badImage struct{ error }

// thumbnail 为 blob 生成缩略图。begin 取任务的事务（由任务框架提交）。blob 已删除或已处理过时什么都不做。
func (s *Service) thumbnail(ctx context.Context, id BlobID, begin func() (*sql.Tx, error)) error {
	b, err := s.q.GetBlob(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) || (err == nil && b.ThumbStatus != protocol.FileThumbPending) {
		return nil
	} else if err != nil {
		return err
	}
	jpg, err := s.makeThumb(id, b.DekWrapped, b.Size)
	var bad badImage
	if err != nil && !errors.As(err, &bad) {
		return err
	}
	tx, txErr := begin()
	if txErr != nil {
		return txErr
	}
	q := s.q.WithTx(tx)
	if status, err := q.LockThumb(ctx, id[:]); err != nil || status != protocol.FileThumbPending {
		return err // 期间被别的任务处理了
	}
	if bad.error != nil {
		s.log.WarnContext(ctx, "thumbnail failed", "blob", hex.EncodeToString(id[:]), "err", bad.error)
		return q.SetThumb(ctx, db.SetThumbParams{ThumbStatus: protocol.FileThumbFailed, ID: id[:]})
	}
	thumb, wrapped, err := s.disk.PutBlob(jpg)
	if err != nil {
		return err
	}
	err = q.InsertBlob(ctx, db.InsertBlobParams{ID: thumb[:], Size: int64(len(jpg)), DekWrapped: wrapped,
		ThumbStatus: protocol.FileThumbNone, CreatedAt: s.now().UTC()})
	if err == nil {
		err = q.SetThumb(ctx, db.SetThumbParams{ThumbStatus: protocol.FileThumbReady, ThumbBlobID: sql.NullString{String: string(thumb[:]), Valid: true}, ID: id[:]})
	}
	if err != nil {
		return errors.Join(err, s.disk.RemoveBlob(thumb))
	}
	return nil
}

// makeThumb 解密原图并生成 JPEG 缩略图。
func (s *Service) makeThumb(id BlobID, wrapped []byte, size int64) ([]byte, error) {
	if size > thumbMaxBytes {
		return nil, badImage{fmt.Errorf("原图 %d 字节，超过 %d", size, thumbMaxBytes)}
	}
	r, err := s.disk.OpenBlob(id, wrapped, size)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Grow(int(size))
	_, err = r.Copy(&buf, 0, size)
	if err = errors.Join(err, r.Close()); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, badImage{err}
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > thumbMaxPixels {
		return nil, badImage{fmt.Errorf("原图 %d×%d 像素，超过上限", cfg.Width, cfg.Height)}
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, badImage{err}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, orient(scaleDown(img, thumbEdge), orientation(data)), &jpeg.Options{Quality: thumbQuality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// scaleDown 把 src 缩到最长边不超过 edge（不放大），透明处按白底合成。每个目标像素取它覆盖的源区域里
// 最多 4×4 个均匀分布的采样点求平均：大图也只取约 200 万个点，质量够缩略图用。
func scaleDown(src image.Image, edge int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if w > edge || h > edge {
		if w >= h {
			dw, dh = edge, max(1, h*edge/w)
		} else {
			dw, dh = max(1, w*edge/h), edge
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	samples := func(lo, hi int) []int { // [lo, hi) 里最多 4 个均匀分布的点
		n := min(4, hi-lo)
		out := make([]int, n)
		for k := range out {
			out[k] = lo + (2*k+1)*(hi-lo)/(2*n)
		}
		return out
	}
	for y := range dh {
		ys := samples(y*h/dh, (y+1)*h/dh)
		for x := range dw {
			xs := samples(x*w/dw, (x+1)*w/dw)
			var sum [3]uint32
			for _, sy := range ys {
				for _, sx := range xs {
					r, g, bl, a := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA() // 预乘过 alpha，加上 1-alpha 的白色
					sum[0] += r + 0xffff - a
					sum[1] += g + 0xffff - a
					sum[2] += bl + 0xffff - a
				}
			}
			n := uint32(len(ys) * len(xs)) //nolint:gosec // 最多 16
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = uint8(sum[0]/n>>8), uint8(sum[1]/n>>8), uint8(sum[2]/n>>8), 0xff //nolint:gosec // 每个分量不超过 0xffff
		}
	}
	return dst
}

// orientation 读 JPEG 里 EXIF 的方向（1–8）；不是 JPEG、没有或读不出时为 1。
func orientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for p := 2; p+4 <= len(data) && data[p] == 0xff; {
		marker, n := data[p+1], int(binary.BigEndian.Uint16(data[p+2:]))
		if marker == 0xda || n < 2 || p+2+n > len(data) { // 到了图像数据
			return 1
		}
		if seg := data[p+4 : p+2+n]; marker == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return exifOrientation(seg[6:])
		}
		p += 2 + n
	}
	return 1
}

// exifOrientation 在 TIFF 结构的第一个 IFD 里找方向标签 0x0112。
func exifOrientation(t []byte) int {
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	for i := range int(bo.Uint16(t[off:])) {
		e := off + 2 + 12*i
		if e+12 > len(t) {
			break
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			break
		}
	}
	return 1
}

// orient 按 EXIF 方向把图转正：2 左右翻转，3 转 180 度，4 上下翻转，5 沿主对角线翻转，6 顺时针转 90 度，
// 7 沿副对角线翻转，8 逆时针转 90 度。
func orient(src *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	ow, oh := w, h
	if o >= 5 {
		ow, oh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := range oh {
		for x := range ow {
			sx, sy := x, y
			switch o {
			case 2:
				sx = w - 1 - x
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sy = h - 1 - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			dst.SetRGBA(x, y, src.RGBAAt(sx, sy))
		}
	}
	return dst
}
