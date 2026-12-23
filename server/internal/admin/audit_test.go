package admin

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

var (
	auditTarget  = regexp.MustCompile(`^([a-z_]+:\S+)?$`)
	writesLogged = map[string]bool{} // 成功过并且写了日志的写接口
)

// checkAudit 检查本包测试发出的每个写请求：写了的操作日志身份、对象和摘要齐全，里面没有密码。
func checkAudit(t *testing.T, req *http.Request, code int, got []auth.AuditEntry) {
	t.Helper()
	if req.Method == http.MethodGet || code >= 400 {
		return
	}
	name := routeOf(req.Method, strings.TrimPrefix(req.URL.Path, prefix))
	if len(got) > 0 { // 什么都没改的（没锁定时解锁、重复擦除）不写
		writesLogged[name] = true
	}
	for _, a := range got {
		if a.Role != protocol.AuditActorSysadmin && a.Role != protocol.AuditActorDeptAdmin || a.ActorID == 0 || a.Summary == "" ||
			!auditTarget.MatchString(a.Target) || strings.Contains(strings.ToLower(fmt.Sprint(a.Detail)), "password:") {
			t.Errorf("%s 的操作日志不完整：%+v", name, a)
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

// 验收：每个后台写操作都有日志。整个包的测试跑完后，看是不是每个写接口都成功过并且写了日志。
func TestMain(m *testing.M) {
	code := m.Run()
	if flag.Lookup("test.run").Value.String() == "" && len(writesLogged) > 0 { // 只跑一部分测试或没有数据库时不查
		for _, rt := range new(Handler).routes() {
			if name := rt.method + " " + rt.path; rt.method != http.MethodGet && !writesLogged[name] {
				fmt.Println("没有测到操作日志的写接口：", name)
				code = 1
			}
		}
	}
	os.Exit(code)
}
