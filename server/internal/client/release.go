// Package client 是 /api/v1/client：客户端版本检查、Tauri 更新清单、下载页数据和安装包下载（docs/api/http/client.md）。
//
// 版本和安装包都来自离线包带来的发布清单 release.json（客户端目录由 IM_CLIENT_DIR 指定），只在启动时读一次。
package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"im/server/internal/protocol"
)

// ManifestName 是客户端目录里发布清单的文件名。
const ManifestName = "release.json"

// manifest 是 release.json 的结构：make release 与服务端之间的文件约定，不是网络接口，所以不放在 protocol 里。
type manifest struct {
	Packages []manifestPackage `json:"packages"`
	Web      *manifestVersion  `json:"web"`
	Docs     []manifestDoc     `json:"docs"`
}

type manifestVersion struct {
	Version    string `json:"version"`
	MinVersion string `json:"min_version"`
}

type manifestPackage struct {
	Platform   string    `json:"platform"`
	Arch       string    `json:"arch"`
	Name       string    `json:"name"`
	Version    string    `json:"version"`
	MinVersion string    `json:"min_version"`
	FileName   string    `json:"file_name"`
	SigFile    string    `json:"sig_file"`
	Size       int64     `json:"size"`
	SHA256     string    `json:"sha256"`
	PubDate    time.Time `json:"pub_date"`
	Notes      string    `json:"notes"`
	MinOS      string    `json:"min_os"`
}

type manifestDoc struct {
	Title    string `json:"title"`
	Desc     string `json:"desc"`
	FileName string `json:"file_name"`
}

// release 是某类终端的版本；pkg 为 nil 表示没有可下载的安装包（浏览器端、还没发布、或文件校验没通过）。
type release struct {
	version    string
	minVersion string
	pkg        *pkg
}

type pkg struct {
	m         manifestPackage
	signature string // .sig 文件的内容，只有 Windows 安装包有
}

// file 是可以下载的一个文件：只有发布清单里登记、且大小和 SHA-256 校验通过的才在这里。
type file struct {
	size    int64
	sha256  string
	modTime time.Time
}

// Release 是读入并校验过的发布清单。零值表示没有发布清单：各端都没有版本和安装包。
type Release struct {
	root     *os.Root           // 客户端目录，文件只经它打开，链接也出不了这个目录
	releases map[string]release // 按终端类型
	docs     []manifestDoc
	files    map[string]file // 按文件名
}

var semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// validVersion 判断是不是三段数字的版本号。
func validVersion(v string) bool { return semverPattern.MatchString(v) }

// compareVersions 按三段数字比较两个合法的版本号，返回 -1、0、1。
func compareVersions(a, b string) int {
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

// Load 读入客户端目录 dir 里的发布清单，并逐个校验文件的大小和 SHA-256。
// dir 为空或目录里没有 release.json 时返回零值（没有发布）；目录打不开或清单本身格式不对时返回错误，服务不启动。
// 单个安装包或文档有问题时只是不提供它，并写服务日志（docs/api/http/client.md「离线包里的发布清单」）。
func Load(dir string, log *slog.Logger) (*Release, error) {
	if log == nil {
		log = slog.Default()
	}
	r := &Release{releases: map[string]release{}, files: map[string]file{}}
	if dir == "" {
		log.Warn("没有设置 IM_CLIENT_DIR，不提供客户端版本和安装包")
		return r, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("打开客户端目录：%w", err)
	}
	raw, err := root.ReadFile(ManifestName)
	if errors.Is(err, fs.ErrNotExist) {
		_ = root.Close()
		log.Warn("客户端目录里没有发布清单，不提供客户端版本和安装包", "dir", dir)
		return r, nil
	}
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("读发布清单：%w", err)
	}
	r.root = root
	if err := r.load(raw, log); err != nil {
		_ = root.Close()
		return nil, err
	}
	return r, nil
}

func (r *Release) load(raw []byte, log *slog.Logger) error {
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("发布清单 %s 格式不对：%w", ManifestName, err)
	}

	if m.Web != nil {
		if !validVersion(m.Web.Version) || !validVersion(m.Web.MinVersion) {
			return fmt.Errorf("发布清单里浏览器端的版本号不对：%q、%q", m.Web.Version, m.Web.MinVersion)
		}
		if compareVersions(m.Web.MinVersion, m.Web.Version) > 0 {
			return fmt.Errorf("发布清单里浏览器端的最低版本 %s 高于最新版本 %s，会让所有人都连不上", m.Web.MinVersion, m.Web.Version)
		}
		r.releases[protocol.PlatformWeb] = release{version: m.Web.Version, minVersion: m.Web.MinVersion}
	}
	for _, p := range m.Packages {
		switch p.Platform {
		case protocol.PlatformWindows, protocol.PlatformAndroid, protocol.PlatformHarmony:
		default:
			return fmt.Errorf("发布清单里的终端类型不对：%q", p.Platform)
		}
		if _, dup := r.releases[p.Platform]; dup {
			return fmt.Errorf("发布清单里 %s 出现了两次", p.Platform)
		}
		if !validVersion(p.Version) || !validVersion(p.MinVersion) {
			return fmt.Errorf("发布清单里 %s 的版本号不对：%q、%q", p.Platform, p.Version, p.MinVersion)
		}
		if compareVersions(p.MinVersion, p.Version) > 0 {
			return fmt.Errorf("发布清单里 %s 的最低版本 %s 高于最新版本 %s，会让所有人都连不上", p.Platform, p.MinVersion, p.Version)
		}
		rel := release{version: p.Version, minVersion: p.MinVersion}
		if pk, ok := r.loadPackage(p, log); ok {
			rel.pkg = pk
		}
		r.releases[p.Platform] = rel
	}
	for _, d := range m.Docs {
		if d.Title == "" {
			return fmt.Errorf("发布清单里的文档 %q 没有标题", d.FileName)
		}
		f, err := r.statFile(d.FileName)
		if err != nil {
			log.Error("发布清单里的文档不可用，不提供下载", "file", d.FileName, "err", err)
			continue
		}
		r.files[d.FileName] = f
		r.docs = append(r.docs, d)
	}
	return nil
}

// loadPackage 校验安装包：只支持 64 位 Windows；文件和签名都要在，大小和 SHA-256 要与清单一致。
func (r *Release) loadPackage(p manifestPackage, log *slog.Logger) (*pkg, bool) {
	fail := func(msg string, args ...any) (*pkg, bool) {
		log.Error("发布清单里的安装包不可用，不提供下载："+msg, append([]any{"platform", p.Platform, "file", p.FileName}, args...)...)
		return nil, false
	}
	if p.Platform == protocol.PlatformWindows && p.Arch != "x86_64" {
		return fail("只支持 64 位 Windows", "arch", p.Arch)
	}
	if p.Name == "" {
		return fail("没有显示名称")
	}
	f, err := r.statFile(p.FileName)
	if err != nil {
		return fail("文件不可用", "err", err)
	}
	if f.size != p.Size || f.sha256 != strings.ToLower(p.SHA256) {
		return fail("大小或 SHA-256 与清单不一致", "size", f.size, "want_size", p.Size)
	}
	out := &pkg{m: p}
	if p.Platform == protocol.PlatformWindows {
		if !safeName(p.SigFile) {
			return fail("签名文件名不对", "sig_file", p.SigFile)
		}
		sig, err := r.root.ReadFile(p.SigFile)
		if err != nil || len(sig) == 0 || len(sig) > 64<<10 {
			return fail("签名文件不可用", "sig_file", p.SigFile, "err", err)
		}
		out.signature = string(sig)
	}
	r.files[p.FileName] = f
	return out, true
}

// namePattern 是发布清单里允许的文件名：只用字母、数字和 . _ -，不含路径，能直接放进下载地址和 Content-Disposition。
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// safeName 判断文件名能不能直接拼在客户端目录下。
func safeName(name string) bool {
	return namePattern.MatchString(name) && !strings.Contains(name, "..")
}

// Close 关闭客户端目录。
func (r *Release) Close() error {
	if r.root == nil {
		return nil
	}
	return r.root.Close()
}

// open 打开客户端目录里的文件。
func (r *Release) open(name string) (*os.File, error) {
	if r.root == nil || !safeName(name) {
		return nil, fs.ErrNotExist
	}
	return r.root.Open(name)
}

// statFile 读出文件的大小、SHA-256 和修改时间。
func (r *Release) statFile(name string) (file, error) {
	if !safeName(name) {
		return file{}, fmt.Errorf("文件名不对：%q", name)
	}
	fh, err := r.open(name)
	if err != nil {
		return file{}, err
	}
	defer func() { _ = fh.Close() }()
	st, err := fh.Stat()
	if err != nil {
		return file{}, err
	}
	if !st.Mode().IsRegular() {
		return file{}, fmt.Errorf("%s 不是普通文件", name)
	}
	h := sha256.New()
	n, err := io.Copy(h, fh)
	if err != nil {
		return file{}, err
	}
	return file{size: n, sha256: hex.EncodeToString(h.Sum(nil)), modTime: st.ModTime()}, nil
}
