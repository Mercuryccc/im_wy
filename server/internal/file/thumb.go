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
	"io"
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
var KindThumbnail = task.Kind{Name: "file.thumbnail", Queue: "file.thumbnail", Summary: thumbSummary}

// KindThumbnailSlow 同 KindThumbnail，排在慢队列里（derive.go）。
var KindThumbnailSlow = task.Kind{Name: "file.thumbnail_slow", Queue: "file.thumbnail_slow", Summary: thumbSummary}

func thumbSummary(p []byte) string {
	var job thumbJob
	_ = json.Unmarshal(p, &job)
	return "blob " + job.Blob
}

// 缩略图的限制。原图太大、像素太多时不生成（记为 failed），免得解码占满内存。
const (
	thumbEdge      = 400
	thumbQuality   = 85
	thumbMaxBytes  = 64 << 20
	thumbMaxPixels = 64 << 20            // 约 6700 万像素，手机的 5000 万像素照片也在内
	thumbMaxWork   = 20 * thumbMaxPixels // 渐进式 JPEG 的扫描次数 × 像素：每次扫描都要走一遍整张图
	thumbDecode    = 20 * time.Second    // 解码一张图的时限，正常的大图几秒就解完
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
	reg.AddQueue(task.QueueConfig{Name: KindThumbnailSlow.Queue, Label: "缩略图（大批）", Concurrency: 1, Timeout: 2 * time.Minute})
	reg.AddQueue(task.QueueConfig{Name: KindExtractText.Queue, Label: "正文抽取", Concurrency: 1, Timeout: 2 * time.Minute})
	reg.AddQueue(task.QueueConfig{Name: KindExtractTextSlow.Queue, Label: "正文抽取（大批）", Concurrency: 1, Timeout: 2 * time.Minute})
	// 技术设计写的是同时最多 2 个；Gotenberg 里的 LibreOffice 一次只转一个，第 2 个的等待时间会算进它的 120 秒，所以两条队列
	// 合起来一次也只转 1 个（officeSlot）。时限里包括等另一条队列正在转的那一个。
	reg.AddQueue(task.QueueConfig{Name: KindPreview.Queue, Label: "文件预览转换", Concurrency: 1, Timeout: 6 * time.Minute})
	reg.AddQueue(task.QueueConfig{Name: KindPreviewSlow.Queue, Label: "文件预览转换（大批）", Concurrency: 1, Timeout: 6 * time.Minute})
	reg.Handle(KindPreview, func(ctx context.Context, t *task.Task) error { return s.handleOffice(ctx, t, false) })
	reg.Handle(KindPreviewSlow, func(ctx context.Context, t *task.Task) error { return s.handleOffice(ctx, t, true) })
	reg.Handle(KindExtractText, s.handleText)
	reg.Handle(KindExtractTextSlow, s.handleText)
	reg.Handle(KindThumbnail, s.handleThumb)
	reg.Handle(KindThumbnailSlow, s.handleThumb)
}

func (s *Service) handleThumb(ctx context.Context, t *task.Task) error {
	var job thumbJob
	if err := t.Decode(&job); err != nil {
		return err
	}
	id, err := hex.DecodeString(job.Blob)
	if err != nil || len(id) != len(BlobID{}) {
		return task.Permanent(fmt.Errorf("file: 缩略图任务的 blob ID 不对：%q", job.Blob))
	}
	return s.thumbnail(ctx, BlobID(id), func() (*sql.Tx, error) { return t.Tx(ctx) })
}

// queueThumb 在事务 q 里给 blob 安排缩略图：名称是能生成缩略图的图片、blob 还是 none 时改为 pending 并写任务，slow 决定进哪条队列。
func (s *Service) queueThumb(ctx context.Context, q *db.Queries, blob BlobID, name string, slow func() bool) error {
	if !slices.Contains(thumbExts, Ext(name)) {
		return nil
	}
	n, err := q.MarkThumbPending(ctx, blob[:])
	if err != nil || n == 0 {
		return err
	}
	kind := KindThumbnail
	if slow() {
		kind = KindThumbnailSlow
	}
	_, err = task.EnqueueTo(ctx, q, kind, thumbJob{Blob: hex.EncodeToString(blob[:])}, s.now())
	return err
}

// badImage 是图片本身的问题（读不出、太大、解码太慢），重试也不会好，缩略图记为 failed。
type badImage struct{ error }

// thumbnail 为 blob 生成缩略图。begin 取任务的事务（由任务框架提交）。blob 已删除或已处理过时什么都不做。
func (s *Service) thumbnail(ctx context.Context, id BlobID, begin func() (*sql.Tx, error)) error {
	b, err := s.q.GetBlob(ctx, id[:])
	if errors.Is(err, sql.ErrNoRows) || (err == nil && b.ThumbStatus != protocol.FileThumbPending) {
		return nil
	} else if err != nil {
		return err
	}
	jpg, err := s.makeThumb(ctx, id, b.DekWrapped, b.Size)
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
func (s *Service) makeThumb(ctx context.Context, id BlobID, wrapped []byte, size int64) ([]byte, error) {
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
	return renderThumb(ctx, buf.Bytes(), s.thumbLimit)
}

// renderThumb 把原图 data 变成 JPEG 缩略图。特制的图能让解码库越界，这时也算图片的问题。
func renderThumb(ctx context.Context, data []byte, limit time.Duration) (_ []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = badImage{fmt.Errorf("解码出错：%v", p)}
		}
	}()
	img, err := decodeImage(ctx, data, limit)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, orient(scaleDown(img, thumbEdge), orientation(data)), &jpeg.Options{Quality: thumbQuality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// decodeImage 在 limit 以内解码图片。图片不行、解得太慢时返回 badImage；ctx 自己到期时返回普通错误，任务会重试。
func decodeImage(ctx context.Context, data []byte, limit time.Duration) (image.Image, error) {
	tooBig := func(w, h int) error {
		if w <= 0 || h <= 0 || int64(w)*int64(h) > thumbMaxPixels {
			return badImage{fmt.Errorf("原图 %d×%d 像素，超过上限", w, h)}
		}
		return nil
	}
	scans := JPEGScans(data)
	if scans > MaxJPEGScans {
		return nil, badImage{fmt.Errorf("JPEG 扫描 %d 次以上，超过上限", scans)}
	}
	frames, clash := webpFrames(data)
	if clash {
		return nil, badImage{errors.New("WebP 的画布和帧大小不同")}
	}
	for _, d := range frames { // 解码器按帧的宽高分配内存，DecodeConfig 给的却是画布的
		if err := tooBig(d.X, d.Y); err != nil {
			return nil, err
		}
	}
	dctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cfg, _, err := image.DecodeConfig(ctxReader{dctx, bytes.NewReader(data)})
	if err == nil {
		if err := tooBig(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		if int64(scans)*int64(cfg.Width)*int64(cfg.Height) > thumbMaxWork {
			return nil, badImage{fmt.Errorf("JPEG 的 %d×%d 像素扫描 %d 次，超过上限", cfg.Width, cfg.Height, scans)}
		}
		var img image.Image
		if img, _, err = image.Decode(ctxReader{dctx, bytes.NewReader(data)}); err == nil {
			return img, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, badImage{err}
}

// ctxReader 在 ctx 到期以后不再读出内容，让解码器停下来（解码器自己不看 ctx，每次读几 KB）。
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// MaxJPEGScans 是渐进式 JPEG 最多几次扫描，常见的编码器不超过几十次。
const MaxJPEGScans = 100

// JPEGScans 数 JPEG 主图里有几次扫描（SOS 段），超过 MaxJPEGScans 就不再往下数；不是 JPEG 时为 0。
// 段按长度跳过、到 EOI 为止：EXIF 里的小图、动态照片附在后面的视频里都可能有同样的两个字节。
func JPEGScans(data []byte) (n int) {
	if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
		return 0
	}
	for p := 2; n <= MaxJPEGScans; {
		k := bytes.IndexByte(data[p:], 0xff)
		if k < 0 || p+k+1 >= len(data) {
			break
		}
		p += k + 1
		switch m := data[p]; {
		case m == 0xff: // 填充，下一个字节再看
			continue
		case m == 0xd9: // EOI
			return n
		case m == 0, m == 1, m >= 0xd0 && m <= 0xd8: // 图像数据里的 0xff、没有长度的标记
			p++
			continue
		case m == 0xda:
			n++
		}
		if p+3 > len(data) {
			break
		}
		if p += 1 + int(binary.BigEndian.Uint16(data[p+1:])); p > len(data) {
			break
		}
	}
	return n
}

// webpFrames 读出 WebP 里每一帧自己写的宽高；不是 WebP 时为空。clash 是标明有透明、有损的帧和画布大小不同：
// 解码器按画布分配透明层、按帧返回图像，取像素时会越界。
func webpFrames(data []byte) (out []image.Point, clash bool) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil, false
	}
	var canvas image.Point // 没有透明时为 0
	for p := 12; p+8 <= len(data); {
		kind, n := string(data[p:p+4]), int64(binary.LittleEndian.Uint32(data[p+4:]))
		b := data[p+8:]
		switch {
		case kind == "VP8X" && len(b) >= 10 && b[0]&0x10 != 0: // 1 字节标志、3 字节保留，画布的宽高减 1 各 3 字节
			canvas = image.Pt(int(b[4])|int(b[5])<<8|int(b[6])<<16, int(b[7])|int(b[8])<<8|int(b[9])<<16).Add(image.Pt(1, 1))
		case kind == "VP8 " && len(b) >= 10: // 3 字节帧头、3 字节起始码，宽高各 14 位
			frame := image.Pt(int(binary.LittleEndian.Uint16(b[6:])&0x3fff), int(binary.LittleEndian.Uint16(b[8:])&0x3fff))
			out, clash = append(out, frame), clash || canvas.X > 0 && canvas != frame
		case kind == "VP8L" && len(b) >= 5: // 1 字节签名，宽高减 1 各 14 位
			v := binary.LittleEndian.Uint32(b[1:])
			out = append(out, image.Pt(int(v&0x3fff)+1, int(v>>14&0x3fff)+1))
		}
		if n += n & 1; n > int64(len(b)) {
			break
		}
		p += 8 + int(n)
	}
	return out, clash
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
