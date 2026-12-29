package file

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// 分块上传的并发限制（files.md「频率限制」）：每人同时最多 6 个分块请求（够两个文件各 3 路并发）；
// 一个请求最长占名额 5 分钟，慢网下传一块超过它时名额提前释放。
const (
	chunkConcurrency = 6
	doneConcurrency  = 6 // 完成上传和秒传应答：拼一个大文件要几秒，一直占着一条数据库连接
	openConcurrency  = 6 // 创建和取消上传：同一个上传正在完成时要等它
	chunkHold        = 5 * time.Minute
	maxBodyBytes     = 16 << 10 // JSON 请求体上限
)

// Handler 是 /api/v1/files 的 HTTP 层（docs/api/http/files.md）：只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	who          func(*gin.Context) (userID int64, deviceID string, sessionID []byte)
	rl           *ratelimit.Limiter
	log          *slog.Logger
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，who 从请求上下文取当前用户、终端和会话（都由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, who func(*gin.Context) (int64, string, []byte)) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, who: who, log: svc.log}
}

// SetLimiter 接上按 Redis 计数的并发限制；不设时不限制。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	byUser := func(c *gin.Context) string { return strconv.FormatInt(h.userID(c), 10) }
	// 下载可以用票据代替登录（浏览器原生下载带不了请求头），不放进要求登录的组
	r.GET("/api/v1/files/:file_id/download", h.ticketOrLogin, h.download)
	g := r.Group("/api/v1/files", h.requireLogin)
	g.GET("/policy", h.policy)
	open := h.rl.ConcurrentBy("file.session", openConcurrency, time.Minute, byUser)
	g.POST("/uploads", open, h.createUpload)
	g.GET("/uploads/:upload_id", h.getUpload)
	done := h.rl.ConcurrentBy("file.complete", doneConcurrency, chunkHold, byUser)
	g.POST("/uploads/:upload_id/proof", done, h.proof)
	g.PUT("/uploads/:upload_id/chunks/:index", httpapi.BodyWithin(httpapi.UploadTimeout), h.rl.ConcurrentBy("file.chunk", chunkConcurrency, chunkHold, byUser), h.chunk)
	g.POST("/uploads/:upload_id/complete", done, h.complete)
	g.DELETE("/uploads/:upload_id", open, h.cancel)
	g.GET("/:file_id", h.info)
	g.POST("/:file_id/download-ticket", h.ticket)
	g.GET("/:file_id/thumbnail", h.thumbnail)
	g.GET("/:file_id/preview", h.preview)
	g.GET("/:file_id/preview/content", h.previewContent)
	h.registerStickers(r)
}

// fail 写失败响应：业务错误按它的状态和错误码；其他错误记服务日志后回 500 internal。
func (h *Handler) fail(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		if v, ok := e.Body.Details["retry_after"].(int); ok && e.Status == http.StatusTooManyRequests {
			c.Header("Retry-After", strconv.Itoa(v))
		}
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	if httpapi.ClientGone(c, err) {
		return
	}
	h.log.ErrorContext(c.Request.Context(), "files request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}

func (h *Handler) reply(c *gin.Context, status int, v any, err error) {
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(status, v)
}

// bindJSON 读请求体：太大回 413 payload_too_large，不是合法 JSON 回 400 invalid_request。
func (h *Handler) bindJSON(c *gin.Context, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		h.fail(c, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求内容太大", nil))
	case err != nil:
		h.fail(c, invalid("body", "unreadable"))
	case json.Unmarshal(body, v) != nil:
		h.fail(c, invalid("body", "invalid_json"))
	default:
		return true
	}
	return false
}

func (h *Handler) policy(c *gin.Context) {
	p, err := h.svc.Policy(c.Request.Context())
	h.reply(c, http.StatusOK, protocol.FilePolicyResponse{MaxFileSize: p.MaxFileSize, TypeRule: p.TypeRule,
		Extensions: p.Extensions, ChunkSize: ChunkSize, UploadParallel: UploadParallel}, err)
}

func (h *Handler) createUpload(c *gin.Context) {
	var req protocol.UploadCreateRequest
	if !h.bindJSON(c, &req) {
		return
	}
	up, created, err := h.svc.CreateUpload(c.Request.Context(), h.userID(c), req)
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	h.reply(c, status, up, err)
}

func (h *Handler) getUpload(c *gin.Context) {
	up, err := h.svc.GetUpload(c.Request.Context(), h.userID(c), c.Param("upload_id"))
	h.reply(c, http.StatusOK, up, err)
}

func (h *Handler) proof(c *gin.Context) {
	var req protocol.UploadProofRequest
	if !h.bindJSON(c, &req) {
		return
	}
	up, err := h.svc.Proof(c.Request.Context(), h.userID(c), c.Param("upload_id"), req)
	h.reply(c, http.StatusOK, up, err)
}

// chunk 收一个分块：请求体是块的原始字节，不是 JSON。
func (h *Handler) chunk(c *gin.Context) {
	index, err := strconv.ParseInt(c.Param("index"), 10, 64)
	if err != nil {
		h.fail(c, invalid("index", "out_of_range"))
		return
	}
	resp, err := h.svc.UploadChunk(c.Request.Context(), h.userID(c), c.Param("upload_id"), index,
		c.GetHeader(protocol.UploadChunkSHA256Header), c.Request.ContentLength, c.Request.Body)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) complete(c *gin.Context) {
	up, err := h.svc.CompleteUpload(c.Request.Context(), h.userID(c), c.Param("upload_id"))
	h.reply(c, http.StatusOK, up, err)
}

func (h *Handler) cancel(c *gin.Context) {
	if err := h.svc.CancelUpload(c.Request.Context(), h.userID(c), c.Param("upload_id")); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
