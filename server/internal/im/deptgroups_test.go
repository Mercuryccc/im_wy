package im

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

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

// 验收：部门群随人员调入调出、停用、部门改名、移动、删除和部门管理员任命自动调整，一次变化在每个群里只写一条事件。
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
		{"几种变化一起", []string{"UPDATE departments SET name = '信息部' WHERE id = 3", "UPDATE users SET status = 'disabled' WHERE id = 22",
			"DELETE FROM user_roles WHERE dept_id = 3", "UPDATE user_departments SET dept_id = 3 WHERE user_id IN (31, 41)",
			"INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (31, 'dept_admin', 3, NOW()), (31, 'dept_admin', 4, NOW())"},
			[]string{"1#4 member_removed [22] → [11 12 21 22 31 41 51]", "3#10 group_renamed 信息部 → [21 22]", "3#11 member_removed [22] → [21 22]",
				"3#12 members_added [31 41] → [21 31 41]", "3#13 admins_added [31] → [21 31 41]", "4#4 member_removed [31] → [11 12 31 51]"},
			map[int]string{0: "1 本单位 11 12 21 31 41 51", 1: "3 信息部 21 31* 41", 2: "4 财务部 11 12 51"}},
		{"并掉一个部门", []string{"UPDATE user_departments SET dept_id = 4 WHERE dept_id = 32", "UPDATE departments SET deleted_at = NOW() WHERE id = 32"},
			[]string{"32#6 group_dissolved [] → [12]"}, map[int]string{3: "32 运维组 "}},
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

	// 新部门还没有人时也有群，来人以后照常加入。
	e.dept(t, 5, 1, "新部门")
	e.changed(t)
	e.sync(t)
	e.user(t, 61, 5)
	e.changed(t)
	wantLines(t, "新部门来人", e.sync(t), []string{"1#5 members_added [61] → [11 12 21 31 41 51 61]", "5#2 members_added [61] → [61]"})
}

// 离开的人只看得到离开以前的，重新加入后只看得到加入以后的；部门删除后群不能再发消息，历史照常能看。
func TestDeptGroupHistory(t *testing.T) {
	e := newDeptEnv(t)
	ctx := context.Background()
	e.sync(t)
	g := e.conv(t, 32)
	n := 0
	say := func(from int64) {
		t.Helper()
		n++
		if _, err := e.send(from, g, n, "text", `{"text":"你好"}`); err != nil {
			t.Fatal(err)
		}
	}
	seen := func(uid int64, want ...int64) {
		t.Helper()
		r, err := e.svc.SyncMsgs(ctx, uid, protocol.SyncMsgsRequest{ConvID: g})
		if err != nil || !slices.Equal(seqsOf(r.Items), want) {
			t.Errorf("%d 看到 %v %v，应为 %v", uid, seqsOf(r.Items), err, want)
		}
	}
	say(11) // 2
	e.exec(t, "UPDATE user_departments SET dept_id = 4 WHERE user_id = 12")
	e.changed(t)
	e.sync(t) // 3
	say(11)   // 4
	seen(12, 1, 2, 3)
	_, err := e.send(12, g, 100, "text", `{"text":"还在吗"}`)
	wantCode(t, err, protocol.CodeNotMember)
	if c, err := e.svc.Conv(ctx, 12, g); err != nil || c.Status != protocol.ConvStatusRemoved {
		t.Errorf("离开后的群 = %+v %v", c, err)
	}
	e.exec(t, "UPDATE user_departments SET dept_id = 32 WHERE user_id = 12")
	e.changed(t)
	e.sync(t) // 5
	say(12)   // 6
	seen(12, 5, 6)
	seen(11, 1, 2, 3, 4, 5, 6)
	if m, err := e.svc.store.Member(ctx, g, 12); err != nil || m.JoinedSeq != 4 || m.LeftSeq != 0 || m.Status != protocol.ConvStatusActive {
		t.Errorf("重新加入 = %+v %v", m, err)
	}
	e.exec(t, "UPDATE departments SET deleted_at = NOW() WHERE id = 32")
	e.changed(t)
	e.sync(t) // 7
	seen(12, 5, 6, 7)
	_, err = e.send(11, g, 101, "text", `{"text":"还能发吗"}`)
	wantCode(t, err, protocol.CodeNotMember)
	if c, err := e.svc.Conv(ctx, 11, g); err != nil || c.Status != protocol.ConvStatusDissolved {
		t.Errorf("解散后的群 = %+v %v", c, err)
	}
}

// 验收：通讯录里被隐藏的人照样在部门群里，能互相收发；从群成员发起单聊仍按可见性规则判断。通讯录同步带上部门群。
func TestDeptGroupVisibility(t *testing.T) {
	e := newDeptEnv(t)
	ctx := context.Background()
	dir := org.New(org.Config{Store: org.NewMySQLStore(e.conn), Convs: e.svc.store})
	e.svc.dir, e.svc.org = OrgDirectory{Org: dir}, dir.Snapshot
	e.exec(t, `INSERT INTO visibility_rules (kind, subject, scope, enabled, created_at, updated_at)
		VALUES ('user_hidden', '[21]', '{"dept_ids": [], "user_ids": [22]}', TRUE, ?, ?)`, t0, t0)
	e.changed(t)
	synced := func(uid int64, since string) (*protocol.OrgSyncResponse, map[int64]int64) {
		t.Helper()
		r, err := dir.Sync(ctx, uid, since)
		if err != nil {
			t.Fatal(err)
		}
		got := map[int64]int64{}
		for _, d := range r.Depts {
			if d.GroupConvID != 0 {
				got[d.ID] = d.GroupConvID
			}
		}
		return r, got
	}
	before, none := synced(11, "")
	e.sync(t)
	if r, got := synced(11, before.Version); len(none) != 0 || r.Mode != protocol.OrgSyncModeFull ||
		!maps.Equal(got, map[int64]int64{1: e.conv(t, 1), 3: e.conv(t, 3), 32: e.conv(t, 32)}) {
		t.Errorf("建群前 %v，建群后 %s %v", none, r.Mode, got)
	}
	g := e.conv(t, 3)
	e.push.pushes = nil
	if _, err := e.send(21, g, 1, "text", `{"text":"我是被隐藏的人"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.send(11, g, 2, "text", `{"text":"收到"}`); err != nil {
		t.Fatal(err)
	}
	if ps := e.push.pushes; len(ps) != 2 || !slices.Contains(ps[0].users, 11) || !slices.Contains(ps[1].users, 21) {
		t.Errorf("推送 = %+v", ps)
	}
	if ms, err := e.svc.Members(ctx, 11, g); err != nil || len(ms.Items) != 5 || ms.Items[0].User.ID != 21 || ms.Items[0].User.DisplayName != "用户21" {
		t.Errorf("成员 = %+v %v", ms, err)
	}
	_, _, err := e.svc.Direct(ctx, 11, 21)
	wantCode(t, err, protocol.CodeNotFound)
	if _, _, err := e.svc.Direct(ctx, 22, 21); err != nil {
		t.Errorf("看得到的人发起单聊 = %v", err)
	}
}

// 开着全员禁言的部门群没有了群管理员：禁言不变，谁都不能发言也不能关；任命新的部门管理员以后由他关。
func TestDeptGroupMutedWithoutAdmin(t *testing.T) {
	e := newDeptEnv(t)
	ctx := context.Background()
	e.sync(t)
	g, on, off := e.conv(t, 3), true, false
	if _, err := e.svc.UpdateGroup(ctx, 21, g, protocol.ConvUpdateRequest{MuteAll: &on}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE users SET status = 'disabled' WHERE id = 21")
	e.exec(t, "DELETE FROM user_roles WHERE user_id = 21")
	e.changed(t)
	e.sync(t)
	_, err := e.send(22, g, 1, "text", `{"text":"有人吗"}`)
	wantCode(t, err, protocol.CodeConvMuted)
	_, err = e.svc.UpdateGroup(ctx, 22, g, protocol.ConvUpdateRequest{MuteAll: &off})
	wantCode(t, err, protocol.CodeForbidden)

	e.admin(t, 3, 22)
	wantLines(t, "任命以后", e.sync(t), []string{"3#4 admins_added [22] → [11 12 22 51]"})
	if _, err := e.svc.UpdateGroup(ctx, 22, g, protocol.ConvUpdateRequest{MuteAll: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.send(11, g, 2, "text", `{"text":"能说话了"}`); err != nil {
		t.Error(err)
	}
}

// 出错以后等 1 秒再试，接连出错时加倍，最多隔 1 分钟；对账期间组织数据又变了的，总是 1 秒。
func TestDeptGroupsRetry(t *testing.T) {
	for _, c := range []struct {
		err  error
		want []int
	}{{errors.New("数据库断了"), []int{1, 2, 4, 8, 16, 32, 60, 60}}, {errDeptsStale, []int{1, 1, 1}}} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			var got []int
			last := time.Now()
			svc := New(Config{Log: slog.New(slog.DiscardHandler), Org: func(context.Context) (*org.Snapshot, error) {
				got = append(got, int(time.Since(last).Seconds()))
				if last = time.Now(); len(got) > len(c.want) {
					cancel()
				}
				return nil, c.err
			}})
			svc.RunDeptGroups(ctx)
			if !slices.Equal(got[1:], c.want) {
				t.Errorf("%v：隔了 %v 秒，应为 %v", c.err, got[1:], c.want)
			}
		})
	}
}

// 停在一半以后接着做没做完的；一个群出错不影响别的群。
func TestDeptGroupsResume(t *testing.T) {
	e := newDeptEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	e.svc.groupMembers = func(id int64) {
		e.moved = append(e.moved, id)
		if n++; n == 2 {
			cancel()
		}
	}
	calls := 0
	e.svc.onDeptGroups = func(ctx context.Context) {
		if calls++; ctx.Err() != nil {
			t.Error("停止以后通知用的 ctx 已经取消")
		}
	}
	if err := e.svc.syncDeptGroups(ctx); err != nil || len(e.groups(t)) != 2 || calls != 1 {
		t.Fatalf("停在一半：%v，%v，通知了 %d 次", err, e.groups(t), calls)
	}
	e.exec(t, "CREATE TRIGGER no_dept_32 BEFORE INSERT ON conversations FOR EACH ROW SET NEW.type = IF(NEW.dept_id = 32, NULL, NEW.type)")
	if err := e.svc.syncDeptGroups(context.Background()); err == nil || !strings.HasPrefix(err.Error(), "部门 32：") || len(e.groups(t)) != 3 {
		t.Errorf("一个群出错：%v，%v", err, e.groups(t))
	}
	e.exec(t, "DROP TRIGGER no_dept_32")
	if evs := e.sync(t); len(evs) != 1 || len(e.groups(t)) != 4 || calls != 3 {
		t.Errorf("接着做 = %v，通知了 %d 次", evs, calls)
	}
	if e.sync(t); calls != 3 {
		t.Error("没有变化时也通知了")
	}
}

// 对账期间组织数据又变了：按旧数据算的不写。批量操作做完以前不对账。
func TestDeptGroupsWait(t *testing.T) {
	e := newDeptEnv(t)
	ctx := context.Background()
	e.sync(t)
	before := e.groups(t)
	snap, err := e.svc.org(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := snap.Dept(3)
	e.changed(t)
	if moved, err := e.svc.adjustDeptGroup(ctx, e.conv(t, 3), snap.State.Seq, d, nil); !errors.Is(err, errDeptsStale) || moved {
		t.Errorf("旧数据 = %v %v", moved, err)
	}
	r1 := e.svc.HoldDepts()
	e.svc.depts.since = time.Now().Add(-deptHold / 2)
	r2 := e.svc.HoldDepts() // 接连不断的批量操作不会让对账一直等下去
	if w := e.svc.depts.wait(); w <= 0 || w > deptHold/2 {
		t.Errorf("第二个批量操作开始后还要等 %v", w)
	}
	e.exec(t, "UPDATE users SET status = 'disabled' WHERE id = 11")
	e.changed(t)
	r1()
	if err := e.svc.syncDeptGroups(ctx); !errors.Is(err, errDeptsStale) {
		t.Errorf("批量操作期间对账 = %v", err)
	}
	wantLines(t, "批量操作期间的群", e.groups(t), before)
	e.svc.depts.since = time.Now().Add(-deptHold) // 等得太久就不等了
	if w := e.svc.depts.wait(); w != 0 {
		t.Errorf("还要等 %v", w)
	}
	r2()
	if evs := e.sync(t); len(evs) != 3 {
		t.Errorf("批量操作以后 = %v", evs)
	}
}

// 两个 im-server 同时在对账（主备切换时会短暂重叠），后台不停地改，成员还在发消息：最后和组织数据一致，
// 序号连续，照着事件推出来的成员和库里一致，没有人被重复加入或移出。
func TestDeptGroupsConcurrent(t *testing.T) {
	e := newDeptEnv(t)
	other := New(Config{Store: e.svc.store, Directory: e.dir, Pusher: &fakePusher{}, Org: org.NewCache(org.NewMySQLStore(e.conn)).Snapshot})
	ctx, cancel := context.WithCancel(context.Background())
	var run, work sync.WaitGroup
	for _, s := range []*Service{e.svc, other} {
		run.Go(func() { s.RunDeptGroups(ctx) })
	}
	depts := []int64{3, 4, 32}
	for i, u := range []int64{11, 21, 31} {
		work.Go(func() {
			for n := range 12 {
				if n%4 == 3 {
					e.exec(t, "UPDATE users SET status = IF(status = 'active', 'disabled', 'active') WHERE id = ?", u)
				} else {
					e.exec(t, "UPDATE user_departments SET dept_id = ? WHERE user_id = ?", depts[(i+n)%3], u)
				}
				e.changed(t)
				[]*Service{e.svc, other}[n%2].DeptsChanged()
				_, _ = e.send(41, 1, 100*i+n+1, "text", `{"text":"你好"}`)
			}
		})
	}
	work.Wait()
	want := func() (bad []string) {
		snap, err := e.svc.org(context.Background())
		gs, err2 := e.svc.store.deptGroups(context.Background())
		admins, err3 := deptAdmins(context.Background(), e.svc.store.q)
		if err := cmp.Or(err, err2, err3); err != nil {
			t.Fatal(err)
		}
		for _, id := range snap.LiveDepts() {
			d, _ := snap.Dept(id)
			if g := gs[id]; g == nil || !diffDept(g.name, g.members, d.Name, snap.ActiveIn(id), admins[id]).empty() {
				bad = append(bad, d.Name)
			}
		}
		return bad
	}
	for end := time.Now().Add(20 * time.Second); len(want()) > 0 && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	run.Wait()
	if bad := want(); len(bad) > 0 {
		t.Fatalf("和组织数据不一致：%v", bad)
	}
	for _, id := range []int64{1, 3, 4, 32} {
		msgs, err := e.svc.store.MessagesAfter(context.Background(), e.conv(t, id), 0, 1<<40, 1000)
		if err != nil {
			t.Fatal(err)
		}
		in := map[int64]bool{}
		for i, m := range msgs {
			if m.Seq != int64(i+1) {
				t.Fatalf("部门 %d 的序号不连续：第 %d 条是 %d", id, i+1, m.Seq)
			}
			if m.Kind != protocol.MsgKindSystem {
				continue
			}
			evs, _ := events(t, []pushRec{{t: protocol.FrameMsgPush, msg: messageView(m)}})
			join := evs[0].Event != protocol.SysEventMemberRemoved
			if evs[0].Event != protocol.SysEventAdminsAdded && evs[0].Event != protocol.SysEventAdminsRemoved {
				for _, u := range evs[0].UserIDs {
					if in[u] == join {
						t.Errorf("部门 %d 第 %d 条 %s 重复：%d", id, m.Seq, evs[0].Event, u)
					}
					in[u] = join
				}
			}
		}
		maps.DeleteFunc(in, func(_ int64, v bool) bool { return !v })
		if got, err := e.svc.store.ActiveMembers(context.Background(), e.conv(t, id)); err != nil || !slices.Equal(got, slices.Sorted(maps.Keys(in))) {
			t.Errorf("部门 %d 的成员 %v %v，照事件应为 %v", id, got, err, slices.Sorted(maps.Keys(in)))
		}
	}
}
