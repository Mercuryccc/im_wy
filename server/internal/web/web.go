// Package web 向浏览器提供网页：聊天页和管理后台（docs/api/README.md「网页」）。
package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

const index = "index.html"

// 聊天页自己处理的路径，都返回聊天页的 index.html：统一登录页、下载页，以及消息里的公告、文件链接。
var clientPages = []string{"/", "/login", "/download", "/notices/*path", "/spaces/*path"}

// 类型按扩展名写死，不用系统的 MIME 表：Windows 的注册表会把 .js 变成 text/plain，浏览器拒绝执行。
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".json": "application/json", ".svg": "image/svg+xml", ".png": "image/png",
	".jpg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".ico": "image/x-icon", ".woff2": "font/woff2",
	".woff": "font/woff", ".ttf": "font/ttf", ".wasm": "application/wasm", ".txt": "text/plain; charset=utf-8",
}

type file struct {
	body                     []byte
	contentType, etag, cache string
}

// Site 是启动时读进内存的网页文件，键是相对路径，如 assets/index-1a2b.js。
type Site struct{ client, admin map[string]file }

// Load 读入 dir 下的 client（聊天页）和 admin（管理后台）两个目录，各是一份前端构建产物。
// 只提供这时读到的文件，所以请求的路径不可能读到目录外面，升级换文件时也不会新旧混用。
func Load(dir string) (*Site, error) {
	s := &Site{}
	for name, files := range map[string]*map[string]file{"client": &s.client, "admin": &s.admin} {
		var err error
		if *files, err = read(os.DirFS(dir), name); err != nil {
			return nil, fmt.Errorf("读网页目录 %s：%w", dir, err)
		}
	}
	return s, nil
}

func read(dir fs.FS, name string) (map[string]file, error) {
	sub, err := fs.Sub(dir, name)
	if err != nil {
		return nil, err
	}
	out := map[string]file{}
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		body, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		f := file{body: body, contentType: contentTypes[strings.ToLower(path.Ext(p))], etag: `"` + hex.EncodeToString(sum[:16]) + `"`, cache: "no-cache"}
		if f.contentType == "" {
			f.contentType = "application/octet-stream"
		}
		if hashed(p) {
			f.cache = "public, max-age=31536000, immutable"
		}
		out[p] = f
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) || err == nil && out[index].body == nil {
		return nil, fmt.Errorf("没有 %s/%s", name, index)
	}
	return out, err
}

// hashed 报告地址里有没有内容哈希或版本号：有的可以一直缓存，其余的每次都要向服务器核对。
func hashed(p string) bool { return strings.HasPrefix(p, "assets/") || strings.HasPrefix(p, "pdfjs/") }

// Register 挂上网页的路由。只列出网页用到的路径，其他不存在的路径仍由接口返回 JSON 404。
func (s *Site) Register(r *gin.Engine) {
	get := func(route string, h gin.HandlerFunc) { r.Match([]string{http.MethodGet, http.MethodHead}, route, h) }
	for _, p := range clientPages {
		get(p, func(c *gin.Context) { serve(c, s.client, index) })
	}
	dirs := map[string]bool{}
	for name := range s.client {
		if dir, _, ok := strings.Cut(name, "/"); !ok {
			get("/"+name, func(c *gin.Context) { serve(c, s.client, name) })
		} else if !dirs[dir] {
			dirs[dir] = true
			get("/"+dir+"/*path", func(c *gin.Context) { serve(c, s.client, dir+c.Param("path")) })
		}
	}
	get("/admin", func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, "/admin/") })
	get("/admin/*path", func(c *gin.Context) {
		name := strings.TrimPrefix(c.Param("path"), "/")
		if _, ok := s.admin[name]; !ok && path.Ext(name) == "" { // 后台的页面在 # 后面，直接输路径的也回到首页
			name = index
		}
		serve(c, s.admin, name)
	})
}

func serve(c *gin.Context, files map[string]file, name string) {
	httpapi.Quiet(c)
	f, ok := files[name]
	if !ok { // 不能回退到首页：升级后旧页面来要已经没有的脚本时，拿到网页会当成脚本执行
		httpapi.WriteError(c, http.StatusNotFound, protocol.Error{Code: protocol.CodeNotFound, Msg: "页面不存在"})
		return
	}
	h := c.Writer.Header()
	h.Set("Content-Type", f.contentType)
	h.Set("Content-Security-Policy", httpapi.PolicyPage)
	h.Set("Cache-Control", f.cache)
	h.Set("ETag", f.etag)
	http.ServeContent(c.Writer, c.Request, name, time.Time{}, bytes.NewReader(f.body))
}
