package file

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// ticketUserKey 是 gin.Context 里用票据下载时的签发人。
const ticketUserKey = "file.ticket_user"

type ticketUser struct {
	userID   int64
	deviceID string
}

// caller 是当前请求的用户和终端：用票据下载时是票据的签发人。
func (h *Handler) caller(c *gin.Context) (int64, string) {
	if v, ok := c.Get(ticketUserKey); ok {
		t := v.(ticketUser)
		return t.userID, t.deviceID
	}
	return h.who(c)
}

func (h *Handler) userID(c *gin.Context) int64 {
	id, _ := h.caller(c)
	return id
}

// fileID 取路径里的文件 ID；不是正整数时回 not_found。
func (h *Handler) fileID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("file_id"), 10, 64)
	if err != nil || id <= 0 {
		h.fail(c, errFileNotFound())
		return 0, false
	}
	return id, true
}

// ticketOrLogin 是下载的认证：带了 ticket 参数就用票据（取用即作废），否则要求登录。
func (h *Handler) ticketOrLogin(c *gin.Context) {
	ticket := c.Query("ticket")
	if ticket == "" {
		h.requireLogin(c)
		return
	}
	id, ok := h.fileID(c)
	if !ok {
		return
	}
	userID, deviceID, err := h.svc.UseTicket(c.Request.Context(), ticket, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Set(ticketUserKey, ticketUser{userID: userID, deviceID: deviceID})
	c.Next()
}

func (h *Handler) info(c *gin.Context) {
	if id, ok := h.fileID(c); ok {
		f, err := h.svc.Info(c.Request.Context(), h.userID(c), id)
		h.reply(c, http.StatusOK, f, err)
	}
}

func (h *Handler) ticket(c *gin.Context) {
	if id, ok := h.fileID(c); ok {
		userID, deviceID := h.caller(c)
		t, err := h.svc.Ticket(c.Request.Context(), userID, deviceID, id)
		h.reply(c, http.StatusOK, t, err)
	}
}

func (h *Handler) download(c *gin.Context) {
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
	_, byTicket := c.Get(ticketUserKey)
	h.serve(c, f.Name, mainBlob(f), "application/octet-stream", func() {
		h.svc.audit(c.Request.Context(), auditDownload, userID, deviceID, c.ClientIP(), f, byTicket)
	})
}

// blobRef 是要输出的 blob：文件本身，或缩略图等派生的 blob。
type blobRef struct {
	id      BlobID
	wrapped []byte
	size    int64
	etag    string
	data    []byte // 不为空时直接输出它，不读磁盘（文本预览转好编码的内容）
}

// content 是可以按区间输出的内容。
type content interface {
	Copy(w io.Writer, off, n int64) (int64, error)
	io.Closer
}

type memContent []byte

func (m memContent) Copy(w io.Writer, off, n int64) (int64, error) {
	k, err := w.Write(m[off : off+n])
	return int64(k), err
}

func (memContent) Close() error { return nil }

func (s *Service) open(b blobRef) (content, error) {
	if b.data != nil {
		return memContent(b.data), nil
	}
	return s.disk.OpenBlob(b.id, b.wrapped, b.size)
}

// mainBlob 是文件本身的 blob，ETag 是整个文件的 SHA-256。
func mainBlob(f db.GetFileRow) blobRef {
	return blobRef{id: BlobID(f.BlobID), wrapped: f.DekWrapped, size: f.Size,
		etag: `"` + hex.EncodeToString([]byte(f.Sha256.String)) + `"`}
}

// serve 边解密边输出 blob b（files.md「GET /api/v1/files/{file_id}/download」）：支持单段 Range 和 If-Range，
// Range 只解密涉及的 1 MB 分段。name 是文件名，开始输出前调用 started（记操作日志）。
func (h *Handler) serve(c *gin.Context, name string, b blobRef, contentType string, started func()) {
	start, n, partial, ok := parseRange(c.GetHeader("Range"), c.GetHeader("If-Range"), b.etag, b.size)
	if !ok {
		c.Header("Content-Range", fmt.Sprintf("bytes */%d", b.size))
		h.fail(c, fail(http.StatusRequestedRangeNotSatisfiable, protocol.CodeFileRangeNotSatisfiable, "请求的区间超出了文件大小",
			map[string]any{"size": b.size}))
		return
	}
	r, err := h.svc.open(b)
	if err != nil {
		h.fail(c, err)
		return
	}
	defer func() { _ = r.Close() }()
	started()
	hd := c.Writer.Header()
	hd.Set("Content-Type", contentType)
	hd.Set("Content-Disposition", disposition(name))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Length", strconv.FormatInt(n, 10))
	hd.Set("Accept-Ranges", "bytes")
	hd.Set("ETag", b.etag)
	hd.Set("Cache-Control", "no-store")
	status := http.StatusOK
	if partial {
		status = http.StatusPartialContent
		hd.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+n-1, b.size))
	}
	c.Status(status)
	if _, err := r.Copy(c.Writer, start, n); err != nil {
		// 已经开始输出，没法再回错误：少于 Content-Length 的响应体会让客户端发现下载不完整。
		// 解密失败（ErrCorrupt）说明磁盘上的文件被改动或损坏，要查。
		h.log.ErrorContext(c.Request.Context(), "输出文件中断", "blob", b.id.String(), "err", err)
	}
}

// parseRange 解析单段 Range。多段、语法不对、If-Range 对不上时忽略 Range，返回整个文件；
// ok 为 false 表示区间超出文件大小（416）。
func parseRange(rng, ifRange, etag string, size int64) (start, n int64, partial, ok bool) {
	spec, found := strings.CutPrefix(rng, "bytes=")
	if rng == "" || (ifRange != "" && ifRange != etag) || !found || strings.Contains(spec, ",") {
		return 0, size, false, true
	}
	a, b, dash := strings.Cut(strings.TrimSpace(spec), "-")
	from, errA := strconv.ParseUint(a, 10, 63)
	to, errB := strconv.ParseUint(b, 10, 63)
	switch {
	case !dash:
		return 0, size, false, true
	case a == "" && errB == nil: // 最后 to 个字节
		if to == 0 {
			return 0, 0, false, false
		}
		start = max(0, size-int64(to))
		return start, size - start, true, true
	case errA != nil || (b != "" && (errB != nil || to < from)):
		return 0, size, false, true
	case int64(from) >= size:
		return 0, 0, false, false
	}
	end := size - 1
	if b != "" {
		end = min(int64(to), end)
	}
	return int64(from), end - int64(from) + 1, true, true
}

// disposition 是 attachment 的 Content-Disposition：filename 是 ASCII 回退名（其他字符换成下划线），
// filename* 是百分号编码的 UTF-8 原名（RFC 6266、RFC 8187）。
func disposition(name string) string {
	var ascii, enc strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			r = '_'
		}
		ascii.WriteRune(r)
	}
	for _, b := range []byte(name) {
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || strings.IndexByte("!#$&+-.^_`|~", b) >= 0 {
			enc.WriteByte(b)
		} else {
			fmt.Fprintf(&enc, "%%%02X", b)
		}
	}
	return `attachment; filename="` + ascii.String() + `"; filename*=UTF-8''` + enc.String()
}
