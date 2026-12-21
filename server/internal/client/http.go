package client

import (
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// RootCA 给出下载页上的内网根证书信息，由 ca 模块（「降级模式 · 证书、地址表与补传」）提供。
// ok 为 false 表示还没有根证书，这时只给出地址。
type RootCA interface {
	RootCAInfo() (fingerprint, subject string, notAfter time.Time, ok bool)
}

// Handler 是 /api/v1/client 的 HTTP 层。
type Handler struct {
	rel    *Release
	rootCA RootCA
	rl     *ratelimit.Limiter
}

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// 频率限制（docs/api/http/client.md「频率限制」），都按来源 IP。
var limitCheck = ratelimit.PerMinute("client.check", 60)

const (
	maxDownloads = 4                // 同一 IP 同时下载的个数
	downloadHold = 30 * time.Minute // 一次下载最长占名额的时间，进程意外退出时名额到期释放
)

// NewHandler 返回 Handler；rootCA 为 nil 时根证书只给出地址（ca 模块接上前）。
func NewHandler(rel *Release, rootCA RootCA) *Handler {
	if rel == nil {
		rel = &Release{}
	}
	return &Handler{rel: rel, rootCA: rootCA}
}

// Register 挂上路由，传给 httpapi.NewRouter。都不需要登录。
func (h *Handler) Register(r *gin.Engine) {
	check := h.rl.ByIP(limitCheck)
	g := r.Group("/api/v1/client")
	g.GET("/tauri/:target/:arch/:current_version", check, h.tauri)
	g.GET("/latest", check, h.latest)
	g.GET("/downloads", check, h.downloads)
	g.GET("/files/:file_name", h.rl.ConcurrentByIP("client.download", maxDownloads, downloadHold), h.file)
}

func invalid(c *gin.Context, fields map[string]string) {
	httpapi.WriteError(c, http.StatusBadRequest, protocol.Error{Code: protocol.CodeInvalidRequest, Msg: "请求参数不对",
		Details: map[string]any{"fields": fields}})
}

// baseURL 是本服务器的地址，按请求的 Host 拼出：im-server 自己终止 TLS（技术设计「网络与端口」），所以看连接是否 TLS。
func baseURL(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

func fileURL(c *gin.Context, name string) string { return downloadURL(baseURL(c), name) }

// downloadURL 是服务器 base（scheme://host）上安装包或文档的下载地址。
func downloadURL(base, name string) string { return base + "/api/v1/client/files/" + name }

func (h *Handler) packageView(c *gin.Context, p *pkg) *protocol.ClientPackage {
	if p == nil {
		return nil
	}
	return &protocol.ClientPackage{Platform: p.m.Platform, Name: p.m.Name, Version: p.m.Version, FileName: p.m.FileName,
		Size: p.m.Size, SHA256: strings.ToLower(p.m.SHA256), URL: fileURL(c, p.m.FileName), PubDate: p.m.PubDate.UTC(),
		Notes: p.m.Notes, MinOS: p.m.MinOS}
}

// tauri 是 GET /api/v1/client/tauri/{target}/{arch}/{current_version}：只有 windows/x86_64 且有更新时 200，否则 204。
func (h *Handler) tauri(c *gin.Context) {
	cur := c.Param("current_version")
	if !validVersion(cur) {
		invalid(c, map[string]string{"current_version": "invalid"})
		return
	}
	rel, ok := h.rel.releases[protocol.PlatformWindows]
	if c.Param("target") != "windows" || c.Param("arch") != "x86_64" || !ok || rel.pkg == nil ||
		compareVersions(rel.version, cur) <= 0 {
		c.Status(http.StatusNoContent)
		return
	}
	p := rel.pkg.m
	c.JSON(http.StatusOK, protocol.ClientTauriUpdate{Version: p.Version, PubDate: p.PubDate.UTC(), URL: fileURL(c, p.FileName),
		Signature: rel.pkg.signature, Notes: p.Notes})
}

// latest 是 GET /api/v1/client/latest。
func (h *Handler) latest(c *gin.Context) {
	platform, version := c.Query("platform"), c.Query("version")
	fields := map[string]string{}
	switch platform {
	case "":
		fields["platform"] = "required"
	case protocol.PlatformWindows, protocol.PlatformWeb, protocol.PlatformAndroid, protocol.PlatformHarmony:
	default:
		fields["platform"] = "invalid"
	}
	if version != "" && !validVersion(version) {
		fields["version"] = "invalid"
	}
	if len(fields) > 0 {
		invalid(c, fields)
		return
	}
	rel := h.rel.releases[platform] // 清单里没有这一端时版本为空字符串（docs/api/http/client.md 待确认 4）
	out := protocol.ClientLatestResponse{Platform: platform, LatestVersion: rel.version, MinVersion: rel.minVersion,
		Package: h.packageView(c, rel.pkg)}
	if version != "" && rel.version != "" {
		out.UpdateAvailable = compareVersions(version, rel.version) < 0
		out.UpgradeRequired = compareVersions(version, rel.minVersion) < 0
	}
	c.JSON(http.StatusOK, out)
}

// downloads 是 GET /api/v1/client/downloads。
func (h *Handler) downloads(c *gin.Context) {
	out := protocol.ClientDownloadsResponse{Packages: []protocol.ClientPackage{}, Docs: []protocol.ClientDocLink{}}
	for _, platform := range []string{protocol.PlatformWindows, protocol.PlatformAndroid, protocol.PlatformHarmony} {
		if p := h.packageView(c, h.rel.releases[platform].pkg); p != nil {
			out.Packages = append(out.Packages, *p)
		}
	}
	for _, d := range h.rel.docs {
		out.Docs = append(out.Docs, protocol.ClientDocLink{Title: d.Title, Desc: d.Desc, URL: fileURL(c, d.FileName)})
	}
	// 根证书在 80 端口用 HTTP 提供（docs/api/offline.md），地址只取主机名，不带端口。
	host := c.Request.Host
	if hst, _, err := net.SplitHostPort(host); err == nil {
		host = hst
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	out.RootCA = protocol.ClientRootCA{CertURL: "http://" + host + "/ca/root.crt", GuideURL: "http://" + host + "/ca"}
	if h.rootCA != nil {
		if fp, subject, notAfter, ok := h.rootCA.RootCAInfo(); ok {
			out.RootCA.SHA256Fingerprint, out.RootCA.Subject, out.RootCA.NotAfter = fp, subject, notAfter.UTC()
		}
	}
	c.JSON(http.StatusOK, out)
}

// file 是 GET /api/v1/client/files/{file_name}：只提供发布清单里登记的文件，支持 Range 和 ETag。
func (h *Handler) file(c *gin.Context) {
	name := c.Param("file_name")
	f, ok := h.rel.files[name]
	if !ok {
		httpapi.WriteError(c, http.StatusNotFound, protocol.Error{Code: protocol.CodeNotFound, Msg: "文件不存在"})
		return
	}
	fh, err := h.rel.open(name)
	if err != nil {
		httpapi.WriteError(c, http.StatusNotFound, protocol.Error{Code: protocol.CodeNotFound, Msg: "文件不存在"})
		return
	}
	defer func() { _ = fh.Close() }()
	ct := mime.TypeByExtension(filepath.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	hd := c.Writer.Header()
	hd.Set("Content-Type", ct)
	hd.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "public, max-age=31536000, immutable")
	hd.Set("ETag", `"`+f.sha256[:32]+`"`)
	http.ServeContent(c.Writer, c.Request, name, f.modTime, fh)
}
