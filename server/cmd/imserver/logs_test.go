package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"im/server/internal/auth"
	"im/server/internal/config"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

// logBuffer 收下服务的全部日志。
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// apiClient 调用测试里启动的服务。
type apiClient struct {
	t           *testing.T
	addr, token string
}

func (a *apiClient) do(method, path string, body, out any) int {
	a.t.Helper()
	raw, ok := body.([]byte)
	if !ok {
		raw, _ = json.Marshal(body)
	}
	req, err := http.NewRequest(method, "http://"+a.addr+path, bytes.NewReader(raw))
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if ok {
		req.Header.Set(protocol.UploadChunkSHA256Header, sum(raw))
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	if out != nil {
		_ = json.Unmarshal(data, out)
	}
	return resp.StatusCode
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// 验收：按正式的方式启动服务，走一遍登录、发消息、上传下载、搜索和各种出错，
// 日志里没有密码、令牌、下载票据、机器人密钥、消息和文件正文、搜索关键词，也没有各个依赖服务的密码。
func TestLogsHaveNoSecrets(t *testing.T) {
	conn, dsn := mysqltest.NewDSN(t)
	logs := &logBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)

	const first, second, wrong, text, file, word = "First-Key-31", "Second-Key-32", "Wrong-Key-33", "绝密甲乙丙丁", "文件正文戊己庚", "机密关键词"
	robot := strings.Repeat("Rb7", 14) + "x"
	secrets := []string{first, second, wrong, text, file, word, robot, "Rabbit-Key", "Es-Key-35"}
	hash, err := (&auth.Hasher{Time: 1, Memory: 64, Threads: 1}).Hash(first)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := conn.Exec(`INSERT INTO users (username, display_name, password_hash, status, source, must_change_password, created_at, updated_at)
		VALUES ('IT0002', '李娜', ?, 'active', 'manual', 0, ?, ?)`, hash, now, now); err != nil {
		t.Fatal(err)
	}
	// 搜索服务出错时把收到的内容原样放进错误说明，和真的 Elasticsearch 一样。
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "parsing_exception", "reason": string(body)}})
	}))
	defer search.Close()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keys", "kek"), []byte(base64.StdEncoding.EncodeToString(make([]byte, 32))), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := &apiClient{t: t, addr: ln.Addr().String()}
	_ = ln.Close()
	redis := os.Getenv("IM_TEST_REDIS_ADDR")
	cfg := config.Config{HTTPAddr: a.addr, ShutdownTimeout: 5 * time.Second, MySQLDSN: dsn, RedisAddr: redis, RedisPassword: os.Getenv("IM_TEST_REDIS_PASSWORD"), //nolint:gosec // 地址里的口令是编的，只用来看它会不会写进日志
		RabbitMQURL: "amqp://im:Rabbit-Key%zz@127.0.0.1:1/", ESURL: search.URL, ESUser: "elastic", ESPassword: "Es-Key-35", DataDir: dir}
	if redis == "" {
		cfg.RedisAddr = "127.0.0.1:1"
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg) }()
	for range 100 {
		if c, err := net.Dial("tcp", a.addr); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	login := func(key string) (int, protocol.AuthLoginResponse) {
		var r protocol.AuthLoginResponse
		code := a.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: "IT0002", Password: key, Device: protocol.AuthLoginDevice{Platform: "windows"}}, &r)
		return code, r
	}
	if code, _ := login(wrong); code != http.StatusUnauthorized {
		t.Fatalf("密码不对 = %d", code)
	}
	code, res := login(first)
	if code != http.StatusOK || res.AccessToken == "" {
		t.Fatalf("登录 = %d，日志 %s", code, logs)
	}
	a.token = res.AccessToken
	secrets = append(secrets, res.AccessToken, res.RefreshToken)

	var conv protocol.Conv
	a.do("POST", "/api/v1/convs/self", nil, &conv)
	sent := 0
	send := func(ws *websocket.Conn) string {
		content, _ := json.Marshal(map[string]string{"text": text})
		sent++
		id := fmt.Sprintf("0193f2c4-7a1e-7c3b-9f00-%012d", sent)
		if err := ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"t":"msg.send","id":2,"d":{"id":%q,"conv_id":%d,"kind":"text","content":%s}}`, id, conv.ID, content)); err != nil {
			t.Fatal(err)
		}
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var f protocol.Frame
			if _ = json.Unmarshal(data, &f); f.ID == 2 {
				return string(data)
			}
		}
	}
	dial := func(token string) *websocket.Conn {
		ws, resp, err := websocket.Dial(ctx, "ws://"+a.addr+"/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err := ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"t":"auth","id":1,"d":{"token":%q,"device_id":%q,"client_version":"1.0.0"}}`, token, res.DeviceID)); err != nil {
			t.Fatal(err)
		}
		return ws
	}
	bad := "at_" + strings.Repeat("Zq9", 12)
	secrets = append(secrets, bad)
	refused := dial(bad)
	_, _, _ = refused.Read(ctx)
	_ = refused.CloseNow()
	ws := dial(res.AccessToken)
	defer func() { _ = ws.CloseNow() }()
	if got := send(ws); !strings.Contains(got, `"seq":1`) {
		t.Fatalf("发消息 = %s", got)
	}

	var up protocol.UploadSession
	a.do("POST", "/api/v1/files/uploads", protocol.UploadCreateRequest{Name: "a.txt", Size: int64(len(file)), SHA256: sum([]byte(file)), Purpose: "chat", ConvID: conv.ID}, &up)
	a.do("PUT", "/api/v1/files/uploads/"+up.UploadID+"/chunks/0", []byte(file), nil)
	if code := a.do("POST", "/api/v1/files/uploads/"+up.UploadID+"/complete", nil, &up); code != http.StatusOK || up.File == nil {
		t.Fatalf("上传 = %d %+v", code, up)
	}
	ticket := protocol.FileDownloadTicketResponse{Ticket: "dt_" + strings.Repeat("Wx8", 12)}
	if code := a.do("POST", fmt.Sprintf("/api/v1/files/%d/download-ticket", up.File.ID), nil, &ticket); redis != "" && code != http.StatusOK {
		t.Errorf("申请票据 = %d", code)
	}
	secrets = append(secrets, ticket.Ticket)
	for range 2 { // 第二次票据已经作废
		a.do("GET", fmt.Sprintf("/api/v1/files/%d/download?ticket=%s", up.File.ID, ticket.Ticket), nil, nil)
	}
	if code := a.do("GET", "/api/v1/search/messages?q="+word, nil, nil); code < 400 {
		t.Errorf("搜索服务出错时 = %d", code)
	}
	a.do("POST", "/hooks/robot/"+robot, map[string]string{"text": text}, nil)
	a.do("GET", "/readyz", nil, nil)
	var fresh protocol.AuthRefreshResponse
	a.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID}, &fresh)
	a.token = fresh.AccessToken
	secrets = append(secrets, fresh.AccessToken, fresh.RefreshToken)
	if code := a.do("POST", "/api/v1/auth/password", protocol.AuthChangePasswordRequest{OldPassword: first, NewPassword: second}, nil); code >= 300 {
		t.Errorf("改密 = %d", code)
	}
	// 数据库出错：失败的语句和参数也不能写进日志
	for _, table := range []string{"messages", "users"} {
		if _, err := conn.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	if got := send(ws); !strings.Contains(got, `"internal"`) {
		t.Errorf("数据库出错时发消息 = %s", got)
	}
	if code, _ := login(second); code != http.StatusInternalServerError {
		t.Errorf("数据库出错时登录 = %d", code)
	}
	_ = ws.CloseNow()
	stop()
	if err := <-done; err != nil {
		t.Errorf("停止服务：%v", err)
	}

	got := logs.String()
	for _, want := range []string{`"path":"/api/v1/auth/login","status":401`, `"path":"/hooks/robot/***","status":404`, `"query":"q=***"`, `"query":"ticket=***"`,
		`"user_id":1`, "WebSocket 认证失败", "处理 WebSocket 请求出错", "auth request failed", "search request failed", "RabbitMQ 地址的格式不对"} {
		if !strings.Contains(got, want) {
			t.Errorf("日志里没有 %s", want)
		}
	}
	for _, s := range secrets {
		for _, form := range []string{s, strings.Trim(fmt.Sprintf("%+q", s), `"`), s[strings.Index(s, "_")+1:]} { // 原文、转义过的、令牌去掉前缀
			if i := strings.Index(got, form); form != "" && i >= 0 {
				t.Errorf("日志里有 %q：…%s", s, got[max(0, i-200):min(len(got), i+80)])
			}
		}
	}
}
