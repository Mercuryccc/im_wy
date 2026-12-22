package org

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

var t0 = time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)

func mustExec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s：%v", query, err)
	}
}

func TestMySQLStore(t *testing.T) {
	conn := mysqltest.New(t)
	ctx := context.Background()
	s := NewMySQLStore(conn)

	// 还没有任何变更：序号为 0，没有数据。
	st, err := s.State(ctx)
	if err != nil || st != (State{}) {
		t.Fatalf("State = %+v, %v", st, err)
	}
	d, err := s.Load(ctx)
	if err != nil || len(d.Depts)+len(d.Users)+len(d.Rules) != 0 {
		t.Fatalf("Load = %+v, %v", d, err)
	}

	mustExec(t, conn, `INSERT INTO departments (id, parent_id, name, path, sort, source, leader_ids, org_seq, created_at, updated_at, deleted_at) VALUES
		(1, NULL, '本单位', '/1/', 0, 'manual', NULL, 1, ?, ?, NULL),
		(3, 1, '信息技术部', '/1/3/', 2, 'manual', '[12, 21]', 2, ?, ?, NULL),
		(9, 1, '已撤销', '/1/9/', 5, 'manual', NULL, 3, ?, ?, ?)`, t0, t0, t0, t0, t0, t0, t0)
	mustExec(t, conn, `INSERT INTO users (id, username, display_name, password_hash, status, source, phone, extension, office, signature, org_seq, created_at, updated_at) VALUES
		(1, 'admin', '系统管理员', 'x', 'active', 'builtin', '', '', '', '', 0, ?, ?),
		(12, 'IT0012', '赵磊', 'x', 'active', 'import', '13700000012', '8012', '三楼 301', '', 4, ?, ?),
		(21, 'IT0002', '李娜', 'x', 'disabled', 'manual', '', '8002', '', '值班', 5, ?, ?)`, t0, t0, t0, t0, t0, t0)
	mustExec(t, conn, `INSERT INTO user_departments (user_id, dept_id, title, is_primary, sort) VALUES
		(12, 3, '部门主任', TRUE, 1), (21, 1, '', FALSE, 9), (21, 3, '副主任', TRUE, 2)`)
	mustExec(t, conn, `INSERT INTO visibility_rules (kind, subject, scope, enabled, created_at, updated_at) VALUES
		('dept_isolation', '[3, 9]', NULL, TRUE, ?, ?),
		('user_hidden', '[12]', '{"dept_ids": [3], "user_ids": [21]}', FALSE, ?, ?)`, t0, t0, t0, t0)

	q := db.New(conn)
	if seq, err := q.NextOrgSeq(ctx); err != nil || seq != 1 {
		t.Fatalf("第一次取号 = %d, %v", seq, err)
	}
	if seq, err := q.NextOrgSeq(ctx); err != nil || seq != 2 {
		t.Fatalf("第二次取号 = %d, %v", seq, err)
	}
	if seq, err := q.NextOrgSeqFull(ctx); err != nil || seq != 3 {
		t.Fatalf("全量取号 = %d, %v", seq, err)
	}
	if seq, err := q.NextOrgSeq(ctx); err != nil || seq != 4 {
		t.Fatalf("再取号 = %d, %v", seq, err)
	}
	if st, err := s.State(ctx); err != nil || st != (State{Seq: 4, FullSeq: 3}) {
		t.Fatalf("State = %+v, %v", st, err)
	}

	d, err = s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != (State{Seq: 4, FullSeq: 3}) {
		t.Errorf("Load.State = %+v", d.State)
	}
	wantDepts := []Dept{
		{ID: 1, Name: "本单位", Seq: 1},
		{ID: 3, ParentID: 1, Name: "信息技术部", Sort: 2, LeaderIDs: []int64{12, 21}, Seq: 2},
		{ID: 9, ParentID: 1, Name: "已撤销", Sort: 5, Seq: 3, Deleted: true},
	}
	if !slices.EqualFunc(d.Depts, wantDepts, deptEqual) {
		t.Errorf("Depts = %+v", d.Depts)
	}
	if len(d.Users) != 3 || !d.Users[0].Builtin || d.Users[1].Disabled || !d.Users[2].Disabled {
		t.Fatalf("Users = %+v", d.Users)
	}
	zl := d.Users[1]
	if zl.Phone != "13700000012" || zl.Extension != "8012" || zl.Office != "三楼 301" || zl.Seq != 4 ||
		!slices.Equal(zl.Depts, []Membership{{DeptID: 3, Title: "部门主任", Primary: true, Sort: 1}}) {
		t.Errorf("赵磊 = %+v", zl)
	}
	// 主部门在前。
	if ln := d.Users[2]; !slices.Equal(ln.Depts, []Membership{{DeptID: 3, Title: "副主任", Primary: true, Sort: 2}, {DeptID: 1, Sort: 9}}) {
		t.Errorf("李娜的部门 = %+v", ln.Depts)
	}
	if len(d.Rules) != 2 ||
		d.Rules[0].Kind != RuleDeptIsolation || !d.Rules[0].Enabled || !slices.Equal(d.Rules[0].DeptIDs, []int64{3, 9}) ||
		d.Rules[1].Kind != RuleUserHidden || d.Rules[1].Enabled || !slices.Equal(d.Rules[1].HiddenUserIDs, []int64{12}) ||
		!slices.Equal(d.Rules[1].VisibleDeptIDs, []int64{3}) || !slices.Equal(d.Rules[1].VisibleUserIDs, []int64{21}) {
		t.Errorf("Rules = %+v", d.Rules)
	}

	// 改本人资料：只改给出的字段，并记新号。
	sig := "值班电话 8012"
	if err := s.UpdateProfile(ctx, 12, &sig, nil, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	ext := ""
	if err := s.UpdateProfile(ctx, 12, nil, &ext, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	d, _ = s.Load(ctx)
	if zl := d.Users[1]; zl.Signature != sig || zl.Extension != "" || zl.Seq != 6 || d.State.Seq != 6 {
		t.Errorf("改资料后 = %+v, %+v", zl, d.State)
	}
	if err := s.UpdateProfile(ctx, 404, &sig, nil, t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的人 = %v", err)
	}

	// 头像：版本只增不减，删除后再上传接着往上加；本来就没有头像时删除不取号。
	for i, c := range []struct{ file, ver, old int64 }{{7, 1, 0}, {8, 2, 7}, {0, 0, 8}, {0, 0, 0}, {9, 3, 0}} {
		if ver, old, err := s.SetAvatar(ctx, 12, c.file, t0); err != nil || ver != c.ver || old != c.old {
			t.Errorf("第 %d 次 = %d %d, %v", i, ver, old, err)
		}
	}
	d, _ = s.Load(ctx)
	if zl := d.Users[1]; zl.AvatarVer != 3 || zl.AvatarFile != 9 || zl.Seq != 10 || d.Users[0].AvatarVer != 0 {
		t.Errorf("换头像后 = %+v", zl)
	}
	if _, _, err := s.SetAvatar(ctx, 404, 1, t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的人换头像 = %v", err)
	}

	// 格式不对的规则报错，不能当作没有规则。
	mustExec(t, conn, `INSERT INTO visibility_rules (kind, subject, scope, enabled, created_at, updated_at) VALUES ('dept_isolation', '[3]', NULL, TRUE, ?, ?)`, t0, t0)
	if _, err := s.Load(ctx); err == nil {
		t.Error("只有一个部门的隔离规则应报错")
	}
}

func deptEqual(a, b Dept) bool {
	return a.ID == b.ID && a.ParentID == b.ParentID && a.Name == b.Name && a.Sort == b.Sort &&
		slices.Equal(a.LeaderIDs, b.LeaderIDs) && a.Seq == b.Seq && a.Deleted == b.Deleted
}

// TestServiceOverMySQL 在真实 MySQL 上走一遍：全量同步、改签名、增量同步。
func TestServiceOverMySQL(t *testing.T) {
	conn := mysqltest.New(t)
	ctx := context.Background()
	mustExec(t, conn, `INSERT INTO departments (id, parent_id, name, path, sort, source, created_at, updated_at) VALUES
		(1, NULL, '本单位', '/1/', 0, 'manual', ?, ?), (4, 1, '财务部', '/1/4/', 1, 'manual', ?, ?), (5, 1, '纪检组', '/1/5/', 2, 'manual', ?, ?)`,
		t0, t0, t0, t0, t0, t0)
	mustExec(t, conn, `INSERT INTO users (id, username, display_name, password_hash, status, source, phone, created_at, updated_at) VALUES
		(30, 'CW0030', '钱财务', 'x', 'active', 'manual', '13700000030', ?, ?),
		(31, 'CW0031', '孙会计', 'x', 'active', 'manual', '13700000031', ?, ?),
		(40, 'JJ0040', '孙纪检', 'x', 'active', 'manual', '13700000040', ?, ?)`, t0, t0, t0, t0, t0, t0)
	mustExec(t, conn, `INSERT INTO user_departments (user_id, dept_id, is_primary, sort) VALUES (30, 4, TRUE, 1), (31, 4, TRUE, 2), (40, 5, TRUE, 1)`)
	mustExec(t, conn, `INSERT INTO visibility_rules (kind, subject, enabled, created_at, updated_at) VALUES ('dept_isolation', '[4, 5]', TRUE, ?, ?)`, t0, t0)

	svc := New(Config{Store: NewMySQLStore(conn), Now: func() time.Time { return t0 }})
	r, err := svc.Sync(ctx, 30, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != "full" || len(r.Users) != 2 || r.Users[0].Pinyin != "qiancaiwu" || len(r.Depts) != 2 {
		t.Fatalf("全量 = %+v", r)
	}
	sig := "月底结账"
	if _, err := svc.UpdateMe(ctx, 31, protocol.OrgUpdateMeRequest{Signature: &sig}); err != nil {
		t.Fatal(err)
	}
	d, err := svc.Sync(ctx, 30, r.Version)
	if err != nil || d.Mode != "delta" || len(d.Users) != 1 || d.Users[0].ID != 31 || d.Users[0].Signature != sig {
		t.Fatalf("增量 = %+v, %v", d, err)
	}
	if _, err := svc.User(ctx, 40, 30); err == nil {
		t.Error("纪检组不应看到财务部的人")
	}
	// 注册页：隔离的财务部、纪检组不列出。
	if ds, err := svc.Departments().ForRegistration(ctx); err != nil || len(ds) != 1 || ds[0].ID != 1 {
		t.Errorf("注册页的部门 = %+v, %v", ds, err)
	}
}
