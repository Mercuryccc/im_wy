package space

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// setShares 经接口设置共享名单，to 是“用户 ID:权限”。
func (e *env) setShares(t *testing.T, user, space, entry int64, want int, to ...string) ([]string, protocol.Error) {
	t.Helper()
	var items []string
	for _, x := range to {
		id, perm, _ := strings.Cut(x, ":")
		items = append(items, fmt.Sprintf(`{"user_id": %s, "perm": %q}`, id, perm))
	}
	var resp protocol.SpaceSharesResponse
	err := e.call(t, user, "PUT", fmt.Sprintf("/%d/entries/%d/shares", space, entry), `{"items": [`+strings.Join(items, ",")+`]}`, want, &resp)
	return shareText(resp), err
}

func shareText(resp protocol.SpaceSharesResponse) []string {
	out := []string{}
	for _, s := range resp.Items {
		out = append(out, fmt.Sprintf("%d%s:%s@%d", s.User.ID, s.User.DisplayName, s.Perm, s.SharedAt.Hour()))
	}
	return out
}

func TestShares(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, li, personal)
	dir := e.mkdir(t, li, sp, 0, "试点资料")
	entry, _ := e.putFile(t, li, sp, dir, "a.txt", "a")
	path := fmt.Sprintf("/%d/entries/%d/shares", sp, dir)
	notified := func() []int64 {
		var out []int64
		for _, p := range e.pushes {
			if p.d == (protocol.SpaceUpdatedEvent{Kind: "space_updated", SpaceID: sp}) {
				out = append(out, p.users...)
			}
		}
		e.pushes = nil
		slices.Sort(out)
		return out
	}

	if got, _ := e.setShares(t, li, sp, dir, 200, "9:view", "30:edit"); !slices.Equal(got, []string{"9王强:view@1", "30钱敏:edit@1"}) {
		t.Errorf("共享名单 = %v", got)
	}
	if got := notified(); !slices.Equal(got, []int64{wang, qian}) {
		t.Errorf("推给 %v", got)
	}
	// 改权限不改共享时间；不在名单里的取消；没有变化的人不推
	e.now = t0.Add(time.Hour)
	e.setShares(t, li, sp, dir, 200, "9:view", "30:edit", "17:view")
	if got := notified(); !slices.Equal(got, []int64{zhang}) {
		t.Errorf("新增一人时推给 %v", got)
	}
	if got, _ := e.setShares(t, li, sp, dir, 200, "17:view", "9:edit"); !slices.Equal(got, []string{"9王强:edit@1", "17张伟:view@2"}) {
		t.Errorf("改名单后 = %v", got)
	}
	if got := notified(); !slices.Equal(got, []int64{wang, qian}) {
		t.Errorf("改权限和取消时推给 %v", got)
	}
	if last := e.audits[len(e.audits)-1]; last.Action != "space.share" || fmt.Sprint(last.Detail["removed"]) != "[30]" || fmt.Sprint(last.Detail["changed"]) != "[{9 edit}]" {
		t.Errorf("操作日志 = %+v", last)
	}
	var resp protocol.SpaceSharesResponse
	if e.call(t, li, "GET", path, "", 200, &resp); len(resp.Items) != 2 {
		t.Errorf("GET = %+v", resp)
	}

	e.exec(t, `INSERT INTO visibility_rules (kind, subject, scope, enabled, created_at, updated_at)
		VALUES ('dept_isolation', '[3, 4]', NULL, TRUE, ?, ?)`, t0, t0)
	e.org(t, "UPDATE org_state SET full_seq = seq + 1")
	for _, c := range []struct {
		to     []string
		fields string
		ids    string
	}{
		{[]string{"9:x"}, "map[items[0].perm:invalid]", "[]"},
		{[]string{"21:view", "35:view", "999:view", "9:view"}, "map[items:user_not_allowed]", "[21 35 999]"}, // 自己、停用的、不存在的
		{[]string{"30:view"}, "map[items:user_not_allowed]", "[30]"},                                         // 通讯录里看不到的
		{[]string{"9:view", "9:edit"}, "map[items:duplicate]", "[]"},
		{slices.Repeat([]string{"9:view"}, 101), "map[items:too_many]", "[]"},
	} {
		_, err := e.setShares(t, li, sp, dir, 400, c.to...)
		if fmt.Sprint(err.Details["fields"]) != c.fields || fmt.Sprint(err.Details["user_ids"]) != c.ids {
			t.Errorf("%v = %v", c.to[0], err.Details)
		}
	}
	// 只有主人能看名单和设置，被共享的人也不行；文件、根目录、部门空间不能共享
	for _, u := range []int64{wang, zhang, zhao} {
		wantCode(t, e.call(t, u, "GET", path, "", 404, nil), protocol.CodeNotFound)
		_, err := e.setShares(t, u, sp, dir, 404)
		wantCode(t, err, protocol.CodeNotFound)
	}
	_, err := e.setShares(t, li, sp, entry, 400, "9:view")
	wantCode(t, err, protocol.CodeInvalidRequest)
	_, err = e.setShares(t, li, sp, 0, 404, "9:view")
	wantCode(t, err, protocol.CodeNotFound)
	dept := e.spaceID(t, li, dept3)
	d := e.mkdir(t, li, dept, 0, "x")
	_, err = e.setShares(t, li, dept, d, 400, "9:view")
	wantCode(t, err, protocol.CodeInvalidRequest)
	wantCode(t, e.call(t, li, "GET", fmt.Sprintf("/%d/entries/%d/shares", dept, d), "", 404, nil), protocol.CodeNotFound)
	if got, _ := e.setShares(t, li, sp, dir, 200); len(got) != 0 {
		t.Errorf("取消全部共享 = %v", got)
	}
	wantCode(t, e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, entry), "", 404, nil), protocol.CodeNotFound)
}
