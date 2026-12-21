package im

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// events 返回推送里的 system 事件和它们的序号。
func events(t *testing.T, ps []pushRec) ([]protocol.SystemContent, []int64) {
	t.Helper()
	var evs []protocol.SystemContent
	var seqs []int64
	for _, p := range ps {
		var c protocol.SystemContent
		if p.t != protocol.FrameMsgPush || p.msg.Kind != protocol.MsgKindSystem || json.Unmarshal(p.msg.Content, &c) != nil {
			t.Fatalf("push = %+v", p)
		}
		evs, seqs = append(evs, c), append(seqs, p.msg.Seq)
	}
	return evs, seqs
}

func TestUpdateGroupAndMembers(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2, 3)
	e.exec(t, "UPDATE conversation_members SET role = 'admin' WHERE conv_id = ? AND user_id = 3", g)
	e.dir.disabled[2] = true
	str := func(s string) *string { return &s }
	yes, no := true, false
	update := func(uid int64, req protocol.ConvUpdateRequest) (*protocol.Conv, error) {
		return e.svc.UpdateGroup(ctx, uid, g, req)
	}

	_, err := update(2, protocol.ConvUpdateRequest{Name: str("新名")})
	wantCode(t, err, protocol.CodeForbidden)
	for _, req := range []protocol.ConvUpdateRequest{{}, {Name: str("  ")}, {Name: str(strings.Repeat("字", 31))},
		{Notice: str(strings.Repeat("字", 1001))}} {
		_, err = update(1, req)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}
	_, err = update(9, protocol.ConvUpdateRequest{MuteAll: &yes})
	wantCode(t, err, protocol.CodeNotFound)

	// 群管理员一次改三项：按群名、群公告、全员禁言的顺序生成事件，推给在群里的成员。
	e.push.pushes = nil
	c, err := update(3, protocol.ConvUpdateRequest{Name: str(" 新群名 "), Notice: str("明天开会"), MuteAll: &yes})
	if err != nil || c.Name != "新群名" || !c.MuteAll || c.MaxSeq != 3 || c.Notice == nil || c.Notice.Text != "明天开会" ||
		c.Notice.UpdatedBy != (protocol.UserRef{ID: 3, DisplayName: "用户3"}) || c.ReadonlyReason != "" {
		t.Fatalf("update = %+v %v", c, err)
	}
	evs, seqs := events(t, e.push.pushes)
	if len(evs) != 3 || !slices.Equal(seqs, []int64{1, 2, 3}) || !slices.Equal(e.push.pushes[0].users, []int64{1, 2, 3}) ||
		evs[0].Event != protocol.SysEventGroupRenamed || evs[0].Name != "新群名" || evs[0].ActorID != 3 ||
		evs[1].Event != protocol.SysEventGroupNotice || evs[1].Text != "明天开会" ||
		evs[2].Event != protocol.SysEventGroupMuteAll || !evs[2].MuteAll {
		t.Errorf("events = %+v %v", evs, seqs)
	}
	// 全员禁言后普通成员不能发言，群管理员照常。
	if cv, _ := e.svc.Conv(ctx, 2, g); cv.ReadonlyReason != protocol.ConvReadonlyMuted || cv.Notice == nil {
		t.Errorf("member view = %+v", cv)
	}
	_, err = e.send(2, g, 1, "text", `{"text":"禁言了"}`)
	wantCode(t, err, protocol.ConvReadonlyMuted)
	if _, err := e.send(3, g, 2, "text", `{"text":"管理员照常"}`); err != nil {
		t.Fatal(err)
	}

	// 值没变不生成事件；清空公告、关闭全员禁言。
	e.push.pushes = nil
	if c, err := update(1, protocol.ConvUpdateRequest{Name: str("新群名"), MuteAll: &yes}); err != nil || c.MaxSeq != 4 || len(e.push.pushes) != 0 {
		t.Errorf("unchanged = %+v %v", c, err)
	}
	c, err = update(1, protocol.ConvUpdateRequest{Notice: str(""), MuteAll: &no})
	if evs, _ := events(t, e.push.pushes); err != nil || c.Notice != nil || c.MuteAll || len(evs) != 2 || evs[1].MuteAll {
		t.Errorf("clear = %+v %+v %v", c, evs, err)
	}

	// 成员列表：群主、群管理员、普通成员；停用的带 disabled。
	m, err := e.svc.Members(ctx, 2, g)
	if err != nil || !slices.Equal(m.Items, []protocol.ConvMember{
		{User: protocol.UserRef{ID: 1, DisplayName: "用户1"}, Role: protocol.ConvRoleOwner},
		{User: protocol.UserRef{ID: 3, DisplayName: "用户3"}, Role: protocol.ConvRoleAdmin},
		{User: protocol.UserRef{ID: 2, DisplayName: "用户2"}, Role: protocol.ConvRoleMember, Disabled: true}}) {
		t.Errorf("members = %+v %v", m, err)
	}

	// 不是群聊；部门群不能改群名，公告照常；已退出的人不能改、不能看成员。
	d, _, err := e.svc.Direct(ctx, 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.UpdateGroup(ctx, 1, d.ID, protocol.ConvUpdateRequest{MuteAll: &yes})
	wantCode(t, err, protocol.CodeInvalidRequest)
	e.exec(t, "UPDATE conversations SET dept_id = 77 WHERE id = ?", g)
	_, err = update(3, protocol.ConvUpdateRequest{Name: str("部门新名")})
	wantCode(t, err, protocol.CodeForbidden)
	if _, err := update(3, protocol.ConvUpdateRequest{Notice: str("部门公告")}); err != nil {
		t.Error(err)
	}
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 7 WHERE conv_id = ? AND user_id = 3", g)
	_, err = update(3, protocol.ConvUpdateRequest{Notice: str("走了")})
	wantCode(t, err, protocol.CodeNotMember)
	_, err = e.svc.Members(ctx, 3, g)
	wantCode(t, err, protocol.CodeNotMember)
	if cv, _ := e.svc.Conv(ctx, 3, g); cv.Notice != nil {
		t.Errorf("离开后不再看到公告：%+v", cv.Notice)
	}

	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	path := "/api/v1/convs/" + strconv.FormatInt(g, 10)
	for _, tc := range []struct {
		method, path, user, body string
		code                     int
	}{
		{"PATCH", path, "1", `{"mute_all":true}`, http.StatusOK},
		{"PATCH", path, "2", `{"mute_all":false}`, http.StatusForbidden},
		{"PATCH", path, "1", `{"name":1}`, http.StatusBadRequest},
		{"GET", path + "/members", "1", "", http.StatusOK},
		{"GET", path + "/members", "9", "", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-User", tc.user)
		router.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Errorf("%s %s as %s = %d %s", tc.method, tc.path, tc.user, w.Code, w.Body.String())
		}
	}
}
