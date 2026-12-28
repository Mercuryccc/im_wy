package im

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func TestAddAndRemoveMembers(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	e.set(t, func(v *protocol.AdminMessageSettings) { v.GroupMaxMembers = 5 })
	g := newGroup(t, e.svc.store, 1, 2, 3)
	e.exec(t, "UPDATE conversation_members SET role = 'admin' WHERE conv_id = ? AND user_id = 2", g)
	if _, err := e.send(1, g, 1, "text", `{"text":"入群前的消息"}`); err != nil {
		t.Fatal(err)
	}
	add := func(uid int64, ids ...int64) (*protocol.Conv, error) {
		return e.svc.AddMembers(ctx, uid, g, protocol.ConvAddMembersRequest{UserIDs: ids})
	}
	rm := func(uid, target int64) error { return e.svc.RemoveMember(ctx, uid, g, target) }
	seen := func(uid int64) []int64 {
		r, err := e.svc.SyncMsgs(ctx, uid, protocol.SyncMsgsRequest{ConvID: g})
		if err != nil {
			t.Fatal(err)
		}
		return seqsOf(r.Items)
	}

	// 普通成员也能拉人，已在群里的跳过；新成员从加入事件开始可见，拉不到入群前的消息。
	e.push.pushes = nil
	c, err := add(3, 4, 2, 4)
	if err != nil || c.MemberCount != 4 || c.MaxSeq != 2 {
		t.Fatalf("add = %+v %v", c, err)
	}
	evs, seqs := events(t, e.push.pushes)
	if len(evs) != 1 || evs[0].Event != protocol.SysEventMembersAdded || evs[0].ActorID != 3 || !slices.Equal(evs[0].UserIDs, []int64{4}) ||
		seqs[0] != 2 || !slices.Equal(e.push.pushes[0].users, []int64{1, 2, 3, 4}) {
		t.Errorf("event = %+v %v", evs, e.push.pushes)
	}
	if got := seen(4); !slices.Equal(got, []int64{2}) {
		t.Errorf("新成员看到 %v", got)
	}
	e.push.pushes = nil
	if c, err := add(1, 2, 3); err != nil || c.MaxSeq != 2 || len(e.push.pushes) != 0 { // 都已在群里，不生成事件
		t.Errorf("noop add = %+v %v", c, err)
	}

	// 看不到、不存在、已停用的人：not_found，列出这些人；超过上限：group_full。
	e.dir.hidden[[2]int64{3, 6}] = true
	e.dir.disabled[7] = true
	_, err = add(3, 6, 7, 404, 5)
	var fe *Error
	if !errors.As(err, &fe) || fe.Body.Code != protocol.CodeNotFound || !slices.Equal(fe.Body.Details["user_ids"].([]int64), []int64{6, 7, 404}) {
		t.Errorf("bad users = %v", err)
	}
	_, err = add(1, 5, 6)
	if !errors.As(err, &fe) || fe.Body.Code != protocol.CodeConvGroupFull || fe.Body.Details["max_members"] != 5 || fe.Body.Details["member_count"] != 4 {
		t.Errorf("full = %v", err)
	}
	if c, err := add(1, 5); err != nil || c.MemberCount != 5 {
		t.Errorf("add 5 = %+v %v", c, err)
	}

	// 移人的权限。
	e.exec(t, "UPDATE conversation_members SET role = 'admin' WHERE conv_id = ? AND user_id = 5", g)
	for _, tc := range []struct {
		uid, target int64
		code        string
	}{{3, 4, protocol.CodeForbidden}, {2, 1, protocol.CodeForbidden}, {2, 5, protocol.CodeForbidden},
		{2, 2, protocol.CodeInvalidRequest}, {9, 4, protocol.CodeNotFound}} {
		wantCode(t, rm(tc.uid, tc.target), tc.code)
	}
	if err := rm(1, 5); err != nil { // 群主移出群管理员
		t.Fatal(err)
	}
	e.push.pushes = nil
	if err := rm(2, 4); err != nil { // 群管理员移出普通成员，被移出的人也收到
		t.Fatal(err)
	}
	evs, seqs = events(t, e.push.pushes)
	if len(evs) != 1 || evs[0].Event != protocol.SysEventMemberRemoved || !slices.Equal(evs[0].UserIDs, []int64{4}) || seqs[0] != 5 ||
		!slices.Equal(e.push.pushes[0].users, []int64{1, 2, 3, 4}) {
		t.Errorf("removed = %+v %+v", evs, e.push.pushes)
	}
	if cv, _ := e.svc.Conv(ctx, 4, g); cv.Status != protocol.ConvStatusRemoved || cv.LeftSeq != 5 || !slices.Equal(seen(4), []int64{2, 3, 4, 5}) {
		t.Errorf("removed view = %+v", cv)
	}
	e.push.pushes = nil
	if err := rm(2, 4); err != nil || len(e.push.pushes) != 0 { // 已不在群里
		t.Errorf("again = %v", err)
	}

	// 被移出的人重新加入，按新成员处理。
	if _, err := add(1, 4); err != nil {
		t.Fatal(err)
	}
	if cv, _ := e.svc.Conv(ctx, 4, g); cv.Status != protocol.ConvStatusActive || cv.JoinedSeq != 5 || cv.LeftSeq != 0 ||
		cv.ReadSeq != 5 || !slices.Equal(seen(4), []int64{6}) {
		t.Errorf("rejoined = %+v", cv)
	}

	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	path := "/api/v1/convs/" + strconv.FormatInt(g, 10) + "/members"
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", path, `{"user_ids":[]}`, http.StatusBadRequest},
		{"POST", path, `{"user_ids":[3]}`, http.StatusOK},
		{"DELETE", path + "/x", "", http.StatusBadRequest},
		{"DELETE", path + "/3", "", http.StatusNoContent},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-User", "1")
		router.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// 部门群不能手动加人、移人；不是群聊的回 invalid_request。
	e.exec(t, "UPDATE conversations SET dept_id = 88 WHERE id = ?", g)
	_, err = add(1, 3)
	wantCode(t, err, protocol.CodeForbidden)
	wantCode(t, rm(1, 2), protocol.CodeForbidden)
	d, _, err := e.svc.Direct(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.AddMembers(ctx, 1, d.ID, protocol.ConvAddMembersRequest{UserIDs: []int64{3}})
	wantCode(t, err, protocol.CodeInvalidRequest)
}

// 离开以后，会话对象里还是离开时的群名，群后来的改名、换群主、人数、禁言和公告都看不到；重新加入以后又看得到。
func TestConvAfterLeave(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2, 3, 5)
	name := func(uid int64, s string) {
		t.Helper()
		if _, err := e.svc.UpdateGroup(ctx, uid, g, protocol.ConvUpdateRequest{Name: &s}); err != nil {
			t.Fatal(err)
		}
	}
	// see 是 uid 从两个接口看到的，两个应当一样。
	see := func(uid int64) string {
		t.Helper()
		show := func(c protocol.Conv) string {
			return fmt.Sprint(c.Name, " ", c.Status, " 群主", c.OwnerID, " ", c.MemberCount, "人 ", c.MuteAll, " ", c.Notice != nil, " ", c.ReadonlyReason)
		}
		one, err := e.svc.Conv(ctx, uid, g)
		if err != nil {
			t.Fatal(err)
		}
		all, err := e.svc.SyncConvs(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(all.Items, func(c protocol.Conv) bool { return c.ID == g })
		if got := show(*one); i < 0 || show(all.Items[i]) != got {
			t.Errorf("%d 号两个接口不一样：%s，%+v", uid, got, all.Items)
		}
		return show(*one)
	}
	name(1, "旧名字")
	if _, err := e.send(1, g, 77, "text", `{"text":"大家好"}`); err != nil {
		t.Fatal(err)
	}
	hello := testID(77)
	if err := e.svc.RemoveMember(ctx, 1, g, 3); err != nil {
		t.Fatal(err)
	}
	name(1, "第二个名字")
	if err := e.svc.Leave(ctx, 5, g); err != nil {
		t.Fatal(err)
	}
	mute, notice := true, "新公告"
	if _, err := e.svc.UpdateGroup(ctx, 1, g, protocol.ConvUpdateRequest{MuteAll: &mute, Notice: &notice}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.TransferOwner(ctx, 1, g, protocol.ConvTransferOwnerRequest{UserID: 2}); err != nil {
		t.Fatal(err)
	}
	name(2, "第三个名字")
	for uid, want := range map[int64]string{
		2: "第三个名字 active 群主2 2人 true true ",
		3: "旧名字 removed 群主0 0人 false false removed",
		5: "第二个名字 left 群主0 0人 false false left",
	} {
		if got := see(uid); got != want {
			t.Errorf("%d 号看到 %q，应为 %q", uid, got, want)
		}
	}
	// 转发离开的群里的消息，聊天记录的标题也是离开时的群名。
	self, _, err := e.svc.SelfConv(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Forward(ctx, 3, g, protocol.ConvForwardRequest{ID: NewMsgID(t0).String(), MsgIDs: []string{hello.String()}, Mode: "merged", TargetConvIDs: []int64{self.ID}}); err != nil {
		t.Fatal(err)
	}
	if got := e.push.pushes[len(e.push.pushes)-1].msg; !strings.Contains(string(got.Content), `"title":"旧名字的聊天记录"`) {
		t.Errorf("转发的聊天记录 = %s", got.Content)
	}
	if _, err := e.svc.AddMembers(ctx, 2, g, protocol.ConvAddMembersRequest{UserIDs: []int64{3}}); err != nil {
		t.Fatal(err)
	}
	if got := see(3); got != "第三个名字 active 群主2 3人 true true conv_muted" {
		t.Errorf("重新加入以后 = %q", got)
	}
	name(2, "第四个名字")
	if err := e.svc.Dissolve(ctx, 2, g); err != nil {
		t.Fatal(err)
	}
	if got := see(3); got != "第四个名字 dissolved 群主0 0人 false false dissolved" {
		t.Errorf("解散以后 = %q", got)
	}
	// 加这一列以前离开的没有记下群名，仍用现在的。
	e.exec(t, "UPDATE conversation_members SET left_name = NULL WHERE conv_id = ? AND user_id = 5", g)
	if got := see(5); got != "第四个名字 left 群主0 0人 false false left" {
		t.Errorf("没有记下群名的 = %q", got)
	}
}
