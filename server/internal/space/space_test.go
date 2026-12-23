package space

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 默认的空间容量和回收站天数（消息与文件设置）。
const (
	deptQuota     = 200 << 30
	groupQuota    = 20 << 30
	personalQuota = 5 << 30
	trashKeep     = 30 * 24 * time.Hour
)

var t0 = time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)

// 测试用的人。部门：1 本单位 ├ 3 信息技术部 └ 32 运维组，├ 4 财务部。
const (
	wang  = 9  // 运维组；群主
	zhang = 17 // 信息技术部
	wu    = 19 // 信息技术部
	li    = 21 // 信息技术部，信息技术部的部门管理员
	qian  = 30 // 财务部
	chen  = 35 // 财务部，已停用
	zhao  = 50 // 本单位，本单位的部门管理员
	admin = 60 // 财务部，系统管理员
)

type pushed struct {
	users []int64
	d     any
}

type env struct {
	conn   *sql.DB
	svc    *Service
	h      http.Handler
	now    time.Time
	disk   *file.Disk
	files  *file.Service
	pushes []pushed
	audits []auth.AuditEntry
}

func (e *env) Push(users []int64, _ string, d any, _ *gateway.Conn) int {
	e.pushes = append(e.pushes, pushed{users, d})
	return len(users)
}

// flush 立即推出还在合并窗口里的目录变化，返回这次的推送：“接收人 目录”。
func (e *env) flush() []string {
	b := e.svc.changes
	b.mu.Lock()
	pending := b.pending
	b.pending = map[int64][]int64{}
	b.mu.Unlock()
	e.pushes = nil
	for id, dirs := range pending {
		b.flush(id, dirs)
	}
	var out []string
	for _, p := range e.pushes {
		if ev, ok := p.d.(protocol.SpaceEntriesChangedEvent); ok {
			slices.Sort(p.users)
			slices.Sort(ev.DirIDs)
			out = append(out, fmt.Sprint(p.users, " ", ev.DirIDs))
		}
	}
	slices.Sort(out)
	return out
}

func (e *env) Record(_ context.Context, a auth.AuditEntry) { e.audits = append(e.audits, a) }

type orgCache struct{ *org.Cache }

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{conn: mysqltest.New(t), now: t0}
	for _, d := range []struct {
		id, parent int64
		name       string
	}{{1, 0, "本单位"}, {3, 1, "信息技术部"}, {4, 1, "财务部"}, {32, 3, "运维组"}} {
		e.exec(t, `INSERT INTO departments (id, parent_id, name, path, source, created_at, updated_at)
			VALUES (?, NULLIF(?, 0), ?, '/', 'manual', ?, ?)`, d.id, d.parent, d.name, t0, t0)
	}
	for _, u := range []struct {
		id, dept int64
		name     string
	}{{wang, 32, "王强"}, {zhang, 3, "张伟"}, {wu, 3, "吴昊"}, {li, 3, "李娜"}, {qian, 4, "钱敏"}, {chen, 4, "陈静"},
		{zhao, 1, "赵磊"}, {admin, 4, "周管理"}} {
		e.exec(t, `INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at)
			VALUES (?, ?, ?, 'x', 'active', 'manual', ?, ?)`, u.id, fmt.Sprintf("T%04d", u.id), u.name, t0, t0)
		e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, ?, TRUE)", u.id, u.dept)
	}
	e.exec(t, `INSERT INTO user_roles (user_id, role, dept_id, created_at)
		VALUES (?, 'dept_admin', 3, ?), (?, 'dept_admin', 1, ?), (?, 'sysadmin', 0, ?)`, li, t0, zhao, t0, admin, t0)
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", chen)
	kek, err := file.NewKEK(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if e.disk, err = file.NewDisk(t.TempDir(), kek); err != nil {
		t.Fatal(err)
	}
	e.files = file.New(file.Config{DB: e.conn, Disk: e.disk, Now: func() time.Time { return e.now }})
	e.svc = New(Config{DB: e.conn, Files: e.files, Org: orgCache{org.NewCache(org.NewMySQLStore(e.conn))}, Pusher: e, Auditor: e, Settings: settings.New(e.conn),
		Now: func() time.Time { return e.now }})
	e.files.SetSpaces(e.svc)
	e.svc.changes.window = time.Hour // 测试里用 flush 推出
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewHandler(e.svc, func(*gin.Context) {}, func(c *gin.Context) int64 {
		id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64)
		return id
	}).Register(r)
	e.h = r
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) int64 {
	t.Helper()
	res, err := e.conn.ExecContext(context.Background(), q, args...)
	if err != nil {
		t.Fatalf("%s：%v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

// org 改组织数据，并取新的变更序号，让快照重新读。
func (e *env) org(t *testing.T, q string, args ...any) {
	t.Helper()
	e.exec(t, q, args...)
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1) ON DUPLICATE KEY UPDATE seq = seq + 1")
}

// group 建一个群，第一个人是群主。
func (e *env) group(t *testing.T, name string, users ...int64) int64 {
	t.Helper()
	id := e.exec(t, "INSERT INTO conversations (type, name, owner_id, created_at, updated_at) VALUES ('group', ?, ?, ?, ?)",
		name, users[0], t0, t0)
	for i, u := range users {
		role := "member"
		if i == 0 {
			role = "owner"
		}
		e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_at) VALUES (?, ?, ?, 'active', ?)", id, u, role, t0)
	}
	return id
}

// spaces 返回 user 看到的空间：“名称:权限”。
func (e *env) spaces(t *testing.T, user int64, q protocol.SpaceListQuery) []string {
	t.Helper()
	resp, err := e.svc.List(context.Background(), user, q)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, sp := range resp.Items {
		out = append(out, sp.Name+":"+sp.MyPerm)
	}
	return out
}

// spaceID 返回 user 看到的、查询条件下唯一的空间。
func (e *env) spaceID(t *testing.T, user int64, q protocol.SpaceListQuery) int64 {
	t.Helper()
	resp, err := e.svc.List(context.Background(), user, q)
	if err != nil || len(resp.Items) != 1 {
		t.Fatalf("%+v：%+v，%v，应为 1 个空间", q, resp, err)
	}
	return resp.Items[0].ID
}

// get 返回 user 看到的空间；看不到时为 nil。
func (e *env) get(t *testing.T, user, id int64) *protocol.Space {
	t.Helper()
	sp, err := e.svc.Get(context.Background(), user, id)
	var fe *file.Error
	if errors.As(err, &fe) && fe.Status == 404 && fe.Body.Code == protocol.CodeNotFound {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	return sp
}

var (
	personal = protocol.SpaceListQuery{Kind: protocol.SpaceKindPersonal}
	dept3    = protocol.SpaceListQuery{DeptID: 3}
)

func TestSpaceList(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		user int64
		q    protocol.SpaceListQuery
		want []string
	}{
		// 部门空间：成员含下级部门的人；部门管理员的范围含下级部门；不是成员的看不到
		{wang, protocol.SpaceListQuery{}, []string{"王强的个人空间:admin", "本单位空间:readwrite", "信息技术部空间:readwrite", "运维组空间:readwrite"}},
		{li, protocol.SpaceListQuery{}, []string{"李娜的个人空间:admin", "本单位空间:readwrite", "信息技术部空间:admin", "运维组空间:admin"}},
		{zhao, protocol.SpaceListQuery{Kind: "dept"}, []string{"本单位空间:admin", "财务部空间:admin", "信息技术部空间:admin", "运维组空间:admin"}},
		{admin, protocol.SpaceListQuery{Kind: "dept"}, []string{"本单位空间:readwrite", "财务部空间:readwrite"}}, // 系统管理员没有额外权限
		{qian, dept3, []string{}},
	} {
		if got := e.spaces(t, c.user, c.q); !slices.Equal(got, c.want) {
			t.Errorf("%d %+v = %v，应为 %v", c.user, c.q, got, c.want)
		}
	}
	dept := e.spaceID(t, wang, dept3)
	if sp := e.get(t, wang, dept); sp.Dept == nil || sp.Dept.Name != "信息技术部" || sp.MemberCount != 4 || sp.QuotaBytes != deptQuota || sp.State != "active" {
		t.Errorf("部门空间 = %+v", sp)
	}
	if e.get(t, qian, dept) != nil || e.get(t, qian, 99999) != nil {
		t.Error("不是成员的人看到了部门空间")
	}

	// 设为只读的成员；调离部门后看不到，改名后空间名跟着变，部门删除后没有人能访问
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?), (?, ?, 'readonly', ?)",
		dept, wu, t0, dept, li, t0)
	if p, q := e.get(t, wu, dept).MyPerm, e.get(t, li, dept).MyPerm; p != "readonly" || q != "admin" { // 空间管理员不受只读设置影响
		t.Errorf("设为只读后 = %s、%s", p, q)
	}
	e.org(t, "UPDATE user_departments SET dept_id = 4 WHERE user_id = ?", zhang)
	if e.get(t, zhang, dept) != nil {
		t.Error("调离部门后还能看到")
	}
	e.org(t, "UPDATE departments SET name = '信息中心' WHERE id = 3")
	if got := e.get(t, wang, dept).Name; got != "信息中心空间" {
		t.Errorf("部门改名后 = %s", got)
	}
	e.org(t, "UPDATE departments SET deleted_at = ? WHERE id = 3", t0)
	if e.get(t, li, dept) != nil || e.get(t, zhao, dept) != nil || e.get(t, wu, dept) != nil {
		t.Error("部门删除后还能看到")
	}
}

func TestPersonalSpace(t *testing.T) {
	e := newEnv(t)
	id := e.spaceID(t, wang, personal)
	if again := e.spaceID(t, wang, personal); again != id {
		t.Errorf("第二次取到了另一个空间：%d、%d", id, again)
	}
	if sp := e.get(t, wang, id); sp.Owner == nil || sp.Owner.ID != wang || sp.MemberCount != 1 || sp.QuotaBytes != personalQuota {
		t.Errorf("个人空间 = %+v", sp)
	}
	if e.get(t, li, id) != nil || e.get(t, zhao, id) != nil || e.get(t, admin, id) != nil {
		t.Error("别人看到了个人空间")
	}
}

// 群成员可以读写，群主是空间管理员；退群后看不到；解散后只有解散时的群主保留只读。
func TestGroupPerm(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, "项目周会", wang, li, qian)
	id := e.exec(t, "INSERT INTO spaces (kind, owner_ref, quota_bytes, created_at) VALUES ('group', ?, 100, ?)", conv, t0)
	q := protocol.SpaceListQuery{ConvID: conv}
	if got := append(e.spaces(t, wang, q), e.spaces(t, li, q)...); !slices.Equal(got, []string{"项目周会群空间:admin", "项目周会群空间:readwrite"}) {
		t.Errorf("群成员 = %v", got)
	}
	if sp := e.get(t, li, id); sp.ConvID != conv || sp.MemberCount != 3 || e.get(t, zhang, id) != nil {
		t.Errorf("群空间 = %+v", sp)
	}
	e.exec(t, "UPDATE conversation_members SET status = 'left' WHERE conv_id = ? AND user_id = ?", conv, qian)
	e.exec(t, "UPDATE conversations SET owner_id = ? WHERE id = ?", li, conv)
	if e.get(t, qian, id) != nil || e.get(t, li, id).MyPerm != "admin" || e.get(t, wang, id).MyPerm != "readwrite" {
		t.Error("退群、转让群主后权限没有跟着变")
	}
	e.exec(t, "UPDATE conversation_members SET status = 'dissolved' WHERE conv_id = ? AND status = 'active'", conv)
	if sp := e.get(t, li, id); sp.State != "group_dissolved" || sp.MyPerm != "readonly" || e.get(t, wang, id) != nil {
		t.Errorf("解散后群主看到 %+v", sp)
	}
}
