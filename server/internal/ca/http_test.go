package ca

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func TestHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	a, _ := newAuthority(t, &now)
	r := gin.New()
	noLogin := func(*gin.Context) {}
	NewHandler(New(Config{Authority: a}), noLogin, nil).Register(r)
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://im.example.internal:8080"+path, nil))
		return w
	}
	var certs protocol.CACertsResponse
	if err := json.Unmarshal(get(r, "/api/v1/ca/certs").Body.Bytes(), &certs); err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(certs.RootPEM))
	sum := sha256.Sum256(block.Bytes)
	if certs.RootSHA256 != hex.EncodeToString(sum[:]) || !strings.Contains(certs.DeviceCAPEM, "BEGIN CERTIFICATE") {
		t.Errorf("certs = %+v", certs)
	}
	fp, subject, until, _ := a.RootCAInfo()
	if strings.ToLower(strings.ReplaceAll(fp, ":", "")) != certs.RootSHA256 || subject != "CN=局域网聊天工作台 内网根证书" {
		t.Errorf("根证书信息 = %s %s", fp, subject)
	}

	plain := a.PlainHandler(":443")
	for _, h := range []http.Handler{r, plain} {
		w := get(h, "/ca")
		for _, want := range []string{fp, subject, until.Format("2006-01-02"), `href="/ca/root.crt"`, `href="/ca/root.pem"`,
			// 指纹是 DER 的：算文件哈希的命令对 PEM 不适用，要另给算法
			`\root.crt").Hash`, `openssl x509 -in root.pem -noout -fingerprint -sha256`} {
			if !strings.Contains(w.Body.String(), want) {
				t.Errorf("下载页没有 %s：%d", want, w.Code)
			}
		}
		// 80 端口上别的地址都会跳转，页面不能引用别的文件
		if m := regexp.MustCompile(`(?i)<(script|link|img|iframe)|url\(|@import|https?://`).FindString(w.Body.String()); m != "" {
			t.Errorf("下载页引用了别的文件：%s", m)
		}
		if w := get(h, "/ca/root.crt"); !slices.Equal(w.Body.Bytes(), block.Bytes) || w.Header().Get("Content-Type") != "application/x-x509-ca-cert" {
			t.Errorf("root.crt = %d %v", w.Code, w.Header())
		}
		if w := get(h, "/ca/root.pem"); w.Body.String() != certs.RootPEM {
			t.Errorf("root.pem = %d", w.Code)
		}
	}
	for addr, want := range map[string]string{":443": "https://im.example.internal/api/v1/auth/me?x=1",
		":8443": "https://im.example.internal:8443/api/v1/auth/me?x=1"} {
		if w := get(a.PlainHandler(addr), "/api/v1/auth/me?x=1"); w.Code != http.StatusFound || w.Header().Get("Location") != want {
			t.Errorf("%s 跳转 = %d %s", addr, w.Code, w.Header().Get("Location"))
		}
	}

	none := gin.New()
	NewHandler(New(Config{}), noLogin, nil).Register(none)
	if w := get(none, "/ca/root.crt"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("没有证书时 = %d", w.Code)
	}
}

// 真的用 TLS 连一次：只信任根证书的客户端能连上，不信任的连不上。
func TestTLS(t *testing.T) {
	now := time.Now()
	a, dir := newAuthority(t, &now)
	if err := IssueServer(dir, []string{"127.0.0.1"}, now); err != nil {
		t.Fatal(err)
	}
	if err := a.refreshServer(); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{TLSConfig: a.TLSConfig(), ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })}
	go func() { _ = srv.ServeTLS(l, "", "") }()
	defer func() { _ = srv.Close() }()
	pool := x509.NewCertPool()
	pool.AddCert(a.root)
	for _, tc := range []struct {
		roots *x509.CertPool
		ok    bool
	}{{pool, true}, {x509.NewCertPool(), false}} {
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: tc.roots, MinVersion: tls.VersionTLS12}}}
		resp, err := c.Get("https://" + l.Addr().String())
		if resp != nil {
			_ = resp.Body.Close()
		}
		if (err == nil) != tc.ok {
			t.Errorf("ok = %v，err = %v", tc.ok, err)
		}
	}
	old, err := tls.Dial("tcp", l.Addr().String(), &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}) //nolint:gosec // 就是要用旧版本连，应当连不上
	if err == nil {
		_ = old.Close()
		t.Error("TLS 1.1 也能连上")
	}
}
