package org

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// testData 是可见性矩阵测试用的组织：
//
//	1 本单位（赵磊 50，单位领导，被隐藏）
//	├─ 2 办公室：张主任 10、王办公 11
//	├─ 3 信息技术部：李技术 20
//	│  ├─ 31 网络组：刘洋 22（同时属于财务部）
//	│  └─ 32 运维组：王强 21
//	├─ 4 财务部：钱财务 30
//	├─ 5 纪检组：孙纪检 40、周纪检 41（已停用）
//	├─ 6 空部门（没有人）
//	└─ 7 已撤销（已删除）
//
// 规则：财务部与纪检组隔离；赵磊只对办公室和李技术可见；信息技术部与办公室隔离（未启用）。
func testData() *Data {
	return &Data{
		State: State{Seq: 10, FullSeq: 3},
		Depts: []Dept{
			{ID: 1, Name: "本单位", LeaderIDs: []int64{50, 10}},
			{ID: 2, ParentID: 1, Name: "办公室", Sort: 1},
			{ID: 3, ParentID: 1, Name: "信息技术部", Sort: 2, LeaderIDs: []int64{20}},
			{ID: 4, ParentID: 1, Name: "财务部", Sort: 3},
			{ID: 5, ParentID: 1, Name: "纪检组", Sort: 4},
			{ID: 6, ParentID: 1, Name: "空部门", Sort: 5},
			{ID: 7, ParentID: 1, Name: "已撤销", Sort: 6, Deleted: true},
			{ID: 31, ParentID: 3, Name: "网络组", Sort: 1},
			{ID: 32, ParentID: 3, Name: "运维组", Sort: 2},
		},
		Users: []User{
			{ID: 1, Username: "admin", DisplayName: "系统管理员", Builtin: true},
			{ID: 10, Username: "BG0010", DisplayName: "张主任", Phone: "13700000010", Extension: "8010", Office: "二楼 201",
				Depts: []Membership{{DeptID: 2, Title: "主任", Primary: true, Sort: 1}}},
			{ID: 11, Username: "BG0011", DisplayName: "王办公", Phone: "13700000011",
				Depts: []Membership{{DeptID: 2, Primary: true, Sort: 2}}},
			{ID: 20, Username: "IT0020", DisplayName: "李技术", Phone: "13700000020",
				Depts: []Membership{{DeptID: 3, Title: "部门主任", Primary: true, Sort: 1}}},
			{ID: 21, Username: "IT0021", DisplayName: "王强", Phone: "13700000021", Extension: "8021", Office: "三楼 306", Signature: "值班电话 8021",
				Depts: []Membership{{DeptID: 32, Title: "系统管理员", Primary: true, Sort: 1}}},
			{ID: 22, Username: "IT0022", DisplayName: "刘洋", Phone: "13700000022",
				Depts: []Membership{{DeptID: 31, Primary: true, Sort: 1}, {DeptID: 4, Sort: 9}}},
			{ID: 30, Username: "CW0030", DisplayName: "钱财务", Phone: "13700000030",
				Depts: []Membership{{DeptID: 4, Primary: true, Sort: 1}}},
			{ID: 40, Username: "JJ0040", DisplayName: "孙纪检", Phone: "13700000040",
				Depts: []Membership{{DeptID: 5, Primary: true, Sort: 1}}},
			{ID: 41, Username: "JJ0041", DisplayName: "周纪检", Phone: "13700000041", Signature: "已离职", Disabled: true,
				Depts: []Membership{{DeptID: 5, Primary: true, Sort: 2}}},
			{ID: 50, Username: "LD0050", DisplayName: "赵磊", Phone: "13700000050", Extension: "8000",
				Depts: []Membership{{DeptID: 1, Title: "主任", Primary: true, Sort: 1}}},
		},
		Rules: []Rule{
			{ID: 1, Kind: RuleDeptIsolation, Enabled: true, DeptIDs: []int64{4, 5}},
			{ID: 2, Kind: RuleUserHidden, Enabled: true, HiddenUserIDs: []int64{50}, VisibleDeptIDs: []int64{2}, VisibleUserIDs: []int64{20}},
			{ID: 3, Kind: RuleDeptIsolation, Enabled: false, DeptIDs: []int64{3, 2}},
		},
	}
}

func view(t *testing.T, s *Snapshot, id int64) *View {
	t.Helper()
	v, ok := s.View(id)
	if !ok {
		t.Fatalf("没有人员 %d", id)
	}
	return v
}

// TestVisibilityMatrix 是交付项验收的可见性矩阵：每行是 viewer 能看到的人。
func TestVisibilityMatrix(t *testing.T) {
	s := newSnapshot(testData())
	all := []int64{1, 10, 11, 20, 21, 22, 30, 40, 41, 50}
	for _, c := range []struct {
		viewer int64
		sees   []int64
		why    string
	}{
		{10, []int64{10, 11, 20, 21, 22, 30, 40, 41, 50}, "办公室在赵磊的可见范围内"},
		{11, []int64{10, 11, 20, 21, 22, 30, 40, 41, 50}, "同上"},
		{20, []int64{10, 11, 20, 21, 22, 30, 40, 41, 50}, "李技术被单独列进赵磊的可见范围"},
		{21, []int64{10, 11, 20, 21, 22, 30, 40, 41}, "赵磊对他隐藏；未启用的隔离规则不生效"},
		{22, []int64{10, 11, 20, 21, 22, 30}, "刘洋同时属于财务部，与纪检组隔离"},
		{30, []int64{10, 11, 20, 21, 22, 30}, "财务部与纪检组互相看不到"},
		{40, []int64{10, 11, 20, 21, 40, 41}, "纪检组看不到财务部的人，也看不到兼任财务部的刘洋"},
		{50, []int64{10, 11, 20, 21, 22, 30, 40, 41, 50}, "被隐藏的人自己仍能看到任何人"},
		{1, []int64{1, 10, 11, 20, 21, 22, 30, 40, 41}, "系统管理员也受规则约束"},
	} {
		v := view(t, s, c.viewer)
		var got []int64
		for _, id := range all {
			if v.CanSee(id) {
				got = append(got, id)
			}
		}
		if !slices.Equal(got, c.sees) {
			t.Errorf("%d 看得到 %v，应为 %v（%s）", c.viewer, got, c.sees, c.why)
		}
		var users []int64
		for _, u := range v.Users() {
			users = append(users, u.ID)
		}
		if !slices.Equal(users, c.sees) {
			t.Errorf("%d 的 Users() = %v", c.viewer, users)
		}
	}
}

func TestDeptVisibility(t *testing.T) {
	s := newSnapshot(testData())
	for _, c := range []struct {
		viewer int64
		depts  []int64
		why    string
	}{
		{21, []int64{1, 2, 3, 31, 32, 4, 5}, "空部门和已删除的部门不出现"},
		{30, []int64{1, 2, 3, 31, 32, 4}, "与财务部隔离的纪检组连名称也看不到"},
		{40, []int64{1, 2, 3, 32, 5}, "与纪检组隔离的财务部看不到；网络组只有兼任财务部的刘洋，也看不到"},
		{22, []int64{1, 2, 3, 31, 32, 4}, "刘洋属于财务部，看不到纪检组"},
		{1, []int64{1, 2, 3, 31, 32, 4, 5}, "没有部门的人"},
	} {
		v := view(t, s, c.viewer)
		var got []int64
		for _, d := range v.Depts() {
			got = append(got, d.ID)
			if !v.CanSeeDept(d.ID) {
				t.Errorf("CanSeeDept(%d) 与 Depts() 不一致", d.ID)
			}
		}
		if !slices.Equal(got, c.depts) {
			t.Errorf("%d 看到的部门 %v，应为 %v（%s）", c.viewer, got, c.depts, c.why)
		}
	}
	for _, id := range []int64{6, 7, 99} {
		if view(t, s, 21).CanSeeDept(id) {
			t.Errorf("部门 %d 不应可见", id)
		}
	}
}

// 本人所在的部门及其上级总是可见，即使只有本人、或在隔离规则的另一方。
func TestOwnDeptAlwaysVisible(t *testing.T) {
	d := testData()
	d.Users = append(d.Users, User{ID: 60, Username: "KB0060", DisplayName: "新人", Depts: []Membership{{DeptID: 6, Primary: true}}})
	d.Rules = append(d.Rules, Rule{ID: 4, Kind: RuleDeptIsolation, Enabled: true, DeptIDs: []int64{6, 1}})
	s := newSnapshot(d)
	v := view(t, s, 60)
	if !v.CanSeeDept(6) || !v.CanSeeDept(1) {
		t.Errorf("新人看不到自己的部门：%v", v.Depts())
	}
	// 本单位与空部门隔离：新人看不到除自己以外的人，本单位下其他部门也看不到。
	if v.CanSee(21) || v.CanSeeDept(3) {
		t.Error("隔离后不应看到其他人和其他部门")
	}
	// 本单位的人看不到空部门里的新人，也看不到空部门。
	if v := view(t, s, 21); v.CanSee(60) || v.CanSeeDept(6) {
		t.Error("王强不应看到新人和空部门")
	}
}

// 一个人被几条规则隐藏时，要在每条规则的范围内才看得到（最保守）。
func TestHiddenByTwoRules(t *testing.T) {
	d := testData()
	d.Rules = append(d.Rules, Rule{ID: 5, Kind: RuleUserHidden, Enabled: true, HiddenUserIDs: []int64{50}, VisibleUserIDs: []int64{10, 21}})
	s := newSnapshot(d)
	for viewer, want := range map[int64]bool{10: true, 11: false, 20: false, 21: false} {
		if got := view(t, s, viewer).CanSee(50); got != want {
			t.Errorf("%d 看得到赵磊 = %v，应为 %v", viewer, got, want)
		}
	}
}

func TestContactFields(t *testing.T) {
	s := newSnapshot(testData())
	scopes := FieldScopes{
		Default:   map[string]string{protocol.OrgFieldPhone: ScopeSameDept},
		Overrides: map[int64]map[string]string{50: {protocol.OrgFieldPhone: ScopeNobody, protocol.OrgFieldOffice: "weird"}},
	}
	zhang, _ := s.User(10)
	// 同部门看得到手机号。
	if c := view(t, s, 11).Contact(zhang, scopes); c.Phone != "13700000010" || len(c.Restricted) != 0 {
		t.Errorf("王办公看张主任 = %+v", c)
	}
	// 范围外：没有手机号，phone 列进 restricted，其他字段照常。
	c := view(t, s, 21).Contact(zhang, scopes)
	if c.Phone != "" || !slices.Equal(c.Restricted, []string{protocol.OrgFieldPhone}) || c.Extension != "8010" || c.Office != "二楼 201" {
		t.Errorf("王强看张主任 = %+v", c)
	}
	// “仅本部门”不含上下级：信息技术部的李技术看运维组的王强也不公开。
	wang, _ := s.User(21)
	if c := view(t, s, 20).Contact(wang, scopes); c.Phone != "" || !slices.Contains(c.Restricted, protocol.OrgFieldPhone) {
		t.Errorf("李技术看王强 = %+v", c)
	}
	// 本人看自己不过滤。
	if c := view(t, s, 21).Contact(wang, scopes); c.Phone != "13700000021" || c.Restricted != nil || c.Signature != "值班电话 8021" {
		t.Errorf("王强看自己 = %+v", c)
	}
	// 对个别人单独设：同部门也不公开；不认识的范围按不公开；字段没值也列进 restricted（不借空值暴露有没有）。
	zhao, _ := s.User(50)
	c = view(t, s, 10).Contact(zhao, scopes)
	if c.Phone != "" || c.Office != "" || c.Extension != "8000" ||
		!slices.Equal(c.Restricted, []string{protocol.OrgFieldPhone, protocol.OrgFieldOffice}) {
		t.Errorf("张主任看赵磊 = %+v", c)
	}
	// 拼音、部门。
	if c.Pinyin != "zhaolei" || c.PinyinInitials != "zl" ||
		!slices.Equal(c.Depts, []protocol.OrgMembership{{DeptID: 1, Title: "主任", Primary: true, Sort: 1}}) {
		t.Errorf("赵磊的拼音和部门 = %+v", c)
	}
	// 已停用的人只给工号、姓名、拼音和部门。
	zhou, _ := s.User(41)
	if c := view(t, s, 40).Contact(zhou, scopes); !c.Disabled || c.Phone != "" || c.Signature != "" || c.Restricted != nil || c.Username != "JJ0041" || len(c.Depts) != 1 {
		t.Errorf("已停用的周纪检 = %+v", c)
	}
	if c := LimitedContact(zhao); !reflect.DeepEqual(c, protocol.OrgContact{ID: 50, DisplayName: "赵磊", Limited: true}) {
		t.Errorf("LimitedContact = %+v", c)
	}
}

func TestMembers(t *testing.T) {
	s := newSnapshot(testData())
	ids := func(us []*User) []int64 {
		var out []int64
		for _, u := range us {
			out = append(out, u.ID)
		}
		return out
	}
	v := view(t, s, 21)
	// 连同下级部门：按部门先后（信息技术部、网络组、运维组）排；刘洋的主部门网络组在范围内，放在网络组。
	if got := ids(v.Members(3, false)); !slices.Equal(got, []int64{20, 22, 21}) {
		t.Errorf("信息技术部成员 = %v", got)
	}
	if got := ids(v.Members(3, true)); !slices.Equal(got, []int64{20}) {
		t.Errorf("信息技术部直属成员 = %v", got)
	}
	// 刘洋的主部门不在财务部范围内，放在财务部，按部门内排序排在钱财务后面。
	if got := ids(v.Members(4, false)); !slices.Equal(got, []int64{30, 22}) {
		t.Errorf("财务部成员 = %v", got)
	}
	// 已停用的人不列；看不到的赵磊不列。
	if got := ids(v.Members(5, false)); !slices.Equal(got, []int64{40}) {
		t.Errorf("纪检组成员 = %v", got)
	}
	if got := ids(v.Members(1, true)); len(got) != 0 {
		t.Errorf("本单位直属成员 = %v", got)
	}
	// 人数：本单位下看得到、账号正常的人，一人多部门只算一次。
	if n := v.MemberCount(1); n != 7 {
		t.Errorf("本单位人数 = %d", n)
	}
	if n := view(t, s, 10).MemberCount(1); n != 8 {
		t.Errorf("张主任看本单位人数 = %d", n)
	}
	// 同一部门内按排序、再按拼音。
	d := testData()
	d.Users[1].Depts[0].Sort, d.Users[2].Depts[0].Sort = 5, 5 // 张主任 zhangzhuren、王办公 wangbangong
	if got := ids(view(t, newSnapshot(d), 21).Members(2, true)); !slices.Equal(got, []int64{11, 10}) {
		t.Errorf("同排序按拼音 = %v", got)
	}
}

func TestDeptLeaders(t *testing.T) {
	s := newSnapshot(testData())
	root := s.depts[1]
	if got := view(t, s, 21).Dept(root); !slices.Equal(got.LeaderIDs, []int64{10}) || got.ParentID != nil {
		t.Errorf("王强看本单位 = %+v", got)
	}
	if got := view(t, s, 11).Dept(root); !slices.Equal(got.LeaderIDs, []int64{50, 10}) {
		t.Errorf("王办公看本单位 = %+v", got)
	}
	if got := view(t, s, 11).Dept(s.depts[31]); got.ParentID == nil || *got.ParentID != 3 || got.LeaderIDs != nil {
		t.Errorf("网络组 = %+v", got)
	}
}

func TestFieldScopesDigest(t *testing.T) {
	a := FieldScopes{}
	b := FieldScopes{Default: map[string]string{protocol.OrgFieldPhone: ScopeAll}}
	c := FieldScopes{Default: map[string]string{protocol.OrgFieldPhone: ScopeSameDept}}
	d := FieldScopes{Overrides: map[int64]map[string]string{50: {protocol.OrgFieldPhone: ScopeNobody}}}
	if !slices.Equal(a.digest(), b.digest()) {
		t.Error("没设和设为 all 应相同")
	}
	if slices.Equal(a.digest(), c.digest()) || slices.Equal(a.digest(), d.digest()) {
		t.Error("设置变了摘要应变")
	}
}

// fakeStore 是内存里的 Store，记下 Load 的次数；UpdateProfile 像 MySQLStore 一样取新号。
type fakeStore struct {
	mu        sync.Mutex
	data      *Data
	loads     atomic.Int32
	avatarMax map[int64]int64 // 用过的最大头像版本
}

func (f *fakeStore) State(context.Context) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data.State, nil
}

func (f *fakeStore) Load(context.Context) (*Data, error) {
	f.loads.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneData(f.data), nil
}

func (f *fakeStore) UpdateProfile(_ context.Context, userID int64, signature, extension *string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.data.Users {
		u := &f.data.Users[i]
		if u.ID != userID {
			continue
		}
		if signature != nil {
			u.Signature = *signature
		}
		if extension != nil {
			u.Extension = *extension
		}
		f.data.State.Seq++
		u.Seq = f.data.State.Seq
		return nil
	}
	return ErrNotFound
}

func (f *fakeStore) SetAvatar(_ context.Context, userID, fileID int64, _ time.Time) (ver, old int64, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.avatarMax == nil {
		f.avatarMax = map[int64]int64{}
	}
	for i := range f.data.Users {
		u := &f.data.Users[i]
		if u.ID != userID {
			continue
		}
		if old = u.AvatarFile; fileID == 0 && old == 0 {
			return 0, 0, nil
		}
		if fileID != 0 {
			f.avatarMax[userID]++
			ver = f.avatarMax[userID]
		}
		u.AvatarVer, u.AvatarFile = ver, fileID
		f.data.State.Seq++
		u.Seq = f.data.State.Seq
		return ver, old, nil
	}
	return 0, 0, ErrNotFound
}

// change 在锁里改数据（模拟写入方），改完的数据下次 Load 时读到。
func (f *fakeStore) change(fn func(d *Data)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.data)
}

// cloneData 深拷贝，快照不和 fakeStore 共用切片。
func cloneData(d *Data) *Data {
	out := &Data{State: d.State}
	for _, dp := range d.Depts {
		dp.LeaderIDs = slices.Clone(dp.LeaderIDs)
		out.Depts = append(out.Depts, dp)
	}
	for _, u := range d.Users {
		u.Depts = slices.Clone(u.Depts)
		out.Users = append(out.Users, u)
	}
	for _, r := range d.Rules {
		r.DeptIDs, r.HiddenUserIDs = slices.Clone(r.DeptIDs), slices.Clone(r.HiddenUserIDs)
		r.VisibleDeptIDs, r.VisibleUserIDs = slices.Clone(r.VisibleDeptIDs), slices.Clone(r.VisibleUserIDs)
		out.Rules = append(out.Rules, r)
	}
	return out
}

func TestCache(t *testing.T) {
	ctx := context.Background()
	f := &fakeStore{data: testData()}
	c := NewCache(f)
	s1, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := c.Snapshot(ctx)
	if s1 != s2 || f.loads.Load() != 1 {
		t.Fatalf("序号没变应复用缓存：loads = %d", f.loads.Load())
	}
	// 规则变化（全量序号）：重新读。
	f.change(func(d *Data) {
		d.State = State{Seq: 11, FullSeq: 11}
		d.Rules = nil
	})
	s3, _ := c.Snapshot(ctx)
	if s3 == s1 || f.loads.Load() != 2 || !view(t, s3, 21).CanSee(50) {
		t.Fatal("规则变化后应重新读并生效")
	}
}
