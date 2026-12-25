package client

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

type fixture struct {
	dir  string
	logs *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	return &fixture{dir: t.TempDir(), logs: &bytes.Buffer{}}
}

// put 写一个文件，返回它的大小和 SHA-256。
func (f *fixture) put(t *testing.T, name, content string) (int64, string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return int64(len(content)), hex.EncodeToString(sum[:])
}

func (f *fixture) manifest(t *testing.T, m any) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, ManifestName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) load(t *testing.T) *Release {
	t.Helper()
	r, err := Load(f.dir, slog.New(slog.NewTextHandler(f.logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

var pubDate = time.Date(2027, 2, 20, 8, 0, 0, 0, time.UTC)

// standard 是一份正常的发布清单：Windows 1.0.4（最低 1.0.2）、安卓 1.0.1、鸿蒙没有安装包、浏览器端 1.0.4、一份文档。
func standard(t *testing.T) *fixture {
	f := newFixture(t)
	wsize, wsha := f.put(t, "im-desktop_1.0.4_x64.msi", strings.Repeat("msi", 1000))
	f.put(t, "im-desktop_1.0.4_x64.msi.sig", "dW50cnVzdGVkIGNvbW1lbnQ=")
	asize, asha := f.put(t, "im-android-1.0.1.apk", strings.Repeat("apk", 500))
	f.put(t, "open-guide-1.0.4.pdf", "%PDF-1.4")
	f.manifest(t, manifest{
		Packages: []manifestPackage{
			{Platform: "windows", Arch: "x86_64", Name: "Windows 客户端", Version: "1.0.4", MinVersion: "1.0.2",
				FileName: "im-desktop_1.0.4_x64.msi", SigFile: "im-desktop_1.0.4_x64.msi.sig", Size: wsize, SHA256: wsha,
				PubDate: pubDate, Notes: "修复截图在 150% 缩放下的坐标偏移。", MinOS: "Windows 10 / 11"},
			{Platform: "android", Name: "安卓 App", Version: "1.0.1", MinVersion: "1.0.0", FileName: "im-android-1.0.1.apk",
				Size: asize, SHA256: strings.ToUpper(asha), PubDate: pubDate, MinOS: "Android 10 及以上"},
		},
		Web:  &manifestVersion{Version: "1.0.4", MinVersion: "1.0.2"},
		Docs: []manifestDoc{{Title: "开放接口接入指南", Desc: "含根证书导入说明", FileName: "open-guide-1.0.4.pdf"}},
	})
	return f
}

type fakeCA struct{}

func (fakeCA) RootCAInfo() (string, string, time.Time, bool) {
	return "3A:7F:C2", "CN=内网根证书", time.Date(2036, 12, 20, 0, 0, 0, 0, time.UTC), true
}

func get(t *testing.T, r *Release, path string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "im.local:8443"
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	httpapi.NewRouter(NewHandler(r, fakeCA{}).Register).ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return v
}

func TestTauri(t *testing.T) {
	r := standard(t).load(t)
	rec := get(t, r, "/api/v1/client/tauri/windows/x86_64/1.0.3")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	u := decode[protocol.ClientTauriUpdate](t, rec)
	if u.Version != "1.0.4" || u.URL != "http://im.local:8443/api/v1/client/files/im-desktop_1.0.4_x64.msi" ||
		u.Signature != "dW50cnVzdGVkIGNvbW1lbnQ=" || !u.PubDate.Equal(pubDate) || u.Notes == "" {
		t.Errorf("update = %+v", u)
	}
	for _, p := range []string{"windows/x86_64/1.0.4", "windows/x86_64/1.0.10", "windows/i686/1.0.0", "linux/x86_64/1.0.0"} {
		if rec := get(t, r, "/api/v1/client/tauri/"+p); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
			t.Errorf("%s：status = %d", p, rec.Code)
		}
	}
	for _, v := range []string{"1.0", "v1.0.3", "1.0.3-beta", "01.0.3"} {
		if rec := get(t, r, "/api/v1/client/tauri/windows/x86_64/"+v); rec.Code != http.StatusBadRequest {
			t.Errorf("%s：status = %d, want 400", v, rec.Code)
		}
	}
	if rec := get(t, &Release{}, "/api/v1/client/tauri/windows/x86_64/1.0.0"); rec.Code != http.StatusNoContent {
		t.Errorf("没有发布清单时 status = %d, want 204", rec.Code)
	}
}

func TestLatest(t *testing.T) {
	r := standard(t).load(t)
	l := decode[protocol.ClientLatestResponse](t, get(t, r, "/api/v1/client/latest?platform=android&version=1.0.0"))
	if l.LatestVersion != "1.0.1" || l.MinVersion != "1.0.0" || !l.UpdateAvailable || l.UpgradeRequired || l.Package == nil ||
		l.Package.SHA256 != strings.ToLower(l.Package.SHA256) || l.Package.Size != 1500 {
		t.Errorf("android = %+v", l)
	}
	l = decode[protocol.ClientLatestResponse](t, get(t, r, "/api/v1/client/latest?platform=windows&version=1.0.1"))
	if !l.UpdateAvailable || !l.UpgradeRequired {
		t.Errorf("windows 1.0.1 = %+v", l)
	}
	rec := get(t, r, "/api/v1/client/latest?platform=web")
	l = decode[protocol.ClientLatestResponse](t, rec)
	if l.LatestVersion != "1.0.4" || l.UpdateAvailable || l.Package != nil || !strings.Contains(rec.Body.String(), `"package":null`) {
		t.Errorf("web = %s", rec.Body.String())
	}
	l = decode[protocol.ClientLatestResponse](t, get(t, r, "/api/v1/client/latest?platform=harmony&version=1.0.0"))
	if l.LatestVersion != "" || l.UpdateAvailable || l.UpgradeRequired || l.Package != nil {
		t.Errorf("清单里没有鸿蒙：%+v", l)
	}
	for _, q := range []string{"", "?platform=mac", "?platform=web&version=x"} {
		if rec := get(t, r, "/api/v1/client/latest"+q); rec.Code != http.StatusBadRequest {
			t.Errorf("%q：status = %d", q, rec.Code)
		}
	}
}

func TestDownloads(t *testing.T) {
	r := standard(t).load(t)
	d := decode[protocol.ClientDownloadsResponse](t, get(t, r, "/api/v1/client/downloads"))
	if len(d.Packages) != 2 || d.Packages[0].Platform != "windows" || d.Packages[1].Platform != "android" {
		t.Errorf("packages = %+v", d.Packages)
	}
	if len(d.Docs) != 1 || d.Docs[0].URL != "http://im.local:8443/api/v1/client/files/open-guide-1.0.4.pdf" {
		t.Errorf("docs = %+v", d.Docs)
	}
	if d.RootCA.CertURL != "http://im.local/ca/root.crt" || d.RootCA.GuideURL != "http://im.local/ca" || d.RootCA.Subject != "CN=内网根证书" {
		t.Errorf("root_ca = %+v", d.RootCA)
	}
	rec := get(t, &Release{}, "/api/v1/client/downloads")
	if !strings.Contains(rec.Body.String(), `"packages":[]`) || !strings.Contains(rec.Body.String(), `"docs":[]`) {
		t.Errorf("没有发布清单时 = %s", rec.Body.String())
	}
}

func TestFiles(t *testing.T) {
	r := standard(t).load(t)
	rec := get(t, r, "/api/v1/client/files/im-android-1.0.1.apk")
	if rec.Code != http.StatusOK || rec.Body.Len() != 1500 {
		t.Fatalf("status = %d, len = %d", rec.Code, rec.Body.Len())
	}
	h := rec.Header()
	if h.Get("Content-Disposition") != `attachment; filename="im-android-1.0.1.apk"` || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("ETag") == "" {
		t.Errorf("headers = %v", h)
	}
	rec = get(t, r, "/api/v1/client/files/im-android-1.0.1.apk", "Range", "bytes=10-19")
	if rec.Code != http.StatusPartialContent || rec.Body.String() != strings.Repeat("apk", 500)[10:20] {
		t.Errorf("Range：status = %d, body = %q", rec.Code, rec.Body.String())
	}
	rec = get(t, r, "/api/v1/client/files/im-android-1.0.1.apk", "If-None-Match", h.Get("ETag"))
	if rec.Code != http.StatusNotModified {
		t.Errorf("If-None-Match：status = %d", rec.Code)
	}
	// 签名文件、清单本身和清单外的文件都不提供。
	for _, name := range []string{"im-desktop_1.0.4_x64.msi.sig", ManifestName, "..%2Frelease.json", "nope.apk"} {
		if rec := get(t, r, "/api/v1/client/files/"+name); rec.Code != http.StatusNotFound {
			t.Errorf("%s：status = %d, want 404", name, rec.Code)
		}
	}
}

// 文件对不上清单的安装包不提供下载，写服务日志；版本仍按清单返回。
func TestLoadBadPackage(t *testing.T) {
	f := standard(t)
	f.put(t, "im-android-1.0.1.apk", "被改过的内容")
	if err := os.Remove(filepath.Join(f.dir, "im-desktop_1.0.4_x64.msi.sig")); err != nil {
		t.Fatal(err)
	}
	r := f.load(t)
	if rec := get(t, r, "/api/v1/client/files/im-android-1.0.1.apk"); rec.Code != http.StatusNotFound {
		t.Errorf("校验没通过的安装包 status = %d", rec.Code)
	}
	l := decode[protocol.ClientLatestResponse](t, get(t, r, "/api/v1/client/latest?platform=android"))
	if l.LatestVersion != "1.0.1" || l.Package != nil {
		t.Errorf("android = %+v", l)
	}
	if rec := get(t, r, "/api/v1/client/tauri/windows/x86_64/1.0.0"); rec.Code != http.StatusNoContent {
		t.Errorf("没有签名时 status = %d, want 204", rec.Code)
	}
	if !strings.Contains(f.logs.String(), "im-android-1.0.1.apk") || !strings.Contains(f.logs.String(), "签名文件不可用") {
		t.Errorf("logs = %s", f.logs.String())
	}
}

func TestLoadErrors(t *testing.T) {
	r, err := Load("", nil)
	if err != nil || len(r.releases) != 0 {
		t.Fatalf("没有设置目录：%v, %v", r, err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "nope"), slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Error("目录不存在时应返回错误")
	}
	r, err = Load(t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil || len(r.releases) != 0 || r.Close() != nil {
		t.Fatalf("目录里没有清单：%v, %v", r, err)
	}
	for name, m := range map[string]any{
		"格式不对":      "not an object",
		"终端类型不对":    manifest{Packages: []manifestPackage{{Platform: "web", Version: "1.0.0", MinVersion: "1.0.0"}}},
		"版本号不对":     manifest{Packages: []manifestPackage{{Platform: "android", Version: "1.0", MinVersion: "1.0.0"}}},
		"重复":        manifest{Packages: []manifestPackage{{Platform: "android", Version: "1.0.0", MinVersion: "1.0.0"}, {Platform: "android", Version: "1.0.0", MinVersion: "1.0.0"}}},
		"浏览器端版本":    manifest{Web: &manifestVersion{Version: "1.0.0"}},
		"最低版本比最新的高": manifest{Packages: []manifestPackage{{Platform: "android", Version: "1.9.0", MinVersion: "1.10.0"}}},
		"浏览器端最低版本比最新的高": manifest{Web: &manifestVersion{Version: "1.0.0", MinVersion: "1.0.1"}},
	} {
		f := newFixture(t)
		f.manifest(t, m)
		if _, err := Load(f.dir, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
			t.Errorf("%s：应返回错误", name)
		}
	}
	f := newFixture(t)
	f.manifest(t, manifest{Web: &manifestVersion{Version: "1.0.4", MinVersion: "1.0.4"},
		Packages: []manifestPackage{{Platform: "android", Version: "1.10.0", MinVersion: "1.10.0"}}})
	if r, err := Load(f.dir, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil || r.Close() != nil {
		t.Errorf("只能用最新版本：%v", err)
	}
}

func TestSafeName(t *testing.T) {
	for name, want := range map[string]bool{"im-desktop_1.0.4_x64.msi": true, "a": true, "": false, ".": false, "..": false,
		"../x": false, `a\b`: false, "a/b": false, "a..b": false, ".hidden": false, `a"b`: false, "安装包.apk": false} {
		if got := safeName(name); got != want {
			t.Errorf("safeName(%q) = %v", name, got)
		}
	}
	if compareVersions("1.0.10", "1.0.9") != 1 || compareVersions("1.2.0", "1.10.0") != -1 || compareVersions("2.0.0", "2.0.0") != 0 {
		t.Error("compareVersions 应按数字比较")
	}
}

func TestUpgradeRequired(t *testing.T) {
	r := standard(t).load(t)
	e := r.UpgradeRequired("windows", "1.0.1", "https://im.local")
	if e == nil || e.Code != protocol.CodeClientUpgradeRequired || e.Details["min_version"] != "1.0.2" ||
		e.Details["latest_version"] != "1.0.4" ||
		e.Details["download_url"] != "https://im.local/api/v1/client/files/im-desktop_1.0.4_x64.msi" {
		t.Errorf("windows 1.0.1 = %+v", e)
	}
	if e := r.UpgradeRequired("web", "1.0.0", "https://im.local"); e == nil || e.Details["download_url"] != nil {
		t.Errorf("web 1.0.0 = %+v，浏览器端没有 download_url", e)
	}
	for _, c := range [][2]string{{"windows", "1.0.2"}, {"windows", "1.0.10"}, {"harmony", "0.0.1"}} {
		if e := r.UpgradeRequired(c[0], c[1], ""); e != nil {
			t.Errorf("%v = %+v，不应要求升级", c, e)
		}
	}
	if e := (&Release{}).UpgradeRequired("windows", "0.0.1", ""); e != nil {
		t.Errorf("没有发布清单时不应限制：%+v", e)
	}
	for _, c := range []struct {
		platform, version string
		want              bool
	}{{"windows", "1.0.3", true}, {"windows", "1.0.4", false}, {"windows", "1.0.10", false}, {"windows", "", false}, {"harmony", "0.0.1", false}} {
		if got := r.Outdated(c.platform, c.version); got != c.want {
			t.Errorf("Outdated(%s, %s) = %v", c.platform, c.version, got)
		}
	}
	if (*Release)(nil).Outdated("windows", "0.0.1") {
		t.Error("没有发布清单时不算旧版本")
	}
	if !ValidVersion("1.0.4") || ValidVersion("1.0") || ValidVersion("v1.0.4") {
		t.Error("ValidVersion")
	}
}
