package httpapi

import (
	"crypto/rand"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// 给接入系统和脚本调的接口，出错时的格式各有各的规定，不用 {"err": {...}}。

// HookPrefix 是群机器人地址里 key 前面的部分。
const HookPrefix = "/hooks/robot/"

// HookKey 返回群机器人地址里的 key。钉钉的地址自带问号，现成的加签脚本把 &timestamp=…&sign=… 直接接在地址后面，
// 所以第一个 & 起的部分挪到查询串里；要在第一次读查询参数以前调用。
func HookKey(r *http.Request) string {
	key, query, found := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), HookPrefix), "&")
	if found {
		r.URL.RawQuery = strings.TrimSuffix(query+"&"+r.URL.RawQuery, "&")
	}
	if v, err := url.PathUnescape(key); err == nil {
		return v
	}
	return key
}

// writeOuter 写接口不存在和崩溃这两种错误，按路径的前缀选格式（docs/api/open.md、hooks.md、sso.md）。
func writeOuter(c *gin.Context, status int, code, msg string) {
	path, crashed := c.Request.URL.Path, status >= http.StatusInternalServerError
	under := func(prefix string) bool { return path == prefix || strings.HasPrefix(path, prefix+"/") }
	switch {
	case under("/open/v1"):
		const header = "X-Request-Id"
		id := c.Writer.Header().Get(header) // 崩溃前已经写了的沿用
		if id == "" {
			id = "req_" + rand.Text()
			c.Header(header, id)
		}
		c.AbortWithStatusJSON(status, protocol.OpenError{Code: code, Msg: msg, RequestID: id})
	case under("/hooks/robot"):
		c.AbortWithStatusJSON(status, protocol.RobotHookResponse{ErrCode: status, ErrMsg: msg, Code: code})
	case under("/oauth2"), under("/.well-known"):
		e := protocol.SSOOAuthError{Error: protocol.SSOOAuthErrInvalidRequest, ErrorDescription: msg}
		if crashed {
			e.Error = protocol.SSOOAuthErrServerError
		}
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(status, e)
	case crashed && under("/cas") && strings.HasSuffix(path, "/serviceValidate"): // 失败也是 200
		c.Header("Cache-Control", "no-store")
		c.Abort()
		c.Data(http.StatusOK, "application/xml; charset=utf-8", []byte(`<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationFailure code="`+
			protocol.SSOCASErrInternal+`">`+msg+`</cas:authenticationFailure></cas:serviceResponse>`))
	default:
		WriteError(c, status, protocol.Error{Code: code, Msg: msg})
	}
}
