package search

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const (
	queryMax = 100 // 关键词最多 100 字
	pageMax  = 50  // 每页默认、最多 50 条
)

// rate 是每人每秒 5 次，几个搜索接口合计。
var rate = ratelimit.Rule{Name: "search", Limit: kv.Limit{Count: 5, Per: time.Second}}

// Handler 是 /api/v1/search 的 HTTP 层：只做参数校验和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	userID       func(*gin.Context) int64
	rl           *ratelimit.Limiter
	log          *slog.Logger
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，userID 从请求上下文取当前用户（都由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, userID func(*gin.Context) int64) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, userID: userID, log: svc.log}
}

// SetLimiter 接上频率限制；不设时不限制。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	byUser := func(c *gin.Context) string { return strconv.FormatInt(h.userID(c), 10) }
	g := r.Group("/api/v1/search", h.requireLogin, h.rl.By(rate, byUser))
	g.GET("/messages", h.messages)
	g.GET("/files", h.files)
	g.GET("/notices", h.notices)
}

func (h *Handler) messages(c *gin.Context) {
	p := params{c: c, bad: map[string]string{}}
	conv, sender, cond := p.id("conv_id"), p.id("sender_id"), p.condition()
	if len(p.bad) > 0 {
		h.fail(c, invalidFields(p.bad))
		return
	}
	resp, err := h.svc.Messages(c.Request.Context(), h.userID(c), conv, sender, cond)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) files(c *gin.Context) {
	p := params{c: c, bad: map[string]string{}}
	conv, sender, space, cond := p.id("conv_id"), p.id("sender_id"), p.id("space_id"), p.condition()
	only := func(name string) { // 只能和另一种 scope 一起用的参数
		if c.Query(name) != "" {
			p.bad[name] = "not_allowed"
		}
	}
	scope := c.Query("scope")
	switch scope {
	case protocol.SearchFileScopeChat:
		only("space_id")
	case protocol.SearchFileScopeSpace:
		only("conv_id")
		only("sender_id")
	case "":
		p.bad["scope"] = "required"
	default:
		p.bad["scope"] = "invalid"
	}
	if len(p.bad) > 0 {
		h.fail(c, invalidFields(p.bad))
		return
	}
	var resp *protocol.SearchFilesResponse
	var err error
	if scope == protocol.SearchFileScopeChat {
		resp, err = h.svc.Files(c.Request.Context(), h.userID(c), conv, sender, cond)
	} else {
		resp, err = h.svc.SpaceFiles(c.Request.Context(), h.userID(c), space, cond)
	}
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) notices(c *gin.Context) {
	p := params{c: c, bad: map[string]string{}}
	cond := p.condition()
	if len(p.bad) > 0 {
		h.fail(c, invalidFields(p.bad))
		return
	}
	resp, err := h.svc.Notices(c.Request.Context(), h.userID(c), cond)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) fail(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		if v, ok := e.Body.Details["retry_after"].(int); ok {
			c.Header("Retry-After", strconv.Itoa(v))
		}
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	var fe *file.Error // 文件库的错误，如空间不存在
	if errors.As(err, &fe) {
		httpapi.WriteError(c, fe.Status, fe.Body)
		return
	}
	if httpapi.ClientGone(c, err) {
		return
	}
	h.log.ErrorContext(c.Request.Context(), "search request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}

// params 读查询参数，不对的字段记进 bad。
type params struct {
	c   *gin.Context
	bad map[string]string
}

func (p params) condition() condition {
	c := condition{q: strings.TrimSpace(clean(p.c.Query("q"))), from: p.time("from"), to: p.time("to"),
		sort: p.c.DefaultQuery("sort", protocol.SearchSortTime), limit: pageMax, cursor: p.c.Query("cursor")}
	switch {
	case c.q == "":
		p.bad["q"] = "required"
	case utf8.RuneCountInString(c.q) > queryMax:
		p.bad["q"] = "too_long"
	}
	if c.sort != protocol.SearchSortTime && c.sort != protocol.SearchSortRelevance {
		p.bad["sort"] = "invalid"
	}
	if v := p.c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > pageMax {
			p.bad["limit"] = "out_of_range"
		}
		c.limit = n
	}
	return c
}

func (p params) time(name string) *time.Time {
	v := p.c.Query(name)
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		p.bad[name] = "invalid"
		return nil
	}
	t = t.UTC()
	return &t
}

func (p params) id(name string) int64 {
	v := p.c.Query(name)
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		p.bad[name] = "invalid"
	}
	return n
}
