package admin

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

var (
	auditTarget = regexp.MustCompile(`^([a-z_]+:\S+)?$`)
	seen        sync.Mutex          // 各测试同时跑，记下面两个时要锁
	logged      = map[string]bool{} // 成功过并且写了日志的接口
	unlogged    = map[string]bool{} // 成功过但没写日志的接口
)

// checkAudit 检查本包测试发出的每个请求：写了的操作日志身份、对象和摘要齐全，里面没有密码；摘要里的姓名和前后的字之间没有空格。
func checkAudit(t *testing.T, req *http.Request, code int, got []auth.AuditEntry) {
	t.Helper()
	if code >= 400 {
		return
	}
	name := routeOf(req.Method, strings.TrimPrefix(req.URL.Path, prefix))
	seen.Lock()
	if len(got) > 0 {
		logged[name] = true
	} else {
		unlogged[name] = true
	}
	seen.Unlock()
	for _, a := range got {
		if a.Action == "sso.logout" { // 单点登录会话跟着结束，操作人记系统
			continue
		}
		if a.Role != protocol.AuditActorSysadmin && a.Role != protocol.AuditActorDeptAdmin || a.ActorID == 0 || a.Summary == "" ||
			!auditTarget.MatchString(a.Target) || strings.Contains(strings.ToLower(fmt.Sprint(a.Detail)), "password:") {
			t.Errorf("%s 的操作日志不完整：%+v", name, a)
		}
		if strings.Contains(a.Summary, "） ") || strings.Contains(a.Summary, " 的") || strings.Contains(a.Summary, " 下级") {
			t.Errorf("%s 的摘要多了空格：%q", name, a.Summary)
		}
	}
}

// routeOf 是请求对应的接口，例如“POST /users/:user_id/disable”。
func routeOf(method, path string) string {
	parts := strings.Split(path, "/")
	best := ""
	for _, rt := range new(Handler).routes() {
		if want := strings.Split(rt.path, "/"); rt.method == method && slices.EqualFunc(want, parts, func(a, b string) bool { return a == b || strings.HasPrefix(a, ":") }) {
			if best = method + " " + rt.path; rt.path == path {
				break
			}
		}
	}
	return best
}

// personal 是返回个人信息的读接口：第一页、详情和下载要写日志。其余的读接口不写（docs/api/http/audit.md「哪些操作写日志」）。
var personal = []string{"GET /users", "GET /users/:user_id", "GET /locked-users", "GET /registrations", "GET /devices",
	"GET /import/:import_id/issues", "GET /import/:import_id/passwords"}

// 验收：每个后台写操作都有日志，查看个人信息也有，其他读取没有。整个包的测试跑完后，看每个接口成功过没有、写没写日志。
// 什么都没改的写请求（没锁定时解锁、重复擦除）可以不写，所以写接口只要求写过。
func TestMain(m *testing.M) {
	code := m.Run()                                                      // 返回时测试都跑完了，后面读那两个 map 不用锁
	if flag.Lookup("test.run").Value.String() == "" && len(logged) > 0 { // 只跑一部分测试或没有数据库时不查
		for _, rt := range new(Handler).routes() {
			name := rt.method + " " + rt.path
			switch want := rt.method != http.MethodGet || slices.Contains(personal, name); {
			case want && !logged[name]:
				fmt.Println("没有测到操作日志的接口：", name)
				code = 1
			case !want && logged[name]:
				fmt.Println("不该写操作日志的接口：", name)
				code = 1
			case !want && !unlogged[name]:
				fmt.Println("没有测过的读接口：", name)
				code = 1
			}
		}
	}
	os.Exit(code)
}
