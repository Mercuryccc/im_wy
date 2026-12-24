package open

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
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
)

// example 运行 open/examples 里的一个示例，返回它的输出和是否成功。没有装要用的程序时跳过；CI 里设了 IM_TEST_EXAMPLES_REQUIRED，不能跳过。
func example(t *testing.T, file string, env ...string) (string, error) {
	t.Helper()
	prog := map[string]string{".py": "python3", ".sh": "bash", ".java": "java"}[filepath.Ext(file)]
	if prog == "python3" && runtime.GOOS == "windows" {
		prog = "python" // Windows 上的 python3 可能只是应用商店的入口
	}
	path, err := exec.LookPath(prog)
	if err != nil && os.Getenv("IM_TEST_EXAMPLES_REQUIRED") == "" {
		t.Skipf("没有装 %s，跳过", prog)
	} else if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), path, file) //nolint:gosec // 只运行仓库里的示例
	cmd.Dir = "../../../open/examples"
	cmd.Env = append(append(os.Environ(), "LC_ALL=C.UTF-8", "PYTHONUTF8=1", "PYTHONDONTWRITEBYTECODE=1"), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// 示例经 HTTPS 调真的接口，只信任安装时生成的内网根证书：全部类型的消息都发得出去，卡片更新了，发错的撤回了。
func TestExamples(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now().UTC().Truncate(time.Millisecond) // 机器人的签名按真实时间校验
	data, other := t.TempDir(), t.TempDir()
	for _, dir := range []string{data, other} {
		if err := ca.Init(dir, []string{"127.0.0.1"}, e.now); err != nil {
			t.Fatal(err)
		}
	}
	certs, err := ca.Open(data, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(e.h)
	srv.TLS = certs.TLSConfig()
	cert, err := srv.TLS.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.TLS.Certificates = []tls.Certificate{*cert} // 不给的话 httptest 会用自己的证书
	srv.StartTLS()
	defer srv.Close()

	var app protocol.OpenAppCreateResponse
	e.call(t, "POST", "", `{"name":"示例","scopes":["msg:send","file:upload","contact:read"],"visible_scope":{"all":true},"group_ids":[1031],"ip_allowlist":["127.0.0.1"]}`, 201, &app)
	root := func(dir string) string { return "IM_CA=" + filepath.Join(dir, "keys", "ca", "root.crt") }
	curl := t.TempDir()
	if runtime.GOOS == "windows" { // 见 send.sh 开头
		if err := os.WriteFile(filepath.Join(curl, ".curlrc"), []byte("ssl-revoke-best-effort\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{root(data), "CURL_HOME=" + curl, "IM_URL=" + srv.URL, "IM_APP_ID=" + app.App.AppID, "IM_APP_SECRET=" + app.AppSecret, "IM_EMPLOYEE_NO=IT0009", fmt.Sprint("IM_GROUP_ID=", alarm)}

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
		e.now = e.now.Add(time.Second) // 下一个示例的消息排在后面
		got, seen = got[seen:], len(got)
		return got
	}
	for _, x := range []struct {
		file string
		want []string
	}{
		{"im_open.py", []string{"text", "markdown", "link", "image 巡检截图.png", "file 夜间备份报告.txt", "card 已恢复", "text 撤回", "card 严重 群"}},
		{"send.sh", []string{"text", "file 夜间备份报告.txt", "card 已恢复"}},
		{"ImOpen.java", []string{"text", "file 夜间备份报告.txt", "card 已恢复"}},
	} {
		t.Run(x.file, func(t *testing.T) {
			out, err := example(t, x.file, env...)
			if got := sent(); err != nil || !strings.Contains(out, "全部发出") || !slices.Equal(got, x.want) {
				t.Errorf("发出 %q，应为 %q：%v\n%s", got, x.want, err, out)
			}
			// 凭证不对、不是内网根证书签的：停下来，写明原因，什么都没发出去。
			if out, err = example(t, x.file, append(env, "IM_APP_SECRET=sk_wrong")...); err == nil || !strings.Contains(out, "invalid_credentials") {
				t.Errorf("密钥不对时：%v\n%s", err, out)
			}
			if out, err = example(t, x.file, append(env, root(other))...); err == nil || len(sent()) > 0 {
				t.Errorf("根证书不对时：%v\n%s", err, out)
			}
		})
	}
	for format, want := range map[string][]string{"native": {"text 群", "markdown 群", "link 群", "card 严重 群"}, "wecom": {"text 群", "markdown 群"}, "dingtalk": {"text 群", "markdown 群"}} {
		t.Run("robot.py/"+format, func(t *testing.T) {
			made, path := e.robot(t, fmt.Sprintf(`{"name":%q,"format":%q,"sign_enabled":true}`, format, format))
			out, err := example(t, "robot.py", root(data), "IM_HOOK="+srv.URL+path, "IM_HOOK_FORMAT="+format, "IM_HOOK_SECRET="+made.Credentials.SignSecret)
			if got := sent(); err != nil || !slices.Equal(got, want) || len(strings.Fields(out)) != len(want) {
				t.Errorf("发出 %q，应为 %q：%v\n%s", got, want, err, out)
			}
		})
	}
}
