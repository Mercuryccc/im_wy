package im

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 部门群（docs/api/http/convs.md「部门群」）：群、成员、群名和群管理员都由组织数据决定。后台改了组织数据以后在 im-server 里对账：
// 拿现在的组织数据和群里的情况比，有差别的群各用一个事务改好。对账做到一半停下来，下次接着做没做完的群，
// 所以已有的库升级后补建部门群、出错重试都走这里。

const (
	deptPoll  = time.Minute // 没有通知时多久对一次账，补上漏掉的通知和别的程序改的（imctl）
	deptRetry = time.Second // 出错后多久再试，连续出错时加倍，最多隔 deptPoll
	deptHold  = time.Minute // 后台的批量操作最多让对账等多久
)

// errDeptsStale 是对账期间组织数据又变了：手里的已经是旧的，要重新读。
var errDeptsStale = errors.New("im: 对账期间组织数据又变了")

// deptGate 决定什么时候对账。
type deptGate struct {
	kick  chan struct{}
	mu    sync.Mutex
	holds int
	since time.Time // holds 从 0 变成 1 的时间
}

// wait 返回还要等批量操作多久，不用等时为 0。
func (g *deptGate) wait() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holds == 0 {
		return 0
	}
	return max(0, deptHold-time.Since(g.since))
}

// DeptsChanged 在部门、人员或部门管理员的变化提交以后调用：尽快对账，不等结果。
func (s *Service) DeptsChanged() {
	select {
	case s.depts.kick <- struct{}{}:
	default:
	}
}

// HoldDepts 让对账等到调用 release 以后：后台的批量操作逐人提交，做完再对账，每个群里只写一条事件。
func (s *Service) HoldDepts() (release func()) {
	g := &s.depts
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holds++; g.holds == 1 {
		g.since = time.Now()
	}
	return func() {
		g.mu.Lock()
		g.holds--
		g.mu.Unlock()
		s.DeptsChanged()
	}
}

// RunDeptGroups 在 im-server 里一直运行到 ctx 结束，让部门群和组织数据保持一致。
func (s *Service) RunDeptGroups(ctx context.Context) {
	if s.org == nil {
		return
	}
	retry := deptRetry
	for ctx.Err() == nil {
		wait := s.depts.wait()
		if wait == 0 {
			err := s.syncDeptGroups(ctx)
			switch {
			case err == nil:
				wait, retry = deptPoll, deptRetry
			case errors.Is(err, errDeptsStale):
				wait = deptRetry
			case ctx.Err() == nil:
				s.log.ErrorContext(ctx, "更新部门群失败，稍后再试", "err", err)
				wait, retry = retry, min(retry*2, deptPoll)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.depts.kick:
		case <-time.After(wait):
		}
	}
}

// deptGroup 是一个部门群现在的样子。
type deptGroup struct {
	convID  int64
	name    string
	members []db.MemberListRow
}

// deptGroups 返回全部部门群：部门 ID → 群，含部门已经删除的。
func (s *Store) deptGroups(ctx context.Context) (map[int64]*deptGroup, error) {
	convs, err := s.q.DeptGroupConvs(ctx)
	if err != nil {
		return nil, err
	}
	members, err := s.q.DeptGroupMembers(ctx)
	if err != nil {
		return nil, err
	}
	out, byConv := make(map[int64]*deptGroup, len(convs)), make(map[int64]*deptGroup, len(convs))
	for _, c := range convs {
		g := &deptGroup{convID: c.ID, name: c.Name}
		out[c.DeptID.Int64], byConv[c.ID] = g, g
	}
	for _, m := range members {
		if g := byConv[m.ConvID]; g != nil { // 两次查询之间刚建的群下一次再看
			g.members = append(g.members, db.MemberListRow{UserID: m.UserID, Role: m.Role})
		}
	}
	return out, nil
}

// deptAdmins 返回各部门的部门管理员。
func deptAdmins(ctx context.Context, q *db.Queries) (map[int64][]int64, error) {
	rows, err := q.ListAllRoles(ctx)
	out := map[int64][]int64{}
	for _, r := range rows {
		if r.Role == protocol.AuthRoleDeptAdmin {
			out[r.DeptID] = append(out[r.DeptID], r.UserID)
		}
	}
	return out, err
}

// syncDeptGroups 对一次账。有的群出错时继续做其他群，错误最后一起返回；组织数据又变了就停下。
func (s *Service) syncDeptGroups(ctx context.Context) error {
	snap, err := s.org(ctx)
	if err != nil {
		return err
	}
	if s.depts.wait() > 0 { // 刚开始的批量操作可能已经提交了几个人
		return errDeptsStale
	}
	groups, err := s.store.deptGroups(ctx)
	if err != nil {
		return err
	}
	admins, err := deptAdmins(ctx, s.store.q)
	if err != nil {
		return err
	}
	type job struct {
		dept int64
		run  func() (moved bool, err error)
	}
	var jobs []job
	for _, id := range snap.LiveDepts() {
		d, _ := snap.Dept(id)
		g, want := groups[id], snap.ActiveIn(id)
		switch {
		case g == nil:
			jobs = append(jobs, job{id, func() (bool, error) { return s.createDeptGroup(ctx, d, want, admins[id]) }})
		case !diffDept(g.name, g.members, d.Name, want, admins[id]).empty():
			jobs = append(jobs, job{id, func() (bool, error) { return s.adjustDeptGroup(ctx, g.convID, snap.State.Seq, d, want) }})
		}
	}
	for id, g := range groups {
		if d, ok := snap.Dept(id); ok && d.Deleted && len(g.members) > 0 {
			jobs = append(jobs, job{id, func() (bool, error) { return s.dissolveDeptGroup(ctx, g.convID) }})
		}
	}
	var errs []error
	changed, done := false, 0
	for _, j := range jobs {
		moved, err := j.run()
		changed = changed || moved
		if err == nil {
			done++
		} else {
			errs = append(errs, fmt.Errorf("部门 %d：%w", j.dept, err))
		}
		if errors.Is(err, errDeptsStale) || ctx.Err() != nil {
			break
		}
	}
	if done > 0 {
		s.log.InfoContext(ctx, "已按组织数据更新部门群", "groups", done, "of", len(jobs))
	}
	if changed && s.onDeptGroups != nil {
		s.onDeptGroups(context.WithoutCancel(ctx))
	}
	return errors.Join(errs...)
}

// createDeptGroup 给部门建群，初始成员从头可见。人数不受 group_max_members 限制。moved 报告有没有人进出，下同。
func (s *Service) createDeptGroup(ctx context.Context, d *org.Dept, users, admins []int64) (moved bool, err error) {
	now := s.now()
	at := now.UTC().Truncate(time.Millisecond)
	members := make([]Member, len(users))
	for i, id := range users {
		members[i] = Member{UserID: id, Role: protocol.ConvRoleMember, JoinedAt: at}
		if slices.Contains(admins, id) {
			members[i].Role = protocol.ConvRoleAdmin
		}
	}
	ev, err := systemMsg(now, protocol.SystemContent{Event: protocol.SysEventGroupCreated, UserIDs: users})
	if err != nil {
		return false, err
	}
	msg, err := s.store.CreateConvWith(ctx, Conv{Type: protocol.ConvTypeGroup, Name: d.Name, DeptID: d.ID, CreatedAt: at}, members, ev, s.stamp)
	if errors.Is(err, ErrDuplicate) { // 另一个 im-server 刚建好
		return false, errDeptsStale
	}
	if err != nil {
		return false, err
	}
	s.pusher.Push(users, protocol.FrameMsgPush, messageView(msg), nil)
	s.groupMembers(msg.ConvID)
	return len(users) > 0, nil
}

// deptDiff 是部门群和组织数据的差别。
type deptDiff struct {
	name                               string  // 新群名，没变时为空
	stay, leave, join, promote, demote []int64 // promote、demote 是要设为、不再是群管理员的，刚加入的也算
}

func (d deptDiff) empty() bool {
	return d.name == "" && len(d.leave)+len(d.join)+len(d.promote)+len(d.demote) == 0
}

// diffDept 比较群名 name、成员 members 和部门名 dept、应有的成员 want、部门管理员 admins。
func diffDept(name string, members []db.MemberListRow, dept string, want, admins []int64) deptDiff {
	var d deptDiff
	if name != dept {
		d.name = dept
	}
	in, had, admin := make(map[int64]bool, len(want)), make(map[int64]bool, len(members)), make(map[int64]bool, len(admins))
	for _, id := range want {
		in[id] = true
	}
	for _, id := range admins {
		admin[id] = true
	}
	for _, m := range members {
		had[m.UserID] = true
		if !in[m.UserID] {
			d.leave = append(d.leave, m.UserID)
			continue
		}
		d.stay = append(d.stay, m.UserID)
		switch is := m.Role == protocol.ConvRoleAdmin; {
		case admin[m.UserID] && !is:
			d.promote = append(d.promote, m.UserID)
		case !admin[m.UserID] && is:
			d.demote = append(d.demote, m.UserID)
		}
	}
	for _, id := range want {
		if !had[id] {
			if d.join = append(d.join, id); admin[id] {
				d.promote = append(d.promote, id)
			}
		}
	}
	return d
}

// adjustDeptGroup 把一个部门群改成和组织数据一致：依次是改名、移出、加入、取消和设群管理员，有变化的各写一条事件。
// want 是按组织变更序号 seq 算的，锁住群以后发现序号已经变了就不改。
func (s *Service) adjustDeptGroup(ctx context.Context, convID, seq int64, d *org.Dept, want []int64) (moved bool, err error) {
	now := s.now()
	at := now.UTC().Truncate(time.Millisecond)
	var to [][]int64 // 每条事件推给谁：离开的人看不到后面的，刚加入的人看不到前面的
	msgs, err := s.store.InGroupTx(ctx, convID, s.stamp, func(t *GroupTx) error {
		st, err := t.q.GetOrgState(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if st.Seq != seq {
			return errDeptsStale
		}
		admins, err := deptAdmins(ctx, t.q)
		if err != nil {
			return err
		}
		members, err := t.Members()
		if err != nil {
			return err
		}
		df := diffDept(t.Conv.Name, members, d.Name, want, admins[d.ID])
		moved = len(df.leave)+len(df.join) > 0
		before, after := slices.Concat(df.stay, df.leave), slices.Concat(df.stay, df.join)
		write := func(c protocol.SystemContent, users []int64, do func(seq int64) error) error {
			seq, err := appendEvent(t, now, c)
			if err != nil {
				return err
			}
			to = append(to, users)
			return do(seq)
		}
		if df.name != "" {
			if err := write(protocol.SystemContent{Event: protocol.SysEventGroupRenamed, Name: df.name}, before,
				func(int64) error { return t.Rename(df.name, at) }); err != nil {
				return err
			}
		}
		for _, x := range []struct {
			event    string
			ids, see []int64
			do       func(seq int64) error
		}{
			{protocol.SysEventMemberRemoved, df.leave, before, func(seq int64) error { return t.Leave(df.leave, protocol.ConvStatusRemoved, seq, at) }},
			{protocol.SysEventMembersAdded, df.join, after, func(seq int64) error { return t.Join(df.join, seq-1, at) }},
			{protocol.SysEventAdminsRemoved, df.demote, after, func(int64) error { return t.SetRole(df.demote, protocol.ConvRoleMember) }},
			{protocol.SysEventAdminsAdded, df.promote, after, func(int64) error { return t.SetRole(df.promote, protocol.ConvRoleAdmin) }},
		} {
			if len(x.ids) == 0 {
				continue
			}
			if err := write(protocol.SystemContent{Event: x.event, UserIDs: x.ids}, x.see, x.do); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	for i, m := range msgs {
		s.pusher.Push(to[i], protocol.FrameMsgPush, messageView(m), nil)
	}
	if moved {
		s.groupMembers(convID)
	}
	return moved, nil
}

// dissolveDeptGroup 在部门删除后解散它的群。
func (s *Service) dissolveDeptGroup(ctx context.Context, convID int64) (moved bool, err error) {
	var all []int64
	msgs, err := s.store.InGroupTx(ctx, convID, s.stamp, func(t *GroupTx) error {
		members, err := t.Members()
		if err != nil || len(members) == 0 {
			return err
		}
		all, err = dissolve(t, s.now(), 0, members)
		return err
	})
	if err != nil {
		return false, err
	}
	s.pushEvents(ctx, convID, msgs, all...)
	return len(all) > 0, nil
}
