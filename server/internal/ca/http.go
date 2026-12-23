package ca

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// Handler 是证书的 HTTP 接口（docs/api/offline.md「证书」）。
type Handler struct {
	a      *Authority
	svc    *Service
	login  gin.HandlerFunc
	device func(*gin.Context) Device
	rl     *ratelimit.Limiter
}

// NewHandler 返回 Handler；svc 没有 Authority（还没有生成证书）时接口都返回 unavailable。
// login 是登录校验的中间件，device 取它放进请求上下文的终端。
func NewHandler(svc *Service, login gin.HandlerFunc, device func(*gin.Context) Device) *Handler {
	return &Handler{a: svc.a, svc: svc, login: login, device: device}
}

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// limitIssue 是每个终端每小时最多申请 10 次设备证书。
var limitIssue = ratelimit.PerHour("ca.device_cert", 10)

const maxBodyBytes = 16 << 10

// Register 挂上路由。/ca 三个地址在 HTTPS 上也能访问。
func (h *Handler) Register(r *gin.Engine) {
	r.POST("/api/v1/ca/device-cert", h.login, h.allow,
		h.rl.By(limitIssue, func(c *gin.Context) string { return h.device(c).DeviceID }), h.deviceCert)
	r.GET("/api/v1/ca/crl", h.login, h.allow, h.crl)
	r.GET("/api/v1/ca/certs", h.ready, h.certs)
	for _, p := range []string{"/ca", "/ca/root.crt", "/ca/root.pem"} {
		r.GET(p, h.ready, func(c *gin.Context) { h.a.serveRoot(c.Writer, p) })
	}
}

func (h *Handler) ready(c *gin.Context) {
	if h.a == nil {
		httpapi.WriteError(c, http.StatusServiceUnavailable, protocol.Error{Code: protocol.CodeUnavailable, Msg: "服务器还没有生成内网证书"})
	}
}

// allow 只放行参与降级的终端。
func (h *Handler) allow(c *gin.Context) {
	if err := h.svc.Allow(h.device(c).Platform); err != nil {
		h.fail(c, err)
	}
}

func (h *Handler) fail(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	h.svc.log.ErrorContext(c.Request.Context(), "ca request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}

// deviceCert 是 POST /api/v1/ca/device-cert。
func (h *Handler) deviceCert(c *gin.Context) {
	var req protocol.CADeviceCertRequest
	field := func(name, reason string) {
		h.fail(c, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对",
			map[string]any{"fields": map[string]string{name: reason}}))
	}
	if json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)).Decode(&req) != nil {
		field("body", "invalid_json")
		return
	}
	if req.CSR == "" {
		field("csr", "required")
		return
	}
	resp, err := h.svc.Issue(c.Request.Context(), h.device(c), req.CSR)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// crl 是 GET /api/v1/ca/crl。
func (h *Handler) crl(c *gin.Context) {
	l, err := h.svc.CRL(c.Request.Context())
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, l)
}

// certs 是 GET /api/v1/ca/certs。
func (h *Handler) certs(c *gin.Context) {
	c.JSON(http.StatusOK, protocol.CACertsResponse{RootPEM: string(encodeCert(h.a.root)), RootSHA256: h.a.rootSHA256(),
		DeviceCAPEM: string(encodeCert(h.a.device.cert)), DeviceCANotAfter: h.a.device.cert.NotAfter.UTC()})
}

// PlainHandler 是 80 端口的明文服务：根证书下载页和证书文件，其余请求跳转到 httpsAddr（监听地址）上的 HTTPS。
func (a *Authority) PlainHandler(httpsAddr string) http.Handler {
	_, port, _ := net.SplitHostPort(httpsAddr)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && a.serveRoot(w, r.URL.Path) {
			return
		}
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if port != "" && port != "443" {
			host = net.JoinHostPort(host, port)
		} else if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		// 用 302：浏览器不长期记住，服务器地址以后变了也不受影响。
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusFound) //nolint:gosec // 主机名就是浏览器正在访问的，路径接在它后面，跳不到别的主机
	})
}

// serveRoot 返回 /ca 下载页或根证书文件；path 不是这三个地址时返回 false。
func (a *Authority) serveRoot(w http.ResponseWriter, path string) bool {
	var ct string
	var body []byte
	switch path {
	case "/ca":
		ct, body = "text/html; charset=utf-8", a.rootPage()
	case "/ca/root.crt":
		ct, body = "application/x-x509-ca-cert", a.root.Raw
	case "/ca/root.pem":
		ct, body = "application/x-pem-file", encodeCert(a.root)
	default:
		return false
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(body)
	return true
}

// rootTmpl 是最简单的下载页；正式的文字和导入说明由「安装包、自动更新与下载页」提供，换在这里。
var rootTmpl = template.Must(template.New("ca").Parse(`<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>下载根证书</title></head>
<body>
<h1>下载根证书</h1>
<p>证书：{{.Subject}}，有效期到 {{.NotAfter}}</p>
<p>SHA-256 指纹：<code>{{.Fingerprint}}</code></p>
<p>导入前，请与信息技术部门公布的指纹核对，不一致时不要导入。</p>
<p><a href="/ca/root.crt">root.crt</a>　<a href="/ca/root.pem">root.pem</a></p>
</body></html>
`))

func (a *Authority) rootPage() []byte {
	fp, subject, until, _ := a.RootCAInfo()
	var b bytes.Buffer
	_ = rootTmpl.Execute(&b, map[string]string{"Fingerprint": fp, "Subject": subject, "NotAfter": until.Format("2006-01-02")})
	return b.Bytes()
}

// TLSConfig 是 HTTPS 监听的配置；续期后的新连接用新证书，不用重启。
func (a *Authority) TLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return a.server.Load(), nil }}
}

// RootCAInfo 是下载页上的根证书信息，实现 client.RootCA：指纹是冒号分隔的十六进制大写。
func (a *Authority) RootCAInfo() (fingerprint, subject string, notAfter time.Time, ok bool) {
	if a == nil {
		return "", "", time.Time{}, false
	}
	h := strings.ToUpper(a.rootSHA256())
	parts := make([]string, 0, sha256.Size)
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":"), a.root.Subject.String(), a.root.NotAfter.UTC(), true
}

// ServerInfo 是现在的服务器证书写的主机名和 IP、到期时间。
func (a *Authority) ServerInfo() (hosts []string, notAfter time.Time) {
	leaf := a.server.Load().Leaf
	return hostsOf(leaf), leaf.NotAfter.UTC()
}

func (a *Authority) rootSHA256() string {
	sum := sha256.Sum256(a.root.Raw)
	return hex.EncodeToString(sum[:])
}
