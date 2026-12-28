// Package stub 是 docs/api 全部接口的接口桩：按协议响应，数据只放在内存里，不连数据库。
//
// 用途：真实实现合并前，C 的浏览器端、桌面端、管理后台和 B 的手机端照着它开发界面和协议层。
// 只在环境变量 IM_STUBS=on 时挂上（make stub），生产环境不得开启。
// 示例数据和不模拟的规则见 docs/api/stub.md；改了这里的行为要同步那份文档。
//
// 结构：本文件和 core.go 是公共部分（状态、示例组织、文件、会话）；auth.go、ws.go 是登录和连接；
// 其余每个模块一个文件，在 init 里用 registerModule 登记。某个交付项的真实实现合并后，删掉对应模块的文件，
// 全部删完后删除本包。
package stub

import (
	"encoding/json"
	"fmt"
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
	authTimeout  time.Duration // 建连后等 auth 的时间
	idleTimeout  time.Duration // 没收到任何帧就断开的时间
	replyDelay   time.Duration // 单聊自动回复的延迟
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

	depts map[int64]*dept
	files map[int64]*fileRec

	convs   map[int64]*conv
	msgByID map[string]msgRef // 消息 ID → 所在会话和序号，用于幂等
	lastHLC uint64

	conns map[string]*wsConn // 设备 ID → 已认证的连接

	lastID int64                   // newID 分配的最后一个 ID
	mods   map[string]any          // 各模块自己的状态，见 modState
	frames map[string]frameHandler // 各模块登记的 WebSocket 请求帧
}

type user struct {
	id         int64
	username   string // 工号
	name       string
	password   string
	mustChange bool
	roles      []protocol.AuthRole

	pinyin    string
	initials  string
	depts     []protocol.OrgMembership // 第一个是主部门
	phone     string
	extension string
	office    string
	signature string
	hidden    []string // 按可见性规则不公开的字段（phone、extension、office）；只有本人看自己时不过滤
	avatarVer int64
	disabled  bool // 已停用（离职）
	createdAt time.Time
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

type conv struct {
	id        int64
	typ       string
	name      string
	deptID    int64
	ownerID   int64
	muteAll   bool
	notice    *protocol.ConvNotice
	createdAt time.Time
	members   map[int64]*member
	order     []int64            // 成员加入顺序，单聊据此找对方
	msgs      []protocol.Message // msgs[i].Seq == i+1
	peerAppID int64              // 应用会话的应用 ID；其他会话为 0
	title     string             // AI 对话的标题；其他会话为空
	dissolved bool               // 群已解散
}

type member struct {
	role       string
	joinedSeq  int64
	readSeq    int64
	mentionSeq int64
	pinned     bool
	muted      bool
	status     string    // 本人状态：left、removed、dissolved；空表示在会话中（active）
	leftSeq    int64     // 退出、被移出、群解散时那条 system 消息的序号；在会话中时为 0
	hiddenSeq  int64     // 从列表移除时记下的序号，0 表示没有移除
	joinedAt   time.Time // 最近一次入会的时间；为零时按会话创建时间算（示例成员）
	leftAt     time.Time // 最近一次退出、被移出、群解散的时间
	leftName   string    // 离开时的群名
}

type msgRef struct {
	convID int64
	seq    int64
}

// New 返回装好示例数据的接口桩。
func New() *Server {
	s := &Server{
		now:          time.Now,
		authTimeout:  10 * time.Second,
		idleTimeout:  60 * time.Second,
		replyDelay:   time.Second,
		maxFailures:  5,
		lockDuration: 15 * time.Minute,
		users:        map[int64]*user{},
		byName:       map[string]*user{},
		failures:     map[string]*failure{},
		sessions:     map[string]*session{},
		access:       map[string]*session{},
		refresh:      map[string]*session{},
		usedRefresh:  map[string]string{},
		depts:        map[int64]*dept{},
		files:        map[int64]*fileRec{},
		convs:        map[int64]*conv{},
		msgByID:      map[string]msgRef{},
		conns:        map[string]*wsConn{},
		lastID:       100000,
		mods:         map[string]any{},
		frames:       map[string]frameHandler{},
	}
	s.seed()
	for _, m := range modules {
		if m.seed != nil {
			m.seed(s)
		}
		for t, h := range m.frames {
			s.frames[t] = h
		}
	}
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
	r.GET("/ws", s.handleWS)

	pub := r.Group("", s.withLock)
	authed := r.Group("", s.withLock, s.requireLogin)
	for _, m := range modules {
		if m.routes != nil {
			m.routes(s, pub, authed)
		}
	}
}

// seed 装入公共示例数据（组织、文件、会话），内容与 docs/api/stub.md 的表一致；各模块的示例数据由模块的 seed 装入。
func (s *Server) seed() {
	s.seedOrg()
	s.seedFiles()
	s.regs = map[string]registration{
		"IT0040": {status: protocol.AuthRegStatusRejected, reason: "工号与人事记录不一致，请核对后重新提交。"},
		"IT0041": {status: protocol.AuthRegStatusPending},
	}

	start := s.now().UTC().Truncate(time.Minute)
	created := start.Add(-30 * 24 * time.Hour)
	m := func(role string, readSeq int64) *member { return &member{role: role, readSeq: readSeq} }

	// 部门群：王强有 3 条未读，第 340 条 @ 了他，第 351 条已被李娜撤回，最后一条与 docs/api/http/convs.md 的示例相同。
	dept := s.addConv(&conv{id: 1024, typ: protocol.ConvTypeGroup, name: "信息技术部", deptID: 3, createdAt: created,
		notice: &protocol.ConvNotice{Text: "12 月 21 日起本部门试点新聊天工作台，使用中有问题直接在本群反馈。",
			UpdatedBy: protocol.UserRef{ID: 21, DisplayName: "李娜"}, UpdatedAt: created.Add(time.Hour)}},
		[]int64{9, 21, 17, 31}, map[int64]*member{9: m(protocol.ConvRoleMember, 353), 21: m(protocol.ConvRoleAdmin, 0),
			17: m(protocol.ConvRoleMember, 300), 31: m(protocol.ConvRoleMember, 0)})
	s.seedMsgs(dept, 356, start, []int64{21, 17, 9}, func(seq int64, msg *protocol.Message, text *protocol.TextContent) {
		switch seq {
		case 340:
			msg.SenderID, text.Text, text.Mentions = 21, "@王强 降级模式那部分你帮忙看一下，重点是群聊补传。", []int64{9}
			dept.members[9].mentionSeq = 340
		case 351: // 发送者轮到李娜，她自己撤回
			msg.Recalled = &protocol.MsgRecalled{By: 21, At: msg.CreatedAt.Add(50 * time.Second)}
		case 356:
			msg.SenderID, msg.ID = 21, "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60"
			text.Text = "明天上午十点评审，地点三楼 301，记得带电脑。"
		}
	})
	dept.members[21].readSeq = 356

	weekly := s.addConv(&conv{id: 1101, typ: protocol.ConvTypeGroup, name: "项目周会", ownerID: 9, createdAt: created},
		[]int64{9, 21, 17}, map[int64]*member{9: m(protocol.ConvRoleOwner, 12), 21: m(protocol.ConvRoleAdmin, 10),
			17: m(protocol.ConvRoleMember, 12)})
	weekly.members[9].pinned = true
	s.seedMsgs(weekly, 12, start.Add(-3*time.Hour), []int64{9, 21, 17}, nil)

	// 全员禁言的群：王强是普通成员，发消息返回 conv_muted；他对这个群开了免打扰。
	muted := s.addConv(&conv{id: 1102, typ: protocol.ConvTypeGroup, name: "降级模式评审", ownerID: 21, muteAll: true, createdAt: created},
		[]int64{21, 9, 17}, map[int64]*member{21: m(protocol.ConvRoleOwner, 5), 9: m(protocol.ConvRoleMember, 5),
			17: m(protocol.ConvRoleMember, 5)})
	muted.members[9].muted = true
	s.seedMsgs(muted, 5, start.Add(-26*time.Hour), []int64{21}, nil)

	direct := s.addConv(&conv{id: 2048, typ: protocol.ConvTypeDirect, createdAt: created},
		[]int64{9, 17}, map[int64]*member{9: m(protocol.ConvRoleMember, 88), 17: m(protocol.ConvRoleMember, 88)})
	s.seedMsgs(direct, 88, start.Add(-5*time.Hour), []int64{17, 9}, nil)

	direct2 := s.addConv(&conv{id: 2049, typ: protocol.ConvTypeDirect, createdAt: created},
		[]int64{21, 9}, map[int64]*member{21: m(protocol.ConvRoleMember, 3), 9: m(protocol.ConvRoleMember, 2)})
	s.seedMsgs(direct2, 3, start.Add(-2*time.Hour), []int64{21}, nil)

	// 刘洋和张伟之间的单聊还没有消息，不出现在 sync.convs 里。
	s.addConv(&conv{id: 2050, typ: protocol.ConvTypeDirect, createdAt: created},
		[]int64{31, 17}, map[int64]*member{31: m(protocol.ConvRoleMember, 0), 17: m(protocol.ConvRoleMember, 0)})
}

func (s *Server) addConv(c *conv, order []int64, members map[int64]*member) *conv {
	c.order, c.members = order, members
	s.convs[c.id] = c
	return c
}

// seedMsgs 生成 n 条文字消息，每分钟一条，最后一条在 end；发送者按 senders 轮换，edit 可改个别消息。
func (s *Server) seedMsgs(c *conv, n int64, end time.Time, senders []int64,
	edit func(seq int64, msg *protocol.Message, text *protocol.TextContent)) {
	for seq := int64(1); seq <= n; seq++ {
		at := end.Add(-time.Duration(n-seq) * time.Minute).Add(time.Duration(c.id%1000) * time.Millisecond)
		msg := protocol.Message{
			ConvID:     c.id,
			Seq:        seq,
			ID:         fmt.Sprintf("0193f2c4-%04x-7000-8000-%012x", c.id, seq),
			SenderKind: protocol.SenderUser,
			SenderID:   senders[int(seq)%len(senders)],
			Kind:       protocol.MsgKindText,
			CreatedAt:  at,
			Origin:     protocol.MsgOriginOnline,
		}
		text := protocol.TextContent{Text: fmt.Sprintf("示例消息 %d", seq)}
		if edit != nil {
			edit(seq, &msg, &text)
		}
		if msg.Recalled == nil {
			msg.Content = mustJSON(text)
		}
		h := uint64(at.UnixMilli()) << 16 //nolint:gosec // 示例时间都在 1970 年之后
		msg.HLC = fmt.Sprint(h)
		s.lastHLC = max(s.lastHLC, h)
		c.msgs = append(c.msgs, msg)
		s.msgByID[msg.ID] = msgRef{convID: c.id, seq: seq}
	}
}

// nextHLC 返回比之前都大的 HLC：高 48 位是毫秒时间，低 16 位是计数，见技术设计「HLC」。
func (s *Server) nextHLC(t time.Time) uint64 {
	h := uint64(t.UnixMilli()) << 16 //nolint:gosec // 服务端时间在 1970 年之后
	if h <= s.lastHLC {
		h = s.lastHLC + 1
	}
	s.lastHLC = h
	return h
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
