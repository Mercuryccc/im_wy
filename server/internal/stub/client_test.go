package stub

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// clientGet 发一个不登录的 GET，可带额外请求头；url 可以是完整地址或路径。
func clientGet(t *testing.T, srv *httptest.Server, url string, header map[string]string) (int, http.Header, []byte) {
	t.Helper()
	if strings.HasPrefix(url, "/") {
		url = srv.URL + url
	}
	req, err := http.NewRequest(http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, b
}

func TestClientTauri(t *testing.T) {
	_, srv := newTestServer(t)
	st, _, b := clientGet(t, srv, "/api/v1/client/tauri/windows/x86_64/1.0.3", nil)
	u := decode[protocol.ClientTauriUpdate](t, b)
	if st != http.StatusOK || u.Version != "1.0.4" || u.URL != srv.URL+"/api/v1/client/files/im-desktop_1.0.4_x64.msi" ||
		u.Signature == "" || u.PubDate.IsZero() || u.Notes == "" {
		t.Fatalf("tauri = %d %s", st, b)
	}
	for _, path := range []string{"windows/x86_64/1.0.4", "windows/x86_64/2.0.0", "windows/aarch64/1.0.3", "linux/x86_64/1.0.3"} {
		if st, _, b := clientGet(t, srv, "/api/v1/client/tauri/"+path, nil); st != http.StatusNoContent || len(b) != 0 {
			t.Errorf("%s = %d %s", path, st, b)
		}
	}
	for _, v := range []string{"1.0", "01.0.3", "1.0.3-beta"} {
		if st, _, _ := clientGet(t, srv, "/api/v1/client/tauri/windows/x86_64/"+v, nil); st != http.StatusBadRequest {
			t.Errorf("%s = %d", v, st)
		}
	}
}

func TestClientLatest(t *testing.T) {
	_, srv := newTestServer(t)
	latest := func(q string) protocol.ClientLatestResponse {
		r := call(t, srv, http.MethodGet, "/api/v1/client/latest?"+q, "", "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("latest %s = %d %s", q, r.status, r.body)
		}
		return decode[protocol.ClientLatestResponse](t, r.body)
	}
	a := latest("platform=android&version=1.0.0")
	if a.LatestVersion != "1.0.1" || a.MinVersion != "1.0.0" || !a.UpdateAvailable || a.UpgradeRequired || a.Package == nil ||
		a.Package.FileName != "im-android-1.0.1.apk" || a.Package.Name != "安卓 App" || a.Package.Size == 0 || len(a.Package.SHA256) != 64 {
		t.Fatalf("android = %+v", a)
	}
	if w := latest("platform=windows&version=1.0.1"); !w.UpdateAvailable || !w.UpgradeRequired || w.Package == nil {
		t.Fatalf("windows 1.0.1 = %+v", w)
	}
	if w := latest("platform=windows&version=1.0.10"); w.UpdateAvailable || w.UpgradeRequired { // 按数字比较，不按字符串
		t.Fatalf("windows 1.0.10 = %+v", w)
	}
	if w := latest("platform=windows"); w.UpdateAvailable || w.UpgradeRequired {
		t.Fatalf("windows without version = %+v", w)
	}
	for _, p := range []string{"web", "harmony"} {
		if r := call(t, srv, http.MethodGet, "/api/v1/client/latest?platform="+p, "", "", nil); !bytes.Contains(r.body, []byte(`"package":null`)) {
			t.Fatalf("%s = %s", p, r.body)
		}
	}
	for _, q := range []string{"", "platform=mac", "platform=web&version=1.0"} {
		apiErr(t, call(t, srv, http.MethodGet, "/api/v1/client/latest?"+q, "", "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
}

func TestClientDownloadsAndFiles(t *testing.T) {
	_, srv := newTestServer(t)
	r := call(t, srv, http.MethodGet, "/api/v1/client/downloads", "", "", nil)
	d := decode[protocol.ClientDownloadsResponse](t, r.body)
	if r.status != http.StatusOK || len(d.Packages) != 2 || d.Packages[0].Platform != protocol.PlatformWindows ||
		d.Packages[1].Platform != protocol.PlatformAndroid || len(d.Docs) != 2 ||
		d.RootCA.CertURL != "http://127.0.0.1/ca/root.crt" || d.RootCA.GuideURL != "http://127.0.0.1/ca" ||
		len(d.RootCA.SHA256Fingerprint) != 95 || d.RootCA.Subject == "" || d.RootCA.NotAfter.IsZero() {
		t.Fatalf("downloads = %d %s", r.status, r.body)
	}

	// 安装包的大小和 SHA-256 与下载到的内容一致。
	for _, p := range d.Packages {
		st, h, b := clientGet(t, srv, p.URL, nil)
		sum := sha256.Sum256(b)
		if st != http.StatusOK || int64(len(b)) != p.Size || hex.EncodeToString(sum[:]) != p.SHA256 ||
			!strings.HasPrefix(h.Get("Content-Disposition"), "attachment") || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("ETag") == "" {
			t.Fatalf("%s = %d %v", p.FileName, st, h)
		}
		if st, _, part := clientGet(t, srv, p.URL, map[string]string{"Range": "bytes=10-19"}); st != http.StatusPartialContent || !bytes.Equal(part, b[10:20]) {
			t.Fatalf("%s range = %d %q", p.FileName, st, part)
		}
		if st, _, _ := clientGet(t, srv, p.URL, map[string]string{"If-None-Match": h.Get("ETag")}); st != http.StatusNotModified {
			t.Fatalf("%s etag = %d", p.FileName, st)
		}
	}
	if st, _, b := clientGet(t, srv, d.Docs[0].URL, nil); st != http.StatusOK || !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Fatalf("doc = %d", st)
	}
	for _, name := range []string{"nope.msi", "..%2f..%2fgo.mod", "release.json"} {
		apiErr(t, call(t, srv, http.MethodGet, "/api/v1/client/files/"+name, "", "", nil), http.StatusNotFound, protocol.CodeNotFound)
	}
}
