package im

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"im/server/internal/org"
	"im/server/internal/protocol"
)

// deptEnv 有四个部门：1 本单位，下面是 3 信息技术部、4 财务部，3 下面是 32 运维组。
// 人：11、12 在运维组，21、22 在信息技术部（21 是部门管理员），31 在财务部，41 直接在本单位，51 在运维组和财务部。
type deptEnv struct {
	*sendEnv
	moved []int64 // 报告过成员有变化的群
}

func newDeptEnv(t *testing.T) *deptEnv {
	e := &deptEnv{sendEnv: newSendEnv(t)}
	e.svc.groupMembers = func(id int64) { e.moved = append(e.moved, id) }
	e.svc.org = org.NewCache(org.NewMySQLStore(e.conn)).Snapshot
	for _, d := range []struct {
		id, parent int64
		name       string
	}{{1, 0, "本单位"}, {3, 1, "信息技术部"}, {4, 1, "财务部"}, {32, 3, "运维组"}} {
		e.dept(t, d.id, d.parent, d.name)
	}
	for _, u := range [][2]int64{{11, 32}, {12, 32}, {21, 3}, {22, 3}, {31, 4}, {41, 1}, {51, 32}} {
		e.user(t, u[0], u[1])
	}
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id) VALUES (51, 4)")
	e.admin(t, 3, 21)
	e.changed(t)
	return e
}

func (e *deptEnv) dept(t *testing.T, id, parent int64, name string) {
	e.exec(t, `INSERT INTO departments (id, parent_id, name, path, source, created_at, updated_at)
		VALUES (?, NULLIF(?, 0), ?, '/', 'manual', ?, ?)`, id, parent, name, t0, t0)
}

func (e *deptEnv) user(t *testing.T, id, dept int64) {
	e.exec(t, `INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at)
		VALUES (?, ?, ?, 'x', 'active', 'manual', ?, ?)`, id, fmt.Sprintf("T%04d", id), fmt.Sprintf("用户%d", id), t0, t0)
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, ?, TRUE)", id, dept)
}

func (e *deptEnv) admin(t *testing.T, dept, user int64) {
	e.exec(t, "INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'dept_admin', ?, ?)", user, dept, t0)
}

// changed 取新的组织变更序号，和后台改完组织数据一样。
func (e *deptEnv) changed(t *testing.T) {
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1) ON DUPLICATE KEY UPDATE seq = seq + 1")
}

// sync 对一次账，返回推送的事件：“群名#序号 事件 人（或新群名）→ 收到的人”。
func (e *deptEnv) sync(t *testing.T) []string {
	t.Helper()
	e.push.pushes, e.moved = nil, nil
	if err := e.svc.syncDeptGroups(context.Background()); err != nil {
		t.Fatal(err)
	}
	evs, seqs := events(t, e.push.pushes)
	out, moved := []string{}, map[int64]bool{}
	for i, ev := range evs {
		c, err := e.svc.store.Conv(context.Background(), e.push.pushes[i].msg.ConvID)
		if err != nil {
			t.Fatal(err)
		}
		if ev.ActorID != 0 || c.OwnerID != 0 || c.DeptID == 0 {
			t.Errorf("事件 %+v，群 %+v：应当是系统在部门群里的操作", ev, c)
		}
		if membersChanged(Message{Kind: protocol.MsgKindSystem, Content: e.push.pushes[i].msg.Content}) || ev.Event == protocol.SysEventGroupCreated {
			moved[c.ID] = true
		}
		to := e.push.pushes[i].users
		slices.Sort(to)
		what := fmt.Sprint(ev.UserIDs)
		if ev.Name != "" {
			what = ev.Name
		}
		out = append(out, fmt.Sprintf("%d#%d %s %s → %v", c.DeptID, seqs[i], ev.Event, what, to))
	}
	if slices.Sort(e.moved); !slices.Equal(e.moved, slices.Sorted(maps.Keys(moved))) {
		t.Errorf("报告了成员有变化的群 %v，应为 %v", e.moved, moved)
	}
	slices.Sort(out)
	return out
}

// groups 返回各部门群：“部门 群名 在会话中的成员”，群管理员的 ID 后面带 *。
func (e *deptEnv) groups(t *testing.T) []string {
	t.Helper()
	gs, err := e.svc.store.deptGroups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, id := range slices.Sorted(maps.Keys(gs)) {
		var ms []string
		for _, m := range gs[id].members {
			ms = append(ms, fmt.Sprint(m.UserID, map[string]string{protocol.ConvRoleAdmin: "*", protocol.ConvRoleOwner: "!"}[m.Role]))
		}
		slices.Sort(ms)
		out = append(out, fmt.Sprintf("%d %s %s", id, gs[id].name, strings.Join(ms, " ")))
	}
	return out
}

func (e *deptEnv) conv(t *testing.T, dept int64) int64 {
	t.Helper()
	var id int64
	if err := e.conn.QueryRow("SELECT id FROM conversations WHERE dept_id = ?", dept).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func wantLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s：\n%s\n应为\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// 验收：部门群随人员调入调出、停用、部门改名、移动和部门管理员任命自动调整，一次变化在每个群里只写一条事件。
func TestDeptGroupsFollowOrg(t *testing.T) {
	e := newDeptEnv(t)
	e.set(t, func(v *protocol.AdminMessageSettings) { v.GroupMaxMembers = 2 }) // 部门群不受这个上限限制
	wantLines(t, "建群", e.sync(t), []string{
		"1#1 group_created [11 12 21 22 31 41 51] → [11 12 21 22 31 41 51]",
		"3#1 group_created [11 12 21 22 51] → [11 12 21 22 51]",
		"32#1 group_created [11 12 51] → [11 12 51]",
		"4#1 group_created [31 51] → [31 51]"})
	wantLines(t, "建好的群", e.groups(t), []string{"1 本单位 11 12 21 22 31 41 51", "3 信息技术部 11 12 21* 22 51", "4 财务部 31 51", "32 运维组 11 12 51"})
	if m, err := e.svc.store.Member(context.Background(), e.conv(t, 3), 21); err != nil || m.JoinedSeq != 0 {
		t.Errorf("初始成员 = %+v %v，应从头可见", m, err)
	}
	for _, c := range []struct {
		what   string
		sql    []string
		events []string
		groups map[int]string // 有变化的群：在 groups 结果里的位置 → 内容
	}{
		{"没有变化", nil, nil, nil},
		{"调部门", []string{"UPDATE user_departments SET dept_id = 4 WHERE user_id = 11"},
			[]string{"32#2 member_removed [11] → [11 12 51]", "3#2 member_removed [11] → [11 12 21 22 51]", "4#2 members_added [11] → [11 31 51]"},
			map[int]string{1: "3 信息技术部 12 21* 22 51", 2: "4 财务部 11 31 51", 3: "32 运维组 12 51"}},
		{"停用", []string{"UPDATE users SET status = 'disabled' WHERE id = 12"},
			[]string{"1#2 member_removed [12] → [11 12 21 22 31 41 51]", "32#3 member_removed [12] → [12 51]", "3#3 member_removed [12] → [12 21 22 51]"},
			map[int]string{0: "1 本单位 11 21 22 31 41 51", 1: "3 信息技术部 21* 22 51", 3: "32 运维组 51"}},
		{"恢复账号", []string{"UPDATE users SET status = 'active' WHERE id = 12"},
			[]string{"1#3 members_added [12] → [11 12 21 22 31 41 51]", "32#4 members_added [12] → [12 51]", "3#4 members_added [12] → [12 21 22 51]"},
			map[int]string{0: "1 本单位 11 12 21 22 31 41 51", 1: "3 信息技术部 12 21* 22 51", 3: "32 运维组 12 51"}},
		{"一人多部门时去掉一个", []string{"DELETE FROM user_departments WHERE user_id = 51 AND dept_id = 32"},
			[]string{"32#5 member_removed [51] → [12 51]", "3#5 member_removed [51] → [12 21 22 51]"},
			map[int]string{1: "3 信息技术部 12 21* 22", 3: "32 运维组 12"}},
		{"部门改名", []string{"UPDATE departments SET name = '信息中心' WHERE id = 3"},
			[]string{"3#6 group_renamed 信息中心 → [12 21 22]"}, map[int]string{1: "3 信息中心 12 21* 22"}},
		{"换部门管理员", []string{"UPDATE user_roles SET user_id = 22 WHERE dept_id = 3"},
			[]string{"3#7 admins_removed [21] → [12 21 22]", "3#8 admins_added [22] → [12 21 22]"}, map[int]string{1: "3 信息中心 12 21 22*"}},
		{"移动部门", []string{"UPDATE departments SET parent_id = 4 WHERE id = 32"},
			[]string{"3#9 member_removed [12] → [12 21 22]", "4#3 members_added [12] → [11 12 31 51]"},
			map[int]string{1: "3 信息中心 21 22*", 2: "4 财务部 11 12 31 51"}},
	} {
		want := e.groups(t)
		for i, g := range c.groups {
			want[i] = g
		}
		for _, q := range c.sql {
			e.exec(t, q)
		}
		if c.what != "换部门管理员" { // 改角色不取组织变更序号
			e.changed(t)
		}
		slices.Sort(c.events)
		wantLines(t, c.what, e.sync(t), append([]string{}, c.events...))
		wantLines(t, c.what+"后的群", e.groups(t), want)
		if evs := e.sync(t); len(evs) != 0 {
			t.Errorf("%s：再对一次账又写了 %v", c.what, evs)
		}
	}
}
