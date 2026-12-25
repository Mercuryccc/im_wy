package im

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func listed(t *testing.T, e *sendEnv, uid int64) []int64 {
	t.Helper()
	r, err := e.svc.SyncConvs(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, c := range r.Items {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestSettings(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2)
	for i := 1; i <= 2; i++ {
		if _, err := e.send(2, g, i, "text", `{"text":"hi"}`); err != nil {
			t.Fatal(err)
		}
	}
	e.push.pushes = nil
	yes, no := true, false
	set := func(uid int64, req protocol.ConvSettingsRequest) *protocol.ConvSettings {
		t.Helper()
		r, err := e.svc.SetSettings(ctx, uid, g, req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// 从列表移除：hidden_seq 记为当前最大序号，推给本人的全部终端；有新消息后重新出现。
	if r := set(1, protocol.ConvSettingsRequest{Hidden: &yes}); *r != (protocol.ConvSettings{HiddenSeq: 2}) {
		t.Errorf("hide = %+v", r)
	}
	if p := e.push.pushes; len(p) != 1 || !slices.Equal(p[0].users, []int64{1}) || p[0].except != nil ||
		p[0].d != (protocol.ConvSettingsEvent{Kind: protocol.EventConvSettings, ConvID: g, HiddenSeq: 2}) {
		t.Errorf("push = %+v", p)
	}
	if slices.Contains(listed(t, e, 1), g) {
		t.Error("移除后还在列表里")
	}
	if r := set(1, protocol.ConvSettingsRequest{Pinned: &yes}); *r != (protocol.ConvSettings{Pinned: true, HiddenSeq: 2}) {
		t.Errorf("pin = %+v", r) // 只改出现的字段
	}
	if _, err := e.send(2, g, 3, "text", `{"text":"又来了"}`); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(listed(t, e, 1), g) {
		t.Error("有新消息后没有重新出现")
	}
	if r := set(1, protocol.ConvSettingsRequest{Hidden: &no, Muted: &yes, Pinned: &no}); *r != (protocol.ConvSettings{Muted: true}) {
		t.Errorf("unhide = %+v", r)
	}
	_, err := e.svc.SetSettings(ctx, 1, g, protocol.ConvSettingsRequest{})
	wantCode(t, err, protocol.CodeInvalidRequest)
	_, err = e.svc.SetSettings(ctx, 9, g, protocol.ConvSettingsRequest{Muted: &yes})
	wantCode(t, err, protocol.CodeNotFound)
	// 已退出的群也能移除，hidden_seq 是 left_seq。
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 2 WHERE conv_id = ? AND user_id = 2", g)
	if r := set(2, protocol.ConvSettingsRequest{Hidden: &yes}); r.HiddenSeq != 2 {
		t.Errorf("left hide = %+v", r)
	}
	if slices.Contains(listed(t, e, 2), g) {
		t.Error("已退出的群移除后还在列表里")
	}
}

func TestSelfConvAndCommonGroups(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	c, created, err := e.svc.SelfConv(ctx, 1)
	if err != nil || !created || c.Type != protocol.ConvTypeSelf || c.MemberCount != 1 || c.MaxSeq != 0 {
		t.Fatalf("self = %+v %v %v", c, created, err)
	}
	if slices.Contains(listed(t, e, 1), c.ID) {
		t.Error("没有消息的文件传输助手不在列表里")
	}
	if again, created, err := e.svc.SelfConv(ctx, 1); err != nil || created || again.ID != c.ID {
		t.Errorf("again = %+v %v %v", again, created, err)
	}
	if other, _, _ := e.svc.SelfConv(ctx, 2); other == nil || other.ID == c.ID {
		t.Errorf("每人一个：%+v", other)
	}
	e.push.pushes = nil
	if _, err := e.send(1, c.ID, 1, "text", `{"text":"传到手机"}`); err != nil {
		t.Fatal(err)
	}
	if p := e.push.pushes; len(p) != 1 || !slices.Equal(p[0].users, []int64{1}) {
		t.Errorf("push = %+v", p)
	}
	if got, _ := e.svc.Conv(ctx, 1, c.ID); got.Unread != 0 || !slices.Contains(listed(t, e, 1), c.ID) {
		t.Errorf("self after send = %+v", got)
	}

	a := newGroup(t, e.svc.store, 1, 2)
	b := newGroup(t, e.svc.store, 3, 1, 2)
	left := newGroup(t, e.svc.store, 1, 2)
	newGroup(t, e.svc.store, 1, 3)
	e.exec(t, "UPDATE conversations SET name = 'B group' WHERE id = ?", a)
	e.exec(t, "UPDATE conversations SET name = 'A group' WHERE id = ?", b)
	e.exec(t, "UPDATE conversation_members SET status = 'left' WHERE conv_id = ? AND user_id = 2", left)
	if _, _, err := e.svc.Direct(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	r, err := e.svc.CommonGroups(ctx, 1, 2)
	if err != nil || !slices.Equal(r.Items, []protocol.ConvBrief{{ID: b, Name: "A group", MemberCount: 3}, {ID: a, Name: "B group", MemberCount: 2}}) {
		t.Errorf("common = %+v %v", r, err)
	}
	// 传本人的 ID 是本人在的全部群，从列表移除的也在，退出的不在。
	if _, err := e.send(1, a, 2, "text", `{"text":"hi"}`); err != nil {
		t.Fatal(err)
	}
	hide := true
	if _, err := e.svc.SetSettings(ctx, 2, a, protocol.ConvSettingsRequest{Hidden: &hide}); err != nil || slices.Contains(listed(t, e, 2), a) {
		t.Fatalf("从列表移除 = %v", err)
	}
	if mine, err := e.svc.CommonGroups(ctx, 2, 2); err != nil || !slices.Equal(mine.Items, r.Items) {
		t.Errorf("本人的群 = %+v %v", mine, err)
	}
	if r, err := e.svc.CommonGroups(ctx, 1, 404); err != nil || r.Items == nil || len(r.Items) != 0 {
		t.Errorf("none = %#v %v", r, err)
	}

	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	settings := "/api/v1/convs/" + strconv.FormatInt(a, 10) + "/settings"
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "/api/v1/convs/self", "", http.StatusOK},
		{"GET", "/api/v1/convs/common-groups?user_id=2", "", http.StatusOK},
		{"GET", "/api/v1/convs/common-groups", "", http.StatusBadRequest},
		{"GET", "/api/v1/convs/common-groups?user_id=x", "", http.StatusBadRequest},
		{"PATCH", settings, `{"pinned":true}`, http.StatusOK},
		{"PATCH", settings, `{}`, http.StatusBadRequest},
		{"PATCH", settings, `[`, http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-User", "1")
		router.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Errorf("%s %s %s = %d %s", tc.method, tc.path, tc.body, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/convs/self", nil)
	req.Header.Set("X-User", "5")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Errorf("first self = %d", w.Code)
	}
}
