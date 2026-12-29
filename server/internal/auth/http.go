package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const (
	refreshCookie     = "im_rt"
	refreshCookiePath = "/api/v1/auth/refresh"
	maxBodyBytes      = 64 << 10 // 登录、注册等请求体的上限
	ctxPrincipal      = "auth.principal"
)

// Handler 是 /api/v1/auth 的 HTTP 层：只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc *Service
	log *slog.Logger
	rl  *ratelimit.Limiter
}

// NewHandler 返回 Handler。
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc, log: svc.log} }

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// 频率限制（docs/api/http/auth.md「频率限制」）；同一行的接口共用一个计数。
var (
	LimitLogin        = ratelimit.PerMinute("auth.login", 20)
	limitRefresh      = ratelimit.PerMinute("auth.refresh", 10)
	limitPassword     = ratelimit.PerMinute("auth.password", 5)
	limitDeviceLogout = ratelimit.PerMinute("auth.device_logout", 10)
	limitRegister     = ratelimit.PerHour("auth.register", 10)
	limitRegisterEdit = ratelimit.PerMinute("auth.register_status", 10)
	limitPublicRead   = ratelimit.PerMinute("auth.public_read", 60)
)

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	byUser := func(c *gin.Context) string { return strconv.FormatInt(CurrentPrincipal(c).UserID, 10) }
	g := r.Group("/api/v1/auth")
	g.POST("/login", h.rl.ByIP(LimitLogin), h.login)
	g.POST("/refresh", h.refresh) // 按设备计数，读了请求体才知道，在 refresh 里检查
	g.POST("/logout", h.logout)
	g.GET("/password-policy", h.rl.ByIP(limitPublicRead), h.passwordPolicy)
	g.GET("/me", h.RequireLogin(true), h.me)
	g.POST("/password", h.RequireLogin(true), h.rl.By(limitPassword, byUser), h.changePassword)
	g.GET("/devices", h.RequireLogin(false), h.devices)
	g.POST("/devices/:device_id/logout", h.RequireLogin(false), h.rl.By(limitDeviceLogout, byUser), h.logoutDevice)
	g.POST("/logout-others", h.RequireLogin(false), h.rl.By(limitDeviceLogout, byUser), h.logoutOthers)
	g.GET("/register/departments", h.rl.ByIP(limitPublicRead), h.registerDepts)
	g.POST("/register", h.rl.ByIP(limitRegister), h.register)
	g.POST("/register/status", h.rl.ByIP(limitRegisterEdit), h.registerStatus)
	g.PUT("/register", h.rl.ByIP(limitRegisterEdit), h.registerUpdate)
}

// refreshSubject 是刷新接口的计数对象：刷新令牌里的会话 ID（一个终端一个会话），令牌格式不对时用来源 IP。
func refreshSubject(token, ip string) string {
	if id, _, ok := parseRefreshToken(token); ok {
		return "s:" + b64.EncodeToString(id)
	}
	return "ip:" + ip
}

// RequireLogin 校验 Authorization 头里的访问令牌，把身份放进请求上下文（用 CurrentPrincipal 取）。
// allowMustChange 为 false 时，必须先改密的账号返回 403 password_change_required（docs/api/http/auth.md「首次登录强制改密」）。
// 其他模块需要登录的路由也用它。
func (h *Handler) RequireLogin(allowMustChange bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, err := h.svc.Authenticate(c.Request.Context(), bearer(c))
		if err == nil && p.MustChangePassword && !allowMustChange {
			err = errPasswordChangeRequired()
		}
		if err != nil {
			h.fail(c, err)
			return
		}
		c.Set(ctxPrincipal, p)
		httpapi.SetUser(c, p.UserID)
		c.Next()
	}
}

// CurrentPrincipal 返回 RequireLogin 放进上下文的身份。
func CurrentPrincipal(c *gin.Context) Principal {
	return c.MustGet(ctxPrincipal).(Principal)
}

func bearer(c *gin.Context) string {
	token, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	return token
}

// fail 写失败响应：业务错误按它的状态和错误码；其他错误记服务日志后回 500 internal，不把细节给客户端。
func (h *Handler) fail(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	if httpapi.ClientGone(c, err) {
		return
	}
	h.log.ErrorContext(c.Request.Context(), "auth request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}

// readBody 读出请求体，最多 maxBodyBytes。
func (h *Handler) readBody(c *gin.Context) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		httpapi.WriteError(c, http.StatusRequestEntityTooLarge, protocol.Error{Code: protocol.CodePayloadTooLarge, Msg: "请求内容太大"})
		return nil, false
	case err != nil:
		h.fail(c, invalidRequest(map[string]string{"body": "unreadable"}))
		return nil, false
	}
	return body, true
}

// bindJSON 解析 JSON 请求体；忽略未知字段（docs/api/README.md「请求与响应」）。
func (h *Handler) bindJSON(c *gin.Context, v any) bool {
	body, ok := h.readBody(c)
	if !ok {
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		h.fail(c, invalidRequest(map[string]string{"body": "invalid_json"}))
		return false
	}
	return true
}

func (h *Handler) reply(c *gin.Context, status int, v any, err error) {
	switch {
	case err != nil:
		h.fail(c, err)
	case v == nil:
		c.Status(status)
	default:
		c.JSON(status, v)
	}
}

// setRefreshCookie 下发或清除浏览器端的刷新令牌（HttpOnly、Secure、SameSite=Strict，只发往刷新接口）。
func setRefreshCookie(c *gin.Context, token string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     refreshCookie,
		Value:    token,
		Path:     refreshCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func ssoCookie(c *gin.Context) string {
	v, _ := c.Cookie(protocol.SSOCookieName)
	return v
}

func (h *Handler) login(c *gin.Context) {
	// 别的网站的页面发不出 JSON：不然能让人的浏览器登录成别人，连单点登录会话也换掉
	if c.ContentType() != "application/json" {
		h.fail(c, invalidRequest(map[string]string{"content_type": "must_be_json"}))
		return
	}
	var req protocol.AuthLoginRequest
	if !h.bindJSON(c, &req) {
		return
	}
	res, err := h.svc.Login(c.Request.Context(), req, c.ClientIP(), ssoCookie(c))
	if err != nil {
		h.fail(c, err)
		return
	}
	if req.Device.Platform == protocol.PlatformWeb {
		setRefreshCookie(c, res.RefreshToken, res.RefreshExpiresIn)
		res.RefreshToken = ""
		if res.SSO.Value != "" {
			SetSSOCookie(c, res.SSO.Value, res.SSO.MaxAge)
		}
	}
	c.JSON(http.StatusOK, res.AuthLoginResponse)
}

func (h *Handler) refresh(c *gin.Context) {
	body, ok := h.readBody(c)
	if !ok {
		return
	}
	req := RefreshRequest{Web: len(bytes.TrimSpace(body)) == 0} // 浏览器端不带请求体，刷新令牌在 Cookie 里
	if req.Web {
		req.Token, _ = c.Cookie(refreshCookie)
	} else {
		var r protocol.AuthRefreshRequest
		if err := json.Unmarshal(body, &r); err != nil {
			h.fail(c, invalidRequest(map[string]string{"body": "invalid_json"}))
			return
		}
		req.Token, req.DeviceID, req.Others = r.RefreshToken, r.DeviceID, r.OtherDeviceIDs
	}
	if !h.rl.Check(c, limitRefresh, refreshSubject(req.Token, c.ClientIP())) {
		return
	}
	resp, err := h.svc.Refresh(c.Request.Context(), req, c.ClientIP())
	if req.Web {
		var refused *Error
		if errors.As(err, &refused) { // 数据库出错这类不清：会话还有效，恢复后凭原来的 Cookie 接着用
			setRefreshCookie(c, "", -1)
		} else if err == nil {
			setRefreshCookie(c, resp.RefreshToken, resp.RefreshExpiresIn)
			resp.RefreshToken = ""
		}
	}
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) logout(c *gin.Context) {
	if err := h.svc.Logout(c.Request.Context(), bearer(c), c.ClientIP(), ssoCookie(c)); err != nil {
		h.fail(c, err)
		return
	}
	setRefreshCookie(c, "", -1)
	SetSSOCookie(c, "", -1)
	c.Status(http.StatusNoContent)
}

func (h *Handler) me(c *gin.Context) {
	resp, err := h.svc.Me(c.Request.Context(), CurrentPrincipal(c))
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) changePassword(c *gin.Context) {
	var req protocol.AuthChangePasswordRequest
	if !h.bindJSON(c, &req) {
		return
	}
	err := h.svc.ChangePassword(c.Request.Context(), CurrentPrincipal(c), req, c.ClientIP())
	h.reply(c, http.StatusNoContent, nil, err)
}

func (h *Handler) passwordPolicy(c *gin.Context) {
	resp, err := h.svc.PasswordPolicy(c.Request.Context())
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) devices(c *gin.Context) {
	resp, err := h.svc.Devices(c.Request.Context(), CurrentPrincipal(c))
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) logoutDevice(c *gin.Context) {
	err := h.svc.LogoutDevice(c.Request.Context(), CurrentPrincipal(c), c.Param("device_id"), c.ClientIP())
	h.reply(c, http.StatusNoContent, nil, err)
}

func (h *Handler) logoutOthers(c *gin.Context) {
	err := h.svc.LogoutOthers(c.Request.Context(), CurrentPrincipal(c), c.ClientIP())
	h.reply(c, http.StatusNoContent, nil, err)
}

func (h *Handler) registerDepts(c *gin.Context) {
	resp, err := h.svc.RegisterDepts(c.Request.Context())
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) register(c *gin.Context) {
	var req protocol.AuthRegisterRequest
	if !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.Register(c.Request.Context(), req, c.ClientIP())
	h.reply(c, http.StatusCreated, resp, err)
}

func (h *Handler) registerStatus(c *gin.Context) {
	var req protocol.AuthRegisterStatusRequest
	if !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.RegisterStatus(c.Request.Context(), req, c.ClientIP())
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) registerUpdate(c *gin.Context) {
	var req protocol.AuthRegisterUpdateRequest
	if !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.RegisterUpdate(c.Request.Context(), req, c.ClientIP())
	h.reply(c, http.StatusOK, resp, err)
}
