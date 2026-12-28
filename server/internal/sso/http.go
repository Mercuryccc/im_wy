package sso

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// Handler 是统一认证的 HTTP 层。
type Handler struct {
	svc *Service
	rl  *ratelimit.Limiter

	sysadmin []gin.HandlerFunc // 见 SetAdmin
	user     func(*gin.Context) int64
}

// NewHandler 返回 Handler。
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	x := r.Group("", h.cors)
	x.GET("/.well-known/openid-configuration", h.discovery)
	x.GET("/oauth2/jwks", h.jwks)
	x.POST("/oauth2/token", h.token)
	x.GET("/oauth2/userinfo", h.userinfo)
	x.POST("/oauth2/userinfo", h.userinfo)
	for _, p := range []string{"/.well-known/openid-configuration", "/oauth2/jwks", "/oauth2/token", "/oauth2/userinfo"} {
		x.OPTIONS(p, func(*gin.Context) {}) // 预检由 cors 回
	}
	r.GET("/oauth2/authorize", h.rl.ByIP(limitEntry), h.limitSession, h.authorize)
	r.POST("/oauth2/authorize", h.rl.ByIP(limitEntry), h.limitSession, h.authorize)
	r.GET("/cas/login", h.rl.ByIP(limitEntry), h.limitSession, h.casLogin)
	r.GET("/cas/serviceValidate", h.casValidate(false))
	r.GET("/cas/p3/serviceValidate", h.casValidate(true))
	r.GET("/cas/logout", h.casLogout)
	r.GET("/sso/workbench", h.workbench)
	r.GET("/api/v1/sso/requests/:req_id", h.requestInfo)
	r.POST("/api/v1/sso/login", h.rl.ByIP(auth.LimitLogin), h.login) // 和登录聊天共用一个计数
	h.registerAdmin(r)
}

func (h *Handler) discovery(c *gin.Context) {
	base := h.svc.issuer(c.Request)
	c.JSON(http.StatusOK, protocol.SSODiscovery{
		Issuer:                            base,
		AuthorizationEndpoint:             base + "/oauth2/authorize",
		TokenEndpoint:                     base + "/oauth2/token",
		UserinfoEndpoint:                  base + "/oauth2/userinfo",
		JWKSURI:                           base + "/oauth2/jwks",
		ResponseTypesSupported:            []string{"code"},
		ResponseModesSupported:            []string{"query"},
		GrantTypesSupported:               []string{"authorization_code"},
		SubjectTypesSupported:             []string{"public"},
		IDTokenSigningAlgValuesSupported:  []string{signAlg},
		ScopesSupported:                   []string{"openid", "profile"},
		ClaimsSupported:                   []string{"sub", "name", "preferred_username", "employee_no", "dept_id", "dept_name", "depts", "auth_time", "nonce", "sid"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_basic", "client_secret_post", "none"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		BackchannelLogoutSupported:        true,
		BackchannelLogoutSessionSupported: true,
	})
}

func (h *Handler) jwks(c *gin.Context) {
	keys, err := h.svc.jwks(c.Request.Context())
	if err != nil {
		h.oauthError(c, err)
		return
	}
	c.Header("Cache-Control", "max-age=300")
	c.JSON(http.StatusOK, keys)
}

// pageError 是浏览器跳转途中、还不能跳回接入系统时的内部错误，原因只写日志。
func (h *Handler) pageError(c *gin.Context, err error) {
	if httpapi.ClientGone(c, err) {
		return
	}
	h.svc.Log.ErrorContext(c.Request.Context(), "统一认证出错", "path", c.FullPath(), "err", err)
	c.String(http.StatusInternalServerError, "服务器内部错误，请稍后再试")
}

// oauthError 按 OAuth 的格式回内部错误（docs/api/sso.md「OIDC、CAS 的错误格式」），原因只写日志。
func (h *Handler) oauthError(c *gin.Context, err error) {
	if httpapi.ClientGone(c, err) {
		return
	}
	h.svc.Log.ErrorContext(c.Request.Context(), "统一认证出错", "path", c.FullPath(), "err", err)
	c.JSON(http.StatusInternalServerError, protocol.SSOOAuthError{Error: protocol.SSOOAuthErrServerError, ErrorDescription: "服务器内部错误，请稍后再试"})
}
