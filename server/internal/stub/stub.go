// Package stub 是接口桩：按 docs/api 的协议响应，数据只放在内存里，不连数据库。
//
// 用途：真实实现合并前，C 的浏览器端、桌面端和 B 的手机端照着它开发连接层和登录页。
// 只在环境变量 IM_STUBS=on 时挂上（make stub），生产环境不得开启。
// 示例账号和不模拟的规则见 docs/api/stub.md；改了这里的行为要同步那份文档。
//
// 「账号、登录与终端」的真实实现合并后，对应的路由从这里删掉，全部删完后删除本包。
package stub

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// 示例账号共用的密码，见 docs/api/stub.md。
const samplePassword = "Test1234" //nolint:gosec // 接口桩的示例密码，不是真实凭据

// Server 是接口桩的全部状态，所有字段由 mu 保护。
type Server struct {
	mu sync.Mutex

	now          func() time.Time
	maxFailures  int           // 连续输错几次锁定
	lockDuration time.Duration // 锁定多久

	users    map[int64]*user
	byName   map[string]*user
	regs     map[string]registration // 还不能登录的注册申请，按工号
	failures map[string]*failure     // 密码失败计数，按工号（工号不存在也计数）

	sessions    map[string]*session // 设备 ID → 当前会话
	access      map[string]*session // 访问令牌 → 会话
	refresh     map[string]*session // 当前刷新令牌 → 会话
	usedRefresh map[string]string   // 已换发过的刷新令牌 → 设备 ID，用于盗用检测
}

type user struct {
	id         int64
	username   string
	name       string
	password   string
	mustChange bool
	roles      []protocol.AuthRole
}

type registration struct {
	status string // pending 或 rejected
	reason string
}

type failure struct {
	count       int
	lockedUntil time.Time
}

type session struct {
	userID     int64
	deviceID   string
	platform   string
	access     string
	accessExp  time.Time
	refresh    string
	refreshExp time.Time
	revoked    bool // 已退出、被挤下线或被吊销；记录保留，供同一设备再次登录时沿用设备 ID
}

// New 返回装好示例数据的接口桩。
func New() *Server {
	s := &Server{
		now:          time.Now,
		maxFailures:  5,
		lockDuration: 15 * time.Minute,
		users:        map[int64]*user{},
		byName:       map[string]*user{},
		failures:     map[string]*failure{},
		sessions:     map[string]*session{},
		access:       map[string]*session{},
		refresh:      map[string]*session{},
		usedRefresh:  map[string]string{},
	}
	s.seed()
	return s
}

// Register 挂上接口桩的路由，传给 httpapi.NewRouter。
func (s *Server) Register(r *gin.Engine) {
	g := r.Group("/api/v1/auth")
	g.POST("/login", s.handleLogin)
	g.POST("/refresh", s.handleRefresh)
	g.POST("/logout", s.handleLogout)
	g.GET("/me", s.handleMe)
	g.POST("/password", s.handleChangePassword)
	g.GET("/password-policy", s.handlePasswordPolicy)
}

// seed 装入示例数据，内容与 docs/api/stub.md 的表一致。
func (s *Server) seed() {
	it := &protocol.DeptRef{ID: 3, Name: "信息技术部"}
	for _, u := range []*user{
		{id: 9, username: "IT0021", name: "王强", roles: []protocol.AuthRole{{Role: protocol.AuthRoleSysadmin}}},
		{id: 21, username: "IT0002", name: "李娜", roles: []protocol.AuthRole{{Role: protocol.AuthRoleDeptAdmin, Dept: it}}},
		{id: 17, username: "IT0012", name: "张伟"},
		{id: 31, username: "IT0031", name: "刘洋", mustChange: true},
	} {
		u.password = samplePassword
		if u.roles == nil {
			u.roles = []protocol.AuthRole{}
		}
		s.users[u.id] = u
		s.byName[u.username] = u
	}
	s.regs = map[string]registration{
		"IT0040": {status: protocol.AuthRegStatusRejected, reason: "工号与人事记录不一致，请核对后重新提交。"},
		"IT0041": {status: protocol.AuthRegStatusPending},
	}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // 只用于本包自己的结构体，出错说明代码写错了
	}
	return b
}

// details 把 protocol 里的 details 结构转成 protocol.Error.Details。
func details(v any) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(mustJSON(v), &m); err != nil {
		panic(err)
	}
	return m
}
