package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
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
	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"

	"im/server/internal/auth"
	"im/server/internal/config"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

// logBuffer 收下服务经 slog、标准库 log 写的日志，还有 Redis、MySQL 驱动自己的（见 driverLog）。直接写标准错误的收不到，服务里没有这样写的。
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// driverLog 把驱动自己的日志转给 slog，原来是直接写标准错误的。
type driverLog struct{}

func (driverLog) Printf(_ context.Context, format string, v ...any) {
	slog.Info("redis: " + fmt.Sprintf(format, v...))
}

func (driverLog) Print(v ...any) { slog.Info("mysql: " + fmt.Sprint(v...)) }

func init() { // 在有连接以前换掉
	redis.SetLogger(driverLog{})
	_ = mysql.SetLogger(driverLog{})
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
	last        []byte // 最近一次的响应
}

// form 是一个编好的表单请求体。
type form struct {
	kind string
	data []byte
}

// do 发一个请求，返回状态。body 是 []byte 时当作文件的一块，form 是表单，其余按 JSON。
func (a *apiClient) do(method, path string, body, out any) int {
	a.t.Helper()
	kind, chunk := "application/json", false
	var raw []byte
	switch b := body.(type) {
	case []byte:
		raw, chunk = b, true
	case form:
		raw, kind = b.data, b.kind
	default:
		raw, _ = json.Marshal(body)
	}
	req, err := http.NewRequest(method, "http://"+a.addr+path, bytes.NewReader(raw))
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if chunk {
		req.Header.Set(protocol.UploadChunkSHA256Header, sum(raw))
	} else {
		req.Header.Set("Content-Type", kind)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	a.last, _ = io.ReadAll(resp.Body)
	if out != nil {
		_ = json.Unmarshal(a.last, out)
	}
	return resp.StatusCode
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// logEnv 是按正式方式组装的一套服务和它的全部日志。数据库是真的；Elasticsearch、Office 转换、模型平台和接入系统
// 都是 outside，出错时把收到的内容原样放进错误说明，和真的一样。
type logEnv struct {
	apiClient
	conn    *sql.DB
	logs    *logBuffer
	outside *httptest.Server
	cfg     config.Config
	secrets []string // 不能出现在日志里的
	ids     int      // 用过几个消息 ID
}

// newLogEnv 建好系统管理员 IT0002（密码 key）和 IT0003；outside 先交给 reply 处理，它返回 false 时回显收到的内容。
func newLogEnv(t *testing.T, key string, reply func(w http.ResponseWriter, r *http.Request, body []byte) bool) *logEnv {
	t.Helper()
	conn, dsn := mysqltest.NewDSN(t)
	e := &logEnv{conn: conn, logs: &logBuffer{}, secrets: []string{key, "Es-Key-35", "绝密甲乙丙丁"}}
	e.t = t
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if b, ok := a.Value.Any().([]byte); ok { // 不然写成 base64，认不出来
			a.Value = slog.StringValue(string(b))
		}
		return a
	}})))
	t.Cleanup(func() { slog.SetDefault(old) })
	hash, err := (&auth.Hasher{Time: 1, Memory: 64, Threads: 1}).Hash(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO departments (id, name, path, source, created_at, updated_at) VALUES (1, '本单位', '/', 'manual', NOW(), NOW())",
		"INSERT INTO users (id, username, display_name, password_hash, status, source, must_change_password, created_at, updated_at) VALUES (1, 'IT0002', '李娜', ?, 'active', 'manual', 0, NOW(), NOW())",
		"INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at) VALUES (2, 'IT0003', '王强', '', 'active', 'manual', NOW(), NOW())",
		"INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (1, 1, 1), (2, 1, 1)",
		"INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (1, 'sysadmin', 0, NOW())",
	} {
		var args []any
		if strings.Contains(q, "?") {
			args = []any{hash}
		}
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	e.outside = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if reply != nil && reply(w, r, body) {
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "parsing_exception", "reason": string(body), "message": string(body) + r.Header.Get("Authorization")}})
	}))
	t.Cleanup(e.outside.Close)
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
	e.addr = ln.Addr().String()
	_ = ln.Close()
	e.cfg = config.Config{HTTPAddr: e.addr, ShutdownTimeout: 5 * time.Second, MySQLDSN: dsn, RedisAddr: cmp.Or(os.Getenv("IM_TEST_REDIS_ADDR"), "127.0.0.1:1"), RedisPassword: os.Getenv("IM_TEST_REDIS_PASSWORD"),
		ESURL: e.outside.URL, ESUser: "elastic", ESPassword: e.secrets[1], DataDir: dir}
	return e
}

// start 在后台运行 run，返回停下它的函数；1 分钟还没停下就算失败，不等到整个测试超时。
func (e *logEnv) start(run func(context.Context, config.Config) error) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, e.cfg) }()
	return sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				e.t.Errorf("停止服务：%v", err)
			}
		case <-time.After(time.Minute):
			e.t.Errorf("服务 1 分钟还没停下，日志 %s", e.logs)
		}
	})
}

// until 等到 ok 为真，最多 30 秒。
func (e *logEnv) until(what string, ok func() bool) {
	e.t.Helper()
	for range 300 {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	e.t.Fatalf("没有等到%s，日志 %s", what, e.logs)
}

func (e *logEnv) login(key string) (int, protocol.AuthLoginResponse) {
	e.t.Helper()
	var r protocol.AuthLoginResponse
	code := e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: "IT0002", Password: key, Device: protocol.AuthLoginDevice{Platform: "windows"}}, &r)
	return code, r
}

// signIn 等服务起来，用 key 登录。
func (e *logEnv) signIn(key string) protocol.AuthLoginResponse {
	e.t.Helper()
	e.until("服务起来", func() bool {
		c, err := net.Dial("tcp", e.addr)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	code, res := e.login(key)
	if code != http.StatusOK || res.AccessToken == "" {
		e.t.Fatalf("登录 = %d，日志 %s", code, e.logs)
	}
	e.token = res.AccessToken
	e.secrets = append(e.secrets, res.AccessToken, res.RefreshToken)
	return res
}

// must 调接口，状态不是 want 时失败。
func (e *logEnv) must(want int, method, path string, body, out any) {
	e.t.Helper()
	if code := e.do(method, path, body, out); code != want {
		e.t.Fatalf("%s %s = %d %.300s，应为 %d，日志 %s", method, path, code, e.last, want, e.logs)
	}
}

// upload 传一个文件，返回文件 ID。
func (e *logEnv) upload(req protocol.UploadCreateRequest, data []byte) int64 {
	e.t.Helper()
	var up protocol.UploadSession
	req.Size, req.SHA256 = int64(len(data)), sum(data)
	e.do("POST", "/api/v1/files/uploads", req, &up)
	e.do("PUT", "/api/v1/files/uploads/"+up.UploadID+"/chunks/0", data, nil)
	e.must(http.StatusOK, "POST", "/api/v1/files/uploads/"+up.UploadID+"/complete", nil, &up)
	return up.File.ID
}

// dial 建一条 WebSocket 连接，发出 auth，不等结果。
func (e *logEnv) dial(token, deviceID string) *websocket.Conn {
	e.t.Helper()
	ws, resp, err := websocket.Dial(e.t.Context(), "ws://"+e.addr+"/ws", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err := ws.Write(e.t.Context(), websocket.MessageText, fmt.Appendf(nil, `{"t":"auth","id":1,"d":{"token":%q,"device_id":%q,"client_version":"1.0.0"}}`, token, deviceID)); err != nil {
		e.t.Fatal(err)
	}
	return ws
}

// newID 是一个没有用过的消息 ID。
func (e *logEnv) newID() string {
	e.ids++
	return fmt.Sprintf("0193f2c4-7a1e-7c3b-9f00-%012d", e.ids)
}

// write 发一条文字消息，帧的编号是 2，不等结果。
func (e *logEnv) write(ws *websocket.Conn, conv int64, content protocol.TextContent) {
	e.t.Helper()
	raw, _ := json.Marshal(content)
	if err := ws.Write(e.t.Context(), websocket.MessageText, fmt.Appendf(nil, `{"t":"msg.send","id":2,"d":{"id":%q,"conv_id":%d,"kind":"text","content":%s}}`, e.newID(), conv, raw)); err != nil {
		e.t.Fatal(err)
	}
}

// secretForms 是一个密钥在日志里可能的几种写法：原文、转义过的、令牌去掉前缀的。前缀最长的是 oat_、sat_；
// 后面的“_”是随机内容里的，从那里截断只剩一两个字母，会和别的日志对上。
func secretForms(s string) []string {
	forms := []string{s, strings.Trim(fmt.Sprintf("%+q", s), `"`)}
	if i := strings.Index(s, "_"); i >= 0 && i < 4 {
		forms = append(forms, s[i+1:])
	}
	return forms
}

func TestSecretForms(t *testing.T) {
	for s, want := range map[string]string{"oat_Zm9v": "Zm9v", "rt_a_b": "a_b", "Zm9vYmFyYmF6_Y": "Zm9vYmFyYmF6_Y", "Zm9v": "Zm9v"} {
		if forms := secretForms(s); forms[len(forms)-1] != want {
			t.Errorf("%s 的最后一种写法是 %q，应为 %q", s, forms[len(forms)-1], want)
		}
	}
}

// check 检查日志：有 want 里的每一个，没有一个 secrets。
func (e *logEnv) check(want ...string) {
	e.t.Helper()
	got := e.logs.String()
	for _, w := range want {
		if !strings.Contains(got, w) {
			e.t.Errorf("日志里没有 %s", w)
		}
	}
	for _, s := range e.secrets {
		if s == "" {
			e.t.Error("有一个密钥没有取到")
		}
		for _, form := range secretForms(s) {
			if i := strings.Index(got, form); form != "" && i >= 0 {
				e.t.Errorf("日志里有 %q：…%s", s, got[max(0, i-200):min(len(got), i+80)])
			}
		}
	}
}

// 验收：按正式的方式启动 im-server，走一遍登录、发消息、上传下载、搜索、开放接口、群机器人、AI 和各种出错，
// 日志里没有密码、令牌、下载票据、应用和机器人的密钥、模型平台的密钥、消息和文件正文、提问和回答、搜索关键词，也没有各个依赖服务的密码。
func TestLogsHaveNoSecrets(t *testing.T) {
	const first, second, wrong, text, file, word, key, answer = "First-Key-31", "Second-Key-32", "Wrong-Key-33", "绝密甲乙丙丁", "文件正文戊己庚", "机密关键词", "Model-Key-36", "模型回答辛壬癸"
	robot := strings.Repeat("Rb7", 14) + "x"
	asked := 0
	a := newLogEnv(t, first, func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			return false
		}
		asked++
		switch asked {
		case 1:
			_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"`+answer+`"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		case 2: // 说到一半，后面不是 JSON
			_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"`+answer+`"}}]}`+"\n\ndata: "+answer+string(body)+"\n\n")
		default:
			return false
		}
		return true
	})
	a.secrets = append(a.secrets, second, wrong, file, word, key, answer, robot, "Rabbit-Key")
	a.cfg.RabbitMQURL = "amqp://im:Rabbit-Key%zz@127.0.0.1:1/"
	conn, ctx := a.conn, t.Context()
	stop := a.start(serve)
	defer stop()
	res := a.signIn(first)
	if code, _ := a.login(wrong); code != http.StatusUnauthorized {
		t.Fatalf("密码不对 = %d", code)
	}

	var conv protocol.Conv
	a.do("POST", "/api/v1/convs/self", nil, &conv)
	send := func(ws *websocket.Conn, to int64) string {
		a.write(ws, to, protocol.TextContent{Text: text})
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
	bad := "at_" + strings.Repeat("Zq9", 12)
	a.secrets = append(a.secrets, bad)
	refused := a.dial(bad, res.DeviceID)
	_, _, _ = refused.Read(ctx)
	_ = refused.CloseNow()
	ws := a.dial(res.AccessToken, res.DeviceID)
	defer func() { _ = ws.CloseNow() }()
	if got := send(ws, conv.ID); !strings.Contains(got, `"seq":1`) {
		t.Fatalf("发消息 = %s", got)
	}

	id := a.upload(protocol.UploadCreateRequest{Name: "a.txt", Purpose: "chat", ConvID: conv.ID}, []byte(file))
	ticket := protocol.FileDownloadTicketResponse{Ticket: "dt_" + strings.Repeat("Wx8", 12)}
	if code := a.do("POST", fmt.Sprintf("/api/v1/files/%d/download-ticket", id), nil, &ticket); os.Getenv("IM_TEST_REDIS_ADDR") != "" && code != http.StatusOK {
		t.Errorf("申请票据 = %d", code)
	}
	a.secrets = append(a.secrets, ticket.Ticket)
	for range 2 { // 第二次票据已经作废
		a.do("GET", fmt.Sprintf("/api/v1/files/%d/download?ticket=%s", id, ticket.Ticket), nil, nil)
	}
	if code := a.do("GET", "/api/v1/search/messages?q="+word, nil, nil); code < 400 {
		t.Errorf("搜索服务出错时 = %d", code)
	}
	a.do("POST", "/hooks/robot/"+robot, map[string]string{"text": text}, nil)
	a.do("GET", "/readyz", nil, nil)

	// 开放接口和群机器人：密钥不对、换令牌、发消息、内容不对。
	var group protocol.Conv
	a.must(http.StatusCreated, "POST", "/api/v1/convs/groups", protocol.ConvCreateGroupRequest{Name: "巡检群", UserIDs: []int64{2}}, &group)
	var bot protocol.RobotCreateResponse
	a.must(http.StatusCreated, "POST", fmt.Sprintf("/api/v1/convs/%d/robots", group.ID), protocol.RobotCreateRequest{Name: "巡检机器人", Format: protocol.RobotFormatWeCom}, &bot)
	hook := bot.Credentials.WebhookURL[strings.Index(bot.Credentials.WebhookURL, "/hooks/"):]
	a.secrets = append(a.secrets, hook[strings.LastIndex(hook, "/")+1:])
	say := protocol.RobotWeComRequest{MsgType: "text", Text: &protocol.RobotWeComText{Content: text}}
	a.must(http.StatusOK, "POST", hook, say, nil)
	a.do("POST", hook, map[string]string{"msgtype": text}, nil)
	var app protocol.OpenAppCreateResponse
	a.must(http.StatusCreated, "POST", "/api/v1/admin/apps", protocol.OpenAppCreateRequest{Name: "巡检", Scopes: []string{protocol.OpenScopeMsgSend}, VisibleScope: &protocol.OpenVisibleScope{All: true}, IPAllowlist: []string{"127.0.0.1"}}, &app)
	outer := &apiClient{t: t, addr: a.addr}
	if code := outer.do("POST", "/open/v1/auth/token", protocol.OpenTokenRequest{AppID: app.App.AppID, AppSecret: wrong}, nil); code != http.StatusUnauthorized {
		t.Errorf("应用密钥不对 = %d", code)
	}
	var token protocol.OpenTokenResponse
	outer.do("POST", "/open/v1/auth/token", protocol.OpenTokenRequest{AppID: app.App.AppID, AppSecret: app.AppSecret}, &token)
	outer.token = token.AccessToken
	a.secrets = append(a.secrets, app.AppSecret, token.AccessToken)
	content, _ := json.Marshal(map[string]string{"text": text})
	notify := protocol.OpenSendRequest{RequestID: "r1", To: protocol.OpenReceiver{Type: "user", ID: 2}, Kind: "text", Content: content}
	if code := outer.do("POST", "/open/v1/messages", notify, nil); code != http.StatusCreated {
		t.Errorf("应用发消息 = %d", code)
	}
	outer.do("POST", "/open/v1/messages", map[string]any{"request_id": "r2", "to": text, "content": text}, nil)

	// AI：正常回答；答到一半平台返回的不对；平台把收到的内容放进出错说明，写作和对话各一次。
	var provider protocol.AIProvider
	a.must(http.StatusCreated, "POST", "/api/v1/admin/ai/providers", protocol.AIProviderCreateRequest{Name: "内网平台", Kind: "intranet", BaseURL: a.outside.URL, APIKey: key, Models: []string{"m"}, MaxConcurrency: 1, Enabled: true}, &provider)
	for _, feature := range []string{"chat", "writing"} {
		a.must(http.StatusOK, "PUT", "/api/v1/admin/ai/routes/"+feature, protocol.AIRouteUpdateRequest{Primary: protocol.AIModelRef{ProviderID: provider.ID, Model: "m"}}, nil)
	}
	var chat protocol.Conv
	a.must(http.StatusCreated, "POST", "/api/v1/ai/chats", nil, &chat)
	if got := send(ws, chat.ID); !strings.Contains(got, `"seq":1`) {
		t.Fatalf("提问 = %s", got)
	}
	a.until("回答", func() (ok bool) {
		_ = conn.QueryRow("SELECT COUNT(*) > 0 FROM messages WHERE conv_id = ? AND content_text = ?", chat.ID, answer).Scan(&ok)
		return ok
	})
	failed := func(n int) func() bool {
		return func() bool { return strings.Count(a.logs.String(), "调用模型没有成功") >= n }
	}
	send(ws, chat.ID)
	a.until("第一次出错", failed(1))
	a.must(http.StatusOK, "POST", "/api/v1/ai/writing", protocol.AIWritingRequest{Scene: "chat", Action: "polish", Text: text}, nil)
	a.until("第二次出错", failed(2))
	send(ws, chat.ID)
	a.until("第三次出错", failed(3))

	var fresh protocol.AuthRefreshResponse
	a.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID}, &fresh)
	a.token = fresh.AccessToken
	a.secrets = append(a.secrets, fresh.AccessToken, fresh.RefreshToken)
	if code := a.do("POST", "/api/v1/auth/password", protocol.AuthChangePasswordRequest{OldPassword: first, NewPassword: second}, nil); code >= 300 {
		t.Errorf("改密 = %d", code)
	}
	// 数据库出错：失败的语句和参数也不能写进日志
	for _, table := range []string{"messages", "users"} {
		if _, err := conn.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	if got := send(ws, conv.ID); !strings.Contains(got, `"internal"`) {
		t.Errorf("数据库出错时发消息 = %s", got)
	}
	notify.RequestID = "r3"
	for path, body := range map[string]any{"/open/v1/messages": notify, hook: say} {
		if code := outer.do("POST", path, body, nil); code != http.StatusInternalServerError {
			t.Errorf("数据库出错时 %s = %d", path[:8], code)
		}
	}
	if code, _ := a.login(second); code != http.StatusInternalServerError {
		t.Errorf("数据库出错时登录 = %d", code)
	}
	_ = ws.CloseNow()
	stop()
	a.check(`"path":"/api/v1/auth/login","status":401`, `"path":"/hooks/robot/***","status":404`, `"path":"/hooks/robot/***","status":200`, `"query":"q=***"`, `"query":"ticket=***"`,
		`"user_id":1`, "WebSocket 认证失败", "处理 WebSocket 请求出错", "auth request failed", "search request failed", "open api failed", "RabbitMQ 地址的格式不对")
}
