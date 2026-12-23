package space

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// 能搜的范围和复核：本人能访问的空间，加上共享给本人的文件夹；路径从看得到的一级开始。
func TestSearchScope(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	own, dept := e.spaceID(t, li, personal), e.spaceID(t, wang, dept3)
	top := e.mkdir(t, li, own, 0, "私人")
	dir := e.mkdir(t, li, own, top, "试点资料")
	sub := e.mkdir(t, li, own, dir, "评审")
	deep, _ := e.putFile(t, li, own, sub, "a.txt", "a")
	hidden, _ := e.putFile(t, li, own, top, "b.txt", "b")
	inDept, _ := e.putFile(t, wang, dept, 0, "c.txt", "c")
	e.setShares(t, li, own, dir, 200, "30:view")
	e.share(t, own, dir, chen, "view") // 共享之后停用的
	all := []int64{deep, hidden, inDept, dir, 999}

	// found 是 user 搜得到的：“目录项 路径”。
	found := func(user, spaceID int64) []string {
		t.Helper()
		got, err := e.svc.SearchResults(ctx, user, spaceID, all)
		if err != nil {
			return []string{err.Error()}
		}
		out := []string{}
		for id, f := range got {
			out = append(out, fmt.Sprintf("%d %s", id, f.Path))
		}
		slices.Sort(out)
		return out
	}
	want := func(name string, got []string, want ...string) {
		t.Helper()
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s = %q，应为 %q", name, got, want)
		}
	}
	none := errNotFound().Error()
	want("主人，全部", found(li, 0), fmt.Sprintf("%d 私人/试点资料/评审", deep), fmt.Sprintf("%d 私人", hidden), fmt.Sprintf("%d ", inDept))
	want("主人，只搜个人空间", found(li, own), fmt.Sprintf("%d 私人/试点资料/评审", deep), fmt.Sprintf("%d 私人", hidden))
	want("被共享的人，全部", found(qian, 0), fmt.Sprintf("%d 试点资料/评审", deep))
	want("被共享的人，只搜这个空间", found(qian, own), fmt.Sprintf("%d 试点资料/评审", deep))
	want("被共享的人搜没有权限的空间", found(qian, dept), none)
	want("没有共享的人", found(wu, own), none)
	want("空间不存在", found(li, 999), none)
	want("停用的人", found(chen, 0))

	scope, err := e.svc.SearchScope(ctx, qian, 0)
	if err != nil || !slices.Equal(scope.Folders, []int64{dir}) || len(scope.Spaces) == 0 || slices.Contains(scope.Spaces, own) {
		t.Errorf("范围 = %+v，%v", scope, err)
	}
	e.del(t, li, own, sub)
	want("进了回收站", found(qian, 0))
	e.setShares(t, li, own, dir, 200)
	want("取消共享以后", found(qian, own), none)

	other := e.mkdir(t, li, own, 0, "另一个")
	e.setShares(t, li, own, other, 200, "30:view")
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li)
	want("主人停用以后", found(qian, own), none)
}
