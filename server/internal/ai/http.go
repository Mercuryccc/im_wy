package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

const bodyMax = 256 << 10 // JSON 请求体上限

// Handler 是 AI 助手的 HTTP 层：只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc      *Service
	login    gin.HandlerFunc
	sysadmin []gin.HandlerFunc
	user     func(*gin.Context) auth.Principal
}

// NewHandler 返回 Handler：login 检查登录，sysadmin 只放行系统管理员（admin.Handler.SysadminOnly），user 从请求上下文取当前用户（auth.CurrentPrincipal）。
func NewHandler(svc *Service, login gin.HandlerFunc, sysadmin []gin.HandlerFunc, user func(*gin.Context) auth.Principal) *Handler {
	return &Handler{svc: svc, login: login, sysadmin: sysadmin, user: user}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	u := r.Group("/api/v1/ai", h.login)
	u.GET("/status", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) { return h.svc.Status(c.Request.Context(), who.UserID) }))
	u.GET("/models", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return h.svc.Models(c.Request.Context(), who.UserID, c.Query("feature"))
	}))
	u.POST("/chat/regenerate", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AIRegenerateRequest) (any, error) {
			return h.svc.Regenerate(c.Request.Context(), who.UserID, req)
		})
	}))
	u.POST("/summary", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AISummaryRequest) (any, error) {
			return h.svc.Summarize(c.Request.Context(), who, req)
		})
	}))
	u.POST("/writing", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AIWritingRequest) (any, error) { return h.svc.Write(c.Request.Context(), who, req) })
	}))
	u.POST("/kb/ask", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AIKBAskRequest) (any, error) { return h.svc.AskKB(c.Request.Context(), who, req) })
	}))
	u.GET("/tasks/:task_id", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return h.svc.Task(c.Request.Context(), who.UserID, c.Param("task_id"))
	}))
	u.POST("/tasks/:task_id/stop", h.handle(http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return h.svc.StopTask(c.Request.Context(), who.UserID, c.Param("task_id"))
	}))

	g := r.Group("/api/v1/admin/ai", h.sysadmin...)
	handle := func(method, path string, status int, fn func(c *gin.Context, who Actor) (any, error)) {
		g.Handle(method, path, h.handle(status, fn))
	}
	handle(http.MethodGet, "/providers", http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.Providers(c.Request.Context()) })
	handle(http.MethodPost, "/providers", http.StatusCreated, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AIProviderCreateRequest) (any, error) {
			return h.svc.CreateProvider(c.Request.Context(), who, req)
		})
	})
	handle(http.MethodPatch, "/providers/:id", http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AIProviderUpdateRequest) (any, error) {
			return h.svc.UpdateProvider(c.Request.Context(), who, pathID(c), req)
		})
	})
	handle(http.MethodDelete, "/providers/:id", http.StatusNoContent, func(c *gin.Context, who Actor) (any, error) {
		return nil, h.svc.DeleteProvider(c.Request.Context(), who, pathID(c))
	})
	handle(http.MethodPost, "/providers/:id/test", http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return h.svc.TestProvider(c.Request.Context(), who, pathID(c))
	})
	handle(http.MethodGet, "/routes", http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.Routes(c.Request.Context()) })
	handle(http.MethodPut, "/routes/:feature", http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AIRouteUpdateRequest) (any, error) {
			return h.svc.SetRoute(c.Request.Context(), who, c.Param("feature"), req)
		}, "allow_public")
	})
	handle(http.MethodGet, "/settings", http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.AdminSettings(c.Request.Context()) })
	handle(http.MethodPut, "/settings", http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AISettingsUpdateRequest) (any, error) {
			return h.svc.SetSettings(c.Request.Context(), who, req)
		}, "proxy_url")
	})
	handle(http.MethodPost, "/public/enable", http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AIPublicEnableRequest) (any, error) {
			return h.svc.EnablePublic(c.Request.Context(), who, req)
		})
	})
	handle(http.MethodPost, "/public/disable", http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return h.svc.DisablePublic(c.Request.Context(), who)
	})
	usage := func(fn func(ctx context.Context, q protocol.AIUsageQuery) (any, error)) func(c *gin.Context, _ Actor) (any, error) {
		return func(c *gin.Context, _ Actor) (any, error) {
			q, err := usageQuery(c)
			if err != nil {
				return nil, err
			}
			return fn(c.Request.Context(), q)
		}
	}
	handle(http.MethodGet, "/usage", http.StatusOK, usage(func(ctx context.Context, q protocol.AIUsageQuery) (any, error) { return h.svc.Usage(ctx, q) }))
	handle(http.MethodGet, "/usage/overview", http.StatusOK, usage(func(ctx context.Context, q protocol.AIUsageQuery) (any, error) { return h.svc.UsageOverview(ctx, q) }))
	handle(http.MethodGet, "/usage/daily", http.StatusOK, usage(func(ctx context.Context, q protocol.AIUsageQuery) (any, error) { return h.svc.UsageDaily(ctx, q) }))
	g.GET("/usage/export", h.exportUsage)
	handle(http.MethodGet, "/metrics", http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.Metrics(c.Request.Context()) })
	handle(http.MethodGet, "/sensitive-words", http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.SensitiveWords(c.Request.Context()) })
	handle(http.MethodPut, "/sensitive-words", http.StatusOK, func(c *gin.Context, who Actor) (any, error) {
		return bind(c, func(req protocol.AISensitiveWordsUpdateRequest) (any, error) {
			return h.svc.SetSensitiveWords(c.Request.Context(), who, req.Custom)
		}, "custom")
	})
}

func (h *Handler) handle(status int, fn func(c *gin.Context, who Actor) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		p := h.user(c)
		v, err := fn(c, Actor{UserID: p.UserID, DeviceID: p.DeviceID, IP: c.ClientIP()})
		switch {
		case err != nil:
			writeError(c, err)
		case status == http.StatusNoContent:
			c.Status(status)
		default:
			c.JSON(status, v)
		}
	}
}

func usageQuery(c *gin.Context) (q protocol.AIUsageQuery, err error) {
	if c.ShouldBindQuery(&q) != nil {
		err = invalidFields(map[string]string{"limit": "invalid"}) // 只有它不是文字
	}
	return q, err
}

func (h *Handler) exportUsage(c *gin.Context) {
	q, err := usageQuery(c)
	if err != nil {
		writeError(c, err)
		return
	}
	name, body, err := h.svc.ExportUsage(c.Request.Context(), Actor{UserID: h.user(c).UserID, IP: c.ClientIP()}, q)
	if err != nil {
		writeError(c, err)
		return
	}
	c.Header("Content-Disposition", httpapi.Attachment(name))
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, xlsx.MIME, body)
}

// pathID 取路径里的 ID；不是数字时为 0，按不存在处理。
func pathID(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	return id
}

// bind 解析 JSON 请求体再执行 fn，忽略未知字段；required 是漏了会被当成关闭、清空的字段，必须出现。
func bind[T any](c *gin.Context, fn func(req T) (any, error), required ...string) (any, error) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, bodyMax))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求内容太大", nil)
	}
	var req T
	given := map[string]json.RawMessage{}
	if err != nil || json.Unmarshal(body, &req) != nil || json.Unmarshal(body, &given) != nil {
		return nil, invalidFields(map[string]string{"body": "invalid_json"})
	}
	for _, f := range required {
		if raw := given[f]; raw == nil || string(raw) == "null" {
			return nil, invalidFields(map[string]string{f: "required"})
		}
	}
	return fn(req)
}

func writeError(c *gin.Context, err error) {
	if e := asError(err); e != nil {
		if v, ok := e.Body.Details["retry_after"].(int); ok && e.Status == http.StatusTooManyRequests {
			c.Header("Retry-After", strconv.Itoa(v))
		}
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	if httpapi.ClientGone(c, err) {
		return
	}
	slog.ErrorContext(c.Request.Context(), "ai request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}
