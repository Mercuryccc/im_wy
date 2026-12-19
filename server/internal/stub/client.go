package stub

// 客户端版本检查、Tauri 更新清单、下载页数据和安装包下载：docs/api/http/client.md 的接口桩。
// 发布清单是固定的示例版本；安装包和文档是接口桩生成的占位字节，大小和 SHA-256 与清单一致，但不能安装。

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// clientRelease 是发布清单里一类终端的版本；fileName 为空表示这一端没有安装包。
type clientRelease struct {
	platform   string
	version    string
	minVersion string
	name       string
	fileName   string
	notes      string
	minOS      string
}

// clientFile 是可下载的一个文件。
type clientFile struct {
	data []byte
	sha  string
	mime string
}

var (
	clientPubDate  = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	clientSemver   = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
	clientReleases = []clientRelease{
		{platform: protocol.PlatformWindows, version: "1.0.4", minVersion: "1.0.2", name: "Windows 客户端",
			fileName: "im-desktop_1.0.4_x64.msi", notes: "修复截图在 150% 缩放下的坐标偏移。", minOS: "Windows 10 / 11"},
		{platform: protocol.PlatformWeb, version: "1.0.4", minVersion: "1.0.2"},
		{platform: protocol.PlatformAndroid, version: "1.0.1", minVersion: "1.0.0", name: "安卓 App",
			fileName: "im-android-1.0.1.apk", minOS: "Android 10 及以上"},
		{platform: protocol.PlatformHarmony, version: "1.0.0", minVersion: "1.0.0"}, // 鸿蒙的安装方式待定，没有安装包
	}
	clientDocs = []protocol.ClientDocLink{
		{Title: "开放接口接入指南", Desc: "含根证书导入说明", URL: "open-guide-1.0.4.pdf"},
		{Title: "开放接口描述（OpenAPI 3）", URL: "openapi-1.0.4.yaml"},
	}
	clientFiles = clientMakeFiles()
	// clientSignature 是 MSI 的占位签名（.sig 文件的内容），Tauri 的签名校验不会通过。
	clientSignature = base64.StdEncoding.EncodeToString([]byte("untrusted comment: 接口桩占位签名，不能通过 Tauri 的签名校验\n"))
	// clientRootCASubject 和 clientRootCAFingerprint 是下载页上的根证书信息，指纹是占位值。
	clientRootCASubject     = "CN=局域网聊天工作台 内网根证书"
	clientRootCAFingerprint = clientFingerprint("接口桩占位根证书")
	clientRootCANotAfter    = time.Date(2036, 12, 20, 0, 0, 0, 0, time.UTC)
)

// clientMakeFiles 生成发布清单里登记的文件：安装包是 64 KB 的占位字节，接入指南是一页的 PDF，接口描述是最小的 YAML。
func clientMakeFiles() map[string]*clientFile {
	files := map[string]*clientFile{}
	add := func(name, mime string, data []byte) {
		sum := sha256.Sum256(data)
		files[name] = &clientFile{data: data, sha: hex.EncodeToString(sum[:]), mime: mime}
	}
	for _, r := range clientReleases {
		if r.fileName == "" {
			continue
		}
		line := "接口桩占位安装包：" + r.fileName + "。这不是真正的安装包，只用于联调下载、断点续传和校验。\n"
		data := bytes.Repeat([]byte(line), 64<<10/len(line)+1)[:64<<10]
		add(r.fileName, "application/octet-stream", data)
	}
	add("open-guide-1.0.4.pdf", "application/pdf", samplePDF("Open API guide (stub)"))
	add("openapi-1.0.4.yaml", "application/yaml",
		[]byte("openapi: 3.0.3\ninfo:\n  title: 接口桩占位的开放接口描述\n  version: 1.0.4\npaths: {}\n"))
	return files
}

// clientFingerprint 生成冒号分隔、十六进制大写的 SHA-256 指纹。
func clientFingerprint(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func init() {
	registerModule(module{name: "client", routes: clientRoutes})
}

func clientRoutes(_ *Server, pub, _ *gin.RouterGroup) {
	pub.GET("/api/v1/client/tauri/:target/:arch/:current_version", clientTauri)
	pub.GET("/api/v1/client/latest", clientLatest)
	pub.GET("/api/v1/client/downloads", clientDownloads)
	pub.GET("/api/v1/client/files/:file_name", clientDownload)
}

// clientCompare 按三段数字比较两个合法的版本号，返回 -1、0、1。
func clientCompare(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range 3 {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func clientReleaseOf(platform string) *clientRelease {
	for i := range clientReleases {
		if clientReleases[i].platform == platform {
			return &clientReleases[i]
		}
	}
	return nil
}

// clientBase 是本服务器的地址，按请求的 Host 拼出，让下载地址在接口桩上也能用。
func clientBase(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

func clientFileURL(c *gin.Context, name string) string {
	return clientBase(c) + "/api/v1/client/files/" + name
}

func clientPackage(c *gin.Context, r *clientRelease) *protocol.ClientPackage {
	if r.fileName == "" {
		return nil
	}
	f := clientFiles[r.fileName]
	return &protocol.ClientPackage{
		Platform: r.platform,
		Name:     r.name,
		Version:  r.version,
		FileName: r.fileName,
		Size:     int64(len(f.data)),
		SHA256:   f.sha,
		URL:      clientFileURL(c, r.fileName),
		PubDate:  clientPubDate,
		Notes:    r.notes,
		MinOS:    r.minOS,
	}
}

func clientTauri(c *gin.Context) {
	cur := c.Param("current_version")
	if !clientSemver.MatchString(cur) {
		reply(c, 0, nil, badField("current_version", "invalid"))
		return
	}
	r := clientReleaseOf(protocol.PlatformWindows)
	if c.Param("target") != "windows" || c.Param("arch") != "x86_64" || clientCompare(r.version, cur) <= 0 {
		c.Status(http.StatusNoContent)
		return
	}
	reply(c, http.StatusOK, protocol.ClientTauriUpdate{
		Version:   r.version,
		PubDate:   clientPubDate,
		URL:       clientFileURL(c, r.fileName),
		Signature: clientSignature,
		Notes:     r.notes,
	}, nil)
}

func clientLatest(c *gin.Context) {
	var q protocol.ClientLatestQuery
	if !bindQuery(c, &q) {
		return
	}
	fields := map[string]any{}
	r := clientReleaseOf(q.Platform)
	switch {
	case q.Platform == "":
		fields["platform"] = "required"
	case r == nil:
		fields["platform"] = "invalid"
	}
	if q.Version != "" && !clientSemver.MatchString(q.Version) {
		fields["version"] = "invalid"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	resp := protocol.ClientLatestResponse{
		Platform:      r.platform,
		LatestVersion: r.version,
		MinVersion:    r.minVersion,
		Package:       clientPackage(c, r),
	}
	if q.Version != "" {
		resp.UpdateAvailable = clientCompare(q.Version, r.version) < 0
		resp.UpgradeRequired = clientCompare(q.Version, r.minVersion) < 0
	}
	reply(c, http.StatusOK, resp, nil)
}

func clientDownloads(c *gin.Context) {
	packages := []protocol.ClientPackage{}
	for i := range clientReleases {
		if p := clientPackage(c, &clientReleases[i]); p != nil {
			packages = append(packages, *p)
		}
	}
	docs := make([]protocol.ClientDocLink, 0, len(clientDocs))
	for _, d := range clientDocs {
		d.URL = clientFileURL(c, d.URL)
		docs = append(docs, d)
	}
	// 根证书在 80 端口用 HTTP 提供（docs/api/offline.md），地址只取主机名，不带接口桩的端口。
	host := c.Request.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	reply(c, http.StatusOK, protocol.ClientDownloadsResponse{
		Packages: packages,
		RootCA: protocol.ClientRootCA{
			CertURL:           "http://" + host + "/ca/root.crt",
			GuideURL:          "http://" + host + "/ca",
			SHA256Fingerprint: clientRootCAFingerprint,
			Subject:           clientRootCASubject,
			NotAfter:          clientRootCANotAfter,
		},
		Docs: docs,
	}, nil)
}

// clientDownload 下载发布清单里登记的文件，支持 Range 和 ETag；其他文件名一律 404。
func clientDownload(c *gin.Context) {
	name := c.Param("file_name")
	f := clientFiles[name]
	if f == nil {
		reply(c, 0, nil, notFoundMsg("文件不存在"))
		return
	}
	h := c.Writer.Header()
	h.Set("Content-Type", f.mime)
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("ETag", `"`+f.sha[:32]+`"`)
	http.ServeContent(c.Writer, c.Request, name, clientPubDate, bytes.NewReader(f.data))
}
