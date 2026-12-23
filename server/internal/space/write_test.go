package space

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// mkdir 经接口新建目录，返回 ID。
func (e *env) mkdir(t *testing.T, user, space, parent int64, name string) int64 {
	t.Helper()
	var out protocol.SpaceEntry
	e.call(t, user, "POST", fmt.Sprintf("/%d/dirs", space), fmt.Sprintf(`{"parent_id": %d, "name": %q}`, parent, name), 201, &out)
	if out.ID == 0 || out.ParentID != parent || out.Kind != "dir" || out.UpdatedBy.ID != user {
		t.Fatalf("新建目录 = %+v", out)
	}
	return out.ID
}

func TestMkdir(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	path := fmt.Sprintf("/%d/dirs", sp)
	a := e.mkdir(t, wang, sp, 0, "  技术方案 ")
	e.now = t0.Add(time.Hour)
	b := e.mkdir(t, li, sp, a, "Report")
	if got := e.names(t, wang, sp, fmt.Sprintf("parent_id=%d", a)); !slices.Equal(got, []string{"Report"}) {
		t.Errorf("下级 = %v", got)
	}
	var up protocol.SpaceEntry
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, a), "", 200, &up)
	if up.Name != "技术方案" || up.UpdatedBy.ID != li || !up.UpdatedAt.Equal(e.now) || up.DirCount != 1 {
		t.Errorf("上级目录 = %+v", up)
	}
	if len(e.audits) != 2 || e.audits[1].Action != "space.mkdir" || e.audits[1].Detail["name"] != "Report" || e.audits[1].Detail["entry_id"] != b {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	if got, want := e.flush(), []string{fmt.Sprintf("[9 17 19 21 50] [0 %d]", a)}; !slices.Equal(got, want) {
		t.Errorf("推送 = %v，应为 %v", got, want)
	}

	// 同名（不区分大小写）时建议新名称
	e.mkdir(t, wang, sp, a, "report (1)")
	err := e.call(t, wang, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "REPORT"}`, a), 409, nil)
	if wantCode(t, err, protocol.CodeSpaceNameExists); err.Details["suggested_name"] != "REPORT (2)" {
		t.Errorf("建议的名称 = %v", err.Details)
	}
	e.mkdir(t, wang, sp, a, "报告①") // 和“报告1”不算同名
	e.mkdir(t, wang, sp, a, "报告1")

	for _, c := range []struct {
		user int64
		body string
		want string
		code int
	}{
		{wang, `{"name": "x"}`, "map[parent_id:required]", 400},
		{wang, `{"parent_id": 0, "name": null}`, "map[name:required]", 400},
		{wang, `{"parent_id": 0, "name": " "}`, "map[name:required]", 400},
		{wang, `{"parent_id": 0, "name": ".."}`, "map[name:invalid]", 400},
		{wang, `{"parent_id": 0, "name": "a/b"}`, "map[name:invalid_char]", 400},
		{wang, `{"parent_id": 0, "name": "` + strings.Repeat("字", 129) + `"}`, "map[name:too_long]", 400},
		{wang, `[]`, "map[body:invalid_json]", 400},
	} {
		if err := e.call(t, c.user, "POST", path, c.body, c.code, nil); fmt.Sprint(err.Details["fields"]) != c.want {
			t.Errorf("%s = %v，应为 %s", c.body, err.Details, c.want)
		}
	}
	e.mkdir(t, wang, sp, 0, strings.Repeat("字", 128))

	// 只读成员不能写，不是成员的当作不存在
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", sp, wu, t0)
	wantCode(t, e.call(t, wu, "POST", path, `{"parent_id": 0, "name": "x"}`, 403, nil), protocol.CodeSpaceReadOnly)
	wantCode(t, e.call(t, qian, "POST", path, `{"parent_id": 0, "name": "x"}`, 404, nil), protocol.CodeNotFound)
	wantCode(t, e.call(t, wang, "POST", path, `{"parent_id": 99999, "name": "x"}`, 404, nil), protocol.CodeNotFound)

	// 最多 20 级
	parent := int64(0)
	for i := range maxDepth {
		parent = e.mkdir(t, wang, sp, parent, fmt.Sprintf("第%d级", i+1))
	}
	err = e.call(t, wang, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "x"}`, parent), 400, nil)
	if fmt.Sprint(err.Details["fields"]) != "map[parent_id:too_deep]" {
		t.Errorf("第 21 级 = %v", err)
	}
}

// 被共享的人按共享权限写，推送只含他看得到的目录。
func TestSharedMkdir(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, li, personal)
	a := e.mkdir(t, li, sp, 0, "资料")
	other := e.mkdir(t, li, sp, 0, "其他")
	e.share(t, sp, a, qian, "edit")
	e.share(t, sp, a, wang, "view")
	path := fmt.Sprintf("/%d/dirs", sp)
	b := e.mkdir(t, qian, sp, a, "钱敏建的")
	e.mkdir(t, li, sp, other, "x")
	wantCode(t, e.call(t, wang, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "x"}`, a), 403, nil), protocol.CodeSpaceReadOnly)
	for _, dir := range []int64{0, other} {
		wantCode(t, e.call(t, qian, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "x"}`, dir), 404, nil), protocol.CodeNotFound)
	}
	want := []string{fmt.Sprintf("[%d] [%d]", wang, a), fmt.Sprintf("[%d] [0 %d %d]", li, a, other), fmt.Sprintf("[%d] [%d]", qian, a)}
	slices.Sort(want)
	if got := e.flush(); !slices.Equal(got, want) {
		t.Errorf("推送 = %v，应为 %v", got, want)
	}
	e.mkdir(t, qian, sp, b, "下级")
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li) // 主人停用后不再推给任何人
	if got := e.flush(); len(got) != 0 {
		t.Errorf("主人停用后的推送 = %v", got)
	}
}

// 同时新建同名目录只有一个成功。
func TestMkdirConcurrent(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	done := make(chan error)
	for range 8 {
		go func() {
			_, err := e.svc.Mkdir(context.Background(), Actor{UserID: wang}, sp, protocol.SpaceMkdirRequest{Name: "同名"})
			done <- err
		}()
	}
	ok := 0
	for range 8 {
		if <-done == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Errorf("成功了 %d 个", ok)
	}
}

func TestFreeName(t *testing.T) {
	taken := []sql.NullString{nameKey("报告 (1).docx")}
	for _, c := range []struct {
		name, want string
		dir        bool
	}{
		{"报告.docx", "报告 (2).docx", false}, {"方案", "方案 (1)", true}, {"v1.2", "v1.2 (1)", true}, {".gitignore", ".gitignore (1)", false},
		{strings.Repeat("字", 128), strings.Repeat("字", 124) + " (1)", true},
	} {
		if got := freeName(c.name, c.dir, taken); got != c.want {
			t.Errorf("%s → %s，应为 %s", c.name, got, c.want)
		}
	}
}

// 窗口内的变化合并成一次推出，之后的重新计时。
func TestChangeBatch(t *testing.T) {
	got := make(chan string, 4)
	b := &changeBatch{window: 20 * time.Millisecond, pending: map[int64][]int64{}, flush: func(id int64, dirs []int64) { got <- fmt.Sprint(id, dirs) }}
	b.add(1, []int64{0, 5})
	b.add(1, []int64{5, 7})
	b.add(1, nil)
	if s := <-got; s != "1 [0 5 7]" {
		t.Errorf("合并后 = %s", s)
	}
	b.add(1, []int64{9})
	if s := <-got; s != "1 [9]" {
		t.Errorf("第二次 = %s", s)
	}
}

// accessors 与逐人判断权限的结果一致。
func TestAccessors(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, "项目周会", wang, li, qian)
	id := e.exec(t, "INSERT INTO spaces (kind, owner_ref, quota_bytes, created_at) VALUES ('group', ?, 100, ?)", conv, t0)
	snap, err := e.svc.org.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{id, e.spaceID(t, wang, dept3), e.spaceID(t, qian, protocol.SpaceListQuery{DeptID: 4}), e.spaceID(t, wang, personal)} {
		sp, err := load(ctx, e.svc.q, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := accessors(ctx, e.svc.q, snap, sp)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		var want []int64
		for _, u := range []int64{wang, zhang, wu, li, qian, chen, zhao, admin} {
			if e.get(t, u, id) != nil {
				want = append(want, u)
			}
		}
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("空间 %d 能访问的人 = %v，应为 %v", id, got, want)
		}
	}
}
