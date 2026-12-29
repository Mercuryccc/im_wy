package open

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/ca"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// example 运行 open/examples 里的一个示例，返回它的输出和是否成功。没有装要用的程序时跳过；CI 里设了 IM_TEST_EXAMPLES_REQUIRED，不能跳过。
func example(t *testing.T, file string, env ...string) (string, error) {
	t.Helper()
	return run(t, map[string]string{".py": "python3", ".sh": "bash", ".java": "java"}[filepath.Ext(file)], []string{file}, env...)
}

// run 在 open/examples 目录里运行 prog。
func run(t *testing.T, prog string, args []string, env ...string) (string, error) {
	t.Helper()
	if prog == "python3" && runtime.GOOS == "windows" {
		prog = "python" // Windows 上的 python3 可能只是应用商店的入口
	}
	path, err := exec.LookPath(prog)
	if err != nil && os.Getenv("IM_TEST_EXAMPLES_REQUIRED") == "" {
		t.Skipf("没有装 %s，跳过", prog)
	} else if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), path, args...) //nolint:gosec // 只运行仓库里的示例
	cmd.Dir = "../../../open/examples"
	cmd.Env = append(append(os.Environ(), "LC_ALL=C.UTF-8", "PYTHONUTF8=1", "PYTHONDONTWRITEBYTECODE=1"), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// https 起一个 HTTPS 服务，证书由安装时生成的内网根证书签发；时间改成现在，证书和机器人的签名按真实时间校验。env 是示例都要的环境变量，other 换成另一个根证书。
func (e *env) https(t *testing.T) (url string, env []string, other string) {
	t.Helper()
	e.now = time.Now().UTC().Truncate(time.Millisecond)
	data, second := t.TempDir(), t.TempDir()
	for _, dir := range []string{data, second} {
		if err := ca.Init(dir, []string{"127.0.0.1"}, e.now); err != nil {
			t.Fatal(err)
		}
	}
	certs, err := ca.Open(data, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := e.h
	e.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // 请求从别的进程来，和用例之间没有先后：改假数据、处理请求都要拿着锁
		e.mu.Lock()
		defer e.mu.Unlock()
		h.ServeHTTP(w, r)
	})
	srv := httptest.NewUnstartedServer(e.h)
	srv.EnableHTTP2, srv.TLS = true, certs.TLSConfig() // 和正式的服务一样：Java 和 Linux 上的 curl 会用 HTTP/2
	srv.TLS.NextProtos = []string{"h2", "http/1.1"}
	cert, err := srv.TLS.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.TLS.Certificates = []tls.Certificate{*cert} // 不给的话 httptest 会用自己的证书
	srv.StartTLS()
	t.Cleanup(srv.Close)
	root := func(dir string) string { return "IM_CA=" + filepath.Join(dir, "keys", "ca", "root.crt") }
	curl := t.TempDir()
	if runtime.GOOS == "windows" { // 见 send.sh 开头
		if err := os.WriteFile(filepath.Join(curl, ".curlrc"), []byte("ssl-revoke-best-effort\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return srv.URL, []string{root(data), "CURL_HOME=" + curl, "IM_URL=" + srv.URL}, root(second)
}

// demo 登记一个给示例用的应用，返回示例要的环境变量。
func (e *env) demo(t *testing.T, name, scopes string) []string {
	t.Helper()
	var app protocol.OpenAppCreateResponse
	e.call(t, "POST", "", `{"name":"`+name+`","scopes":`+scopes+`,"visible_scope":{"all":true},"group_ids":[1031],"ip_allowlist":["127.0.0.1"]}`, 201, &app)
	return []string{"IM_APP_ID=" + app.App.AppID, "IM_APP_SECRET=" + app.AppSecret, "IM_EMPLOYEE_NO=IT0009", fmt.Sprint("IM_GROUP_ID=", alarm)}
}

const everything = `["msg:send","file:upload","contact:read"]`

// 示例经 HTTPS 调真的接口，只信任安装时生成的内网根证书：全部类型的消息都发得出去，卡片更新了，发错的撤回了。
func TestExamples(t *testing.T) {
	e := newEnv(t)
	url, server, other := e.https(t)
	env := append(server, e.demo(t, "示例", everything)...)

	seen := 0
	// sent 是上次以来存进库的消息：类型，卡片的状态、文件名，发给群的、撤回的另外注明。
	sent := func() (got []string) {
		rows, err := e.conn.Query("SELECT kind, content, recalled_at IS NOT NULL, conv_id = ? FROM messages WHERE kind <> 'system' ORDER BY created_at, 4, seq", alarm)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var kind, content string
			var recalled, group bool
			var c struct {
				Status protocol.CardStatus `json:"status"`
				File   protocol.FileRef    `json:"file"`
			}
			if err := rows.Scan(&kind, &content, &recalled, &group); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(content), &c); err != nil {
				t.Fatal(err)
			}
			kind = strings.TrimSpace(kind + " " + c.Status.Text + c.File.Name)
			if recalled {
				kind += " 撤回"
			}
			if group {
				kind += " 群"
			}
			got = append(got, kind)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		e.now = e.now.Add(time.Second) // 下一个示例的消息排在后面
		e.mu.Unlock()
		got, seen = got[seen:], len(got)
		return got
	}
	for _, x := range []struct {
		file  string
		lines int // 至少输出几行
		want  []string
	}{
		{"im_open.py", 2, []string{"text", "markdown", "link", "image 巡检截图.png", "file 夜间备份报告.txt", "card 已恢复", "text 撤回", "card 严重 群"}},
		{"send.sh", 3, []string{"text", "file 夜间备份报告.txt", "card 已恢复"}},
		{"ImOpen.java", 1, []string{"text", "file 夜间备份报告.txt", "card 已恢复"}},
	} {
		t.Run(x.file, func(t *testing.T) {
			out, err := example(t, x.file, env...)
			if got := sent(); err != nil || !strings.Contains(out, "全部发出") || strings.Count(out, "\n") < x.lines || !slices.Equal(got, x.want) {
				t.Errorf("发出 %q，应为 %q：%v\n%s", got, x.want, err, out)
			}
			// 凭证不对、不是内网根证书签的：停下来，写明原因，什么都没发出去。
			if out, err = example(t, x.file, append(env, "IM_APP_SECRET=sk_wrong")...); err == nil || !strings.Contains(out, "invalid_credentials") {
				t.Errorf("密钥不对时：%v\n%s", err, out)
			}
			if out, err = example(t, x.file, append(env, other)...); err == nil || len(sent()) > 0 {
				t.Errorf("根证书不对时：%v\n%s", err, out)
			}
		})
	}
	for format, want := range map[string][]string{"native": {"text 群", "markdown 群", "link 群", "card 严重 群"}, "wecom": {"text 群", "markdown 群"}, "dingtalk": {"text 群", "markdown 群"}} {
		t.Run("robot.py/"+format, func(t *testing.T) {
			made, path := e.robot(t, fmt.Sprintf(`{"name":%q,"format":%q,"sign_enabled":true}`, format, format))
			out, err := example(t, "robot.py", append(server, "IM_HOOK="+url+path, "IM_HOOK_FORMAT="+format, "IM_HOOK_SECRET="+made.Credentials.SignSecret)...)
			if got := sent(); err != nil || !slices.Equal(got, want) || len(strings.Fields(out)) != len(want) {
				t.Errorf("发出 %q，应为 %q：%v\n%s", got, want, err, out)
			}
		})
	}
}

// im_open.py 的 Client 上传大文件：令牌提前失效时换一个再传；没有权限、超过管理员设的上限时看得到原因，不重试。
// 连不上时重试的时间长过主备切换。
func TestExampleClient(t *testing.T) {
	e := newEnv(t)
	limits := settings.DefaultMessages()
	limits.MaxFileSize = 4 << 20
	if _, err := settings.New(e.conn).SetMessages(t.Context(), li, limits); err != nil {
		t.Fatal(err)
	}
	_, server, _ := e.https(t)
	env := append(server, e.demo(t, "示例", everything)...)
	for _, v := range e.demo(t, "没有上传权限", `["msg:send"]`)[:2] {
		env = append(env, strings.Replace(v, "IM_", "NO_", 1))
	}
	out, err := run(t, "python3", []string{"-c", `
import os, im_open
paths, slept, once = [], [], im_open.Client._once
def spy(self, method, path, data, headers):
    paths.append(path)
    return once(self, method, path, data, headers)
im_open.Client._once, im_open.time.sleep = spy, slept.append
def client(app):
    return im_open.Client(os.environ["IM_URL"] + "/", os.environ["IM_CA"], os.environ[app + "_APP_ID"], os.environ[app + "_APP_SECRET"])
def fails(c, size):
    c._token()
    del paths[:]
    try:
        c.upload("截图.bin", os.urandom(size))
    except im_open.ApiError as e:
        print(e.status, e.code, *paths)

im = client("IM")
im.token, im.renew_at = "oat_old", im_open.time.time() + 3600
print(im.upload("截图.bin", os.urandom(3 << 20)) > 0, *paths)
fails(im, 30 << 20)
fails(client("NO"), 3 << 20)

del paths[:]
try:
    im.send({"type": "user", "id": 9}, "text", {"text": "x" * (1 << 20)})
except ValueError as e:
    print(e, *paths)

def down(*args):
    raise ConnectionRefusedError("连不上")
im_open.Client._once = down
try:
    print(slept, im.send({}, "text", {}))
except ConnectionRefusedError as e:
    print(e, sum(slept) > 120)
`}, env...)
	want := "True /files /auth/token /files\n413 file_too_large /files\n403 scope_required /files\n内容超过 64 KB，请缩短，或改成上传文件\n连不上 True\n"
	if out = strings.ReplaceAll(out, "\r", ""); err != nil || out != want {
		t.Errorf("输出 %q，应为 %q：%v", out, want, err)
	}
}

// ImOpen.java 上传大文件被拒绝时（它走 HTTP/2），看得到原因：没有权限的还没开始收，超过管理员设的上限的收到一半。
func TestExampleJavaRefused(t *testing.T) {
	e := newEnv(t)
	limits := settings.DefaultMessages()
	limits.MaxFileSize = 4 << 20
	if _, err := settings.New(e.conn).SetMessages(t.Context(), li, limits); err != nil {
		t.Fatal(err)
	}
	_, server, _ := e.https(t)
	dir := t.TempDir()
	probe := filepath.Join(dir, "Probe.java")
	if err := os.WriteFile(probe, []byte(`public class Probe {
    public static void main(String[] args) throws Exception {
        ImOpen im = new ImOpen(ImOpen.env("IM_URL"), java.nio.file.Path.of(ImOpen.env("IM_CA")));
        im.login(ImOpen.env("IM_APP_ID"), ImOpen.env("IM_APP_SECRET"));
        im.upload("a.bin", new byte[Integer.parseInt(args[0]) << 20]);
    }
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "javac", []string{"-encoding", "UTF-8", "-d", dir, "ImOpen.java", probe}); err != nil {
		t.Fatalf("编译 %v：%s", err, out)
	}
	for _, x := range []struct{ scopes, size, code string }{{`["msg:send"]`, "3", "scope_required"}, {everything, "30", "file_too_large"}} {
		out, err := run(t, "java", []string{"-cp", dir, "Probe", x.size}, append(server, e.demo(t, x.code, x.scopes)...)...)
		if err == nil || !strings.Contains(out, x.code) {
			t.Errorf("应该看得到 %s：%v\n%s", x.code, err, out)
		}
	}
}

// send.sh 的 call、send：多行的 JSON 照发；内容里混进带换行的外来文字时，只当文字，不会变成 curl 的选项。
func TestExampleLines(t *testing.T) {
	e := newEnv(t)
	_, server, _ := e.https(t)
	stolen := filepath.Join(t.TempDir(), "stolen.txt")
	out, err := run(t, "bash", []string{"-c", `
eval "$(sed '/^USER_ID=/,$d' send.sh)"
USER_ID=9
send text $'{\n  "text": "第一条"\n}\n'
send text "{\"text\":\"$LOG\"}"`},
		append(append(server, e.demo(t, "示例", everything)...), "LOG=第二条\ninsecure\nurl = https://127.0.0.1:1/\noutput = "+filepath.ToSlash(stolen)+"\n#")...)
	if err != nil || strings.Count(out, "\n") != 2 {
		t.Errorf("输出 %q：%v", out, err)
	}
	if _, err := os.Stat(stolen); err == nil {
		t.Error("内容里的 output 当成了 curl 的选项")
	}
	var texts string
	if err := e.conn.QueryRow("SELECT GROUP_CONCAT(content_text ORDER BY seq) FROM messages WHERE kind = 'text'").Scan(&texts); err != nil ||
		!strings.HasPrefix(texts, "第一条,第二条 insecure url = https://127.0.0.1:1/ output = ") {
		t.Errorf("发出 %q：%v", texts, err)
	}
}
