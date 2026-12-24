package sso

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/open"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

var t0 = time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)

type env struct {
	conn   *sql.DB
	svc    *Service
	h      http.Handler
	now    time.Time
	logs   bytes.Buffer
	st     *fakeSettings
	kv     map[string]string
	ttl    map[string]time.Duration
	down   error // Redis 出错
	audits []auth.AuditEntry
}

func (e *env) Record(_ context.Context, a auth.AuditEntry) { e.audits = append(e.audits, a) }

func (e *env) Set(_ context.Context, key, value string, ttl time.Duration) error {
	if e.down == nil {
		e.kv[key], e.ttl[key] = value, ttl
	}
	return e.down
}

func (e *env) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := e.kv[key]
	return v, ok && e.down == nil, e.down
}

func (e *env) Del(_ context.Context, keys ...string) error {
	for _, k := range keys {
		delete(e.kv, k)
	}
	return e.down
}

func (e *env) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if _, ok := e.kv[key]; ok {
		return false, e.down
	}
	return true, e.Set(ctx, key, value, ttl)
}

func (e *env) TakeOnce(ctx context.Context, kind, code string) (string, bool, error) {
	v, ok, err := e.Get(ctx, kind+":"+code)
	return v, ok, errors.Join(err, e.Del(ctx, kind+":"+code))
}

func (e *env) PutOnce(ctx context.Context, kind, code, value string, ttl time.Duration) error {
	return e.Set(ctx, kind+":"+code, value, ttl)
}

var hasher = &auth.Hasher{Time: 1, Memory: 64, Threads: 1}

type orgCache struct{ *org.Cache }

func kek(t *testing.T, fill byte) *file.KEK {
	t.Helper()
	k, err := file.NewKEK(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{conn: mysqltest.New(t), now: t0, kv: map[string]string{}, ttl: map[string]time.Duration{}, st: &fakeSettings{protocol.SSOSettings{SessionTTL: 8 * 3600, IdleTimeout: 2 * 3600}}}
	now := func() time.Time { return e.now }
	cache := orgCache{org.NewCache(org.NewMySQLStore(e.conn))}
	apps := open.New(open.Config{DB: e.conn, Org: cache, Sealer: kek(t, 7), Now: now})
	sessions, store := NewSessions(e.st, e), auth.NewMySQLStore(e.conn)
	store.SetSSO(sessions)
	accounts := auth.New(auth.Config{Store: store, Auditor: e, Hasher: hasher, Now: now})
	e.svc = New(Config{DB: e.conn, Sealer: kek(t, 7), Issuer: "https://im.local", Sessions: sessions, Apps: apps, Org: cache,
		Accounts: accounts, KV: e, Auditor: e, Now: now,
		Log: slog.New(slog.NewTextHandler(&e.logs, nil))})
	h := NewHandler(e.svc)
	h.SetAdmin([]gin.HandlerFunc{func(c *gin.Context) {
		if c.GetHeader("X-Test-User") != "9" {
			c.AbortWithStatus(http.StatusForbidden)
		}
	}}, func(*gin.Context) int64 { return 9 })
	e.h = httpapi.NewRouter(h.Register, auth.NewHandler(accounts).Register)
	return e
}

func (e *env) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// get 发一次 GET，把响应解析到 out。
func (e *env) get(t *testing.T, path string, want int, out any) http.Header {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != want {
		t.Fatalf("%s = %d %s，应为 %d", path, w.Code, w.Body, want)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
	return w.Header()
}

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// verify 像接入系统那样验一个 JWT：按 kid 从 JWKS 找公钥，验签名，把声明解析到 claims；返回 typ。
func (e *env) verify(t *testing.T, token string, claims any) string {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("不是 JWT：%s", token)
	}
	var head struct{ Alg, Kid, Typ string }
	if err := json.Unmarshal(unb64(t, parts[0]), &head); err != nil || head.Alg != "RS256" {
		t.Fatalf("头部 = %+v %v", head, err)
	}
	var set protocol.SSOJWKS
	e.get(t, "/oauth2/jwks", 200, &set)
	for _, k := range set.Keys {
		if k.Kid != head.Kid {
			continue
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(unb64(t, k.N)), E: int(new(big.Int).SetBytes(unb64(t, k.E)).Int64())}
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], unb64(t, parts[2])); err != nil {
			t.Fatalf("验签失败：%v", err)
		}
		if err := json.Unmarshal(unb64(t, parts[1]), claims); err != nil {
			t.Fatal(err)
		}
		return head.Typ
	}
	t.Fatalf("JWKS 里没有 %s", head.Kid)
	return ""
}

func TestDiscovery(t *testing.T) {
	e := newEnv(t)
	var d protocol.SSODiscovery
	e.get(t, "/.well-known/openid-configuration", 200, &d)
	if d.Issuer != "https://im.local" || d.AuthorizationEndpoint != "https://im.local/oauth2/authorize" || d.JWKSURI != "https://im.local/oauth2/jwks" ||
		strings.Join(d.CodeChallengeMethodsSupported, " ") != "S256" || !d.BackchannelLogoutSupported {
		t.Errorf("发现文档 = %+v", d)
	}
	e.svc.Issuer = "" // 本机开发没有 HTTPS
	e.get(t, "/.well-known/openid-configuration", 200, &d)
	if d.TokenEndpoint != "http://example.com/oauth2/token" {
		t.Errorf("换令牌的地址 = %s", d.TokenEndpoint)
	}
}

func TestKeys(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup // 两个进程同时第一次启动，只留一把
	for range 2 {
		s := New(e.svc.Config)
		wg.Go(func() { s.Warm(context.Background()) })
	}
	wg.Wait()
	if e.logs.Len() > 0 {
		t.Fatal(e.logs.String())
	}
	var set protocol.SSOJWKS
	h := e.get(t, "/oauth2/jwks", 200, &set)
	if len(set.Keys) != 1 || set.Keys[0].Kid != "k-20270111-01" || set.Keys[0].Kty != "RSA" || set.Keys[0].E != "AQAB" || h.Get("Cache-Control") != "max-age=300" {
		t.Fatalf("JWKS = %+v，缓存 %q", set, h.Get("Cache-Control"))
	}
	var enc string
	if err := e.conn.QueryRow("SELECT private_enc FROM sso_keys").Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if _, err := kek(t, 7).Open("sso_key:k-20270111-01", []byte(enc)); err != nil {
		t.Errorf("私钥要用主密钥加密：%v", err)
	}
	old, err := e.svc.sign(context.Background(), "JWT", map[string]string{"sub": "21"})
	if err != nil {
		t.Fatal(err)
	}

	// 换了新的以后用新的签，旧的到期前还能验签。
	if _, err := e.svc.rotate(context.Background(), Actor{}); err != nil {
		t.Fatal(err)
	}
	fresh, err := e.svc.sign(context.Background(), "logout+jwt", map[string]string{"sub": "9"})
	if err != nil {
		t.Fatal(err)
	}
	var claims struct{ Sub string }
	if typ := e.verify(t, old, &claims); claims.Sub != "21" || typ != "JWT" {
		t.Errorf("旧的 = %+v %s", claims, typ)
	}
	if typ := e.verify(t, fresh, &claims); claims.Sub != "9" || typ != "logout+jwt" {
		t.Errorf("新的 = %+v %s", claims, typ)
	}
	if e.get(t, "/oauth2/jwks", 200, &set); len(set.Keys) != 2 || set.Keys[0].Kid != "k-20270111-02" {
		t.Errorf("JWKS = %+v", set)
	}
	e.now = t0.Add(24 * time.Hour)
	if e.get(t, "/oauth2/jwks", 200, &set); len(set.Keys) != 1 {
		t.Errorf("旧密钥 24 小时后要从 JWKS 去掉：%+v", set)
	}

	// 主密钥不对时说清楚是哪一把，不生成新的。
	bad := New(Config{DB: e.conn, Sealer: kek(t, 8), Now: e.svc.Now, Log: e.svc.Log})
	bad.Warm(context.Background())
	if !strings.Contains(e.logs.String(), "解不开签名密钥 k-20270111-02") {
		t.Errorf("日志 = %s", e.logs.String())
	}
	e.h = httpapi.NewRouter(NewHandler(bad).Register)
	var fail protocol.SSOOAuthError
	if e.get(t, "/oauth2/jwks", 500, &fail); fail.Error != "server_error" {
		t.Errorf("错误 = %+v", fail)
	}
}
