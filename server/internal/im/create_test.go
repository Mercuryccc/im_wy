package im

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func TestNewMsgID(t *testing.T) {
	a, b := NewMsgID(t0), NewMsgID(t0)
	if a == b {
		t.Fatal("两次生成的 ID 相同")
	}
	for _, id := range []MsgID{a, b} {
		if got, ok := ParseMsgID(id.String()); !ok || got != id {
			t.Errorf("%s 不是 UUIDv7", id)
		}
	}
	if ms := int64(binary.BigEndian.Uint64(a[:8]) >> 16); ms != t0.UnixMilli() { //nolint:gosec // 48 位，不会溢出
		t.Errorf("时间部分 = %d", ms)
	}
	if directKey(12, 5) != "5:12" || directKey(5, 5) != "5:5" {
		t.Error("directKey")
	}
}

func TestDirect(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	e.svc.now = time.Now
	c, created, err := e.svc.Direct(ctx, 1, 2)
	if err != nil || !created || c.Type != protocol.ConvTypeDirect || c.PeerUser.ID != 2 || c.MaxSeq != 0 || c.MemberCount != 2 {
		t.Fatalf("direct = %+v %v %v", c, created, err)
	}
	if len(e.push.pushes) != 0 {
		t.Error("新建的单聊不推送")
	}
	// 对方发起时拿到同一个会话，200。
	if again, created, err := e.svc.Direct(ctx, 2, 1); err != nil || created || again.ID != c.ID || again.PeerUser.ID != 1 {
		t.Errorf("again = %+v %v %v", again, created, err)
	}
	if r, _ := e.svc.SyncConvs(ctx, 1); len(r.Items) != 0 {
		t.Error("没有消息的单聊不出现在会话列表里")
	}
	// 已有的单聊不再判断对方状态：对方停用后照样返回，readonly_reason 说明原因。
	e.dir.disabled[2] = true
	if again, created, err := e.svc.Direct(ctx, 1, 2); err != nil || created || again.ReadonlyReason != protocol.ConvReadonlyPeerDisabled {
		t.Errorf("停用后 = %+v %v %v", again, created, err)
	}
	e.dir.disabled[2] = false
	for _, tc := range []struct {
		peer int64
		code string
	}{{0, protocol.CodeInvalidRequest}, {1, protocol.CodeInvalidRequest}, {404, protocol.CodeNotFound}, {3, protocol.CodeNotFound}, {4, protocol.CodeNotFound}} {
		e.dir.disabled[3] = true
		e.dir.hidden[[2]int64{1, 4}] = true
		_, _, err := e.svc.Direct(ctx, 1, tc.peer)
		wantCode(t, err, tc.code)
	}

	// SharesConv：对方在单聊里发过消息才算；同群算，离开了不算。
	if ok, err := e.svc.store.SharesConv(ctx, 1, 2); err != nil || ok {
		t.Errorf("没发过消息 = %v %v", ok, err)
	}
	if _, err := e.send(2, c.ID, 1, "text", `{"text":"你好"}`); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.svc.store.SharesConv(ctx, 1, 2); !ok {
		t.Error("2 给 1 发过消息，1 看 2 应算同在会话里")
	}
	if ok, _ := e.svc.store.SharesConv(ctx, 2, 1); ok {
		t.Error("1 没给 2 发过消息")
	}
	g := newGroup(t, e.svc.store, 5, 6)
	if ok, _ := e.svc.store.SharesConv(ctx, 6, 5); !ok {
		t.Error("同群")
	}
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 0 WHERE conv_id = ? AND user_id = 6", g)
	if ok, _ := e.svc.store.SharesConv(ctx, 5, 6); ok {
		t.Error("退了群不算")
	}
	e.exec(t, "UPDATE conversations SET dept_id = 9 WHERE id = ?", g)
	if m, err := e.svc.store.DeptGroups(ctx, 5); err != nil || m[9] != g || len(m) != 1 {
		t.Errorf("DeptGroups = %v %v", m, err)
	}
}

func TestCreateGroup(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	c, err := e.svc.CreateGroup(ctx, 1, protocol.ConvCreateGroupRequest{UserIDs: []int64{3, 1, 2, 3, 4}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "用户1、用户3、用户2" || c.OwnerID != 1 || c.Role != protocol.ConvRoleOwner || c.MemberCount != 4 || c.MaxSeq != 1 ||
		c.Unread != 0 || c.LastMsg == nil || c.LastMsg.Kind != protocol.MsgKindSystem {
		t.Fatalf("group = %+v", c)
	}
	var sys protocol.SystemContent
	_ = json.Unmarshal(c.LastMsg.Content, &sys)
	if sys.Event != protocol.SysEventGroupCreated || sys.ActorID != 1 || !slices.Equal(sys.UserIDs, []int64{3, 2, 4}) {
		t.Errorf("system = %+v", sys)
	}
	if p := e.push.pushes[0]; !slices.Equal(p.users, []int64{1, 3, 2, 4}) || p.except != nil || p.msg.Seq != 1 {
		t.Errorf("push = %+v", p)
	}
	if m, _ := e.svc.store.Member(ctx, c.ID, 3); m.Role != protocol.ConvRoleMember || m.JoinedSeq != 0 {
		t.Errorf("member = %+v", m)
	}
	// 群名：去掉首尾空白；最多 30 字。
	if c, err := e.svc.CreateGroup(ctx, 1, protocol.ConvCreateGroupRequest{Name: "  评审  ", UserIDs: []int64{2}}); err != nil || c.Name != "评审" {
		t.Errorf("name = %+v %v", c, err)
	}

	e.dir.disabled[7] = true
	e.dir.hidden[[2]int64{1, 8}] = true
	_, err = e.svc.CreateGroup(ctx, 1, protocol.ConvCreateGroupRequest{UserIDs: []int64{8, 2, 404, 7}})
	wantCode(t, err, protocol.CodeNotFound)
	if ae := (*Error)(nil); errors.As(err, &ae) && !slices.Equal(ae.Body.Details["user_ids"].([]int64), []int64{8, 404, 7}) {
		t.Errorf("details = %v", ae.Body.Details)
	}
	for _, req := range []protocol.ConvCreateGroupRequest{{UserIDs: []int64{1}}, {Name: strings.Repeat("群", 31), UserIDs: []int64{2}}} {
		_, err := e.svc.CreateGroup(ctx, 1, req)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}
	e.set(t, func(v *protocol.AdminMessageSettings) { v.GroupMaxMembers = 3 })
	_, err = e.svc.CreateGroup(ctx, 1, protocol.ConvCreateGroupRequest{UserIDs: []int64{2, 3, 4}})
	wantCode(t, err, protocol.CodeConvGroupFull)
	deny := &denyLimiter{}
	e.svc.limiter = deny
	_, err = e.svc.CreateGroup(ctx, 1, protocol.ConvCreateGroupRequest{UserIDs: []int64{1}})
	wantCode(t, err, protocol.CodeInvalidRequest)
	if _, err = e.svc.CreateGroup(ctx, 1, protocol.ConvCreateGroupRequest{UserIDs: []int64{2}}); deny.got != "conv.create 1 20 次 / 1m0s" {
		t.Errorf("限频 = %s", deny.got)
	}
	wantCode(t, err, protocol.CodeRateLimited)
}

func TestCreateHTTP(t *testing.T) {
	e := newSendEnv(t)
	router := gin.New()
	NewHandler(e.svc, func(c *gin.Context) { c.Set("uid", int64(1)) }, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{"/api/v1/convs/direct", `{"user_id":2}`, http.StatusCreated},
		{"/api/v1/convs/direct", `{"user_id":2}`, http.StatusOK},
		{"/api/v1/convs/direct", `{"user_id":`, http.StatusBadRequest},
		{"/api/v1/convs/groups", `{"user_ids":[2,3]}`, http.StatusCreated},
		{"/api/v1/convs/groups", `{"user_ids":[` + strings.Repeat("2,", 40000) + `3]}`, http.StatusRequestEntityTooLarge},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.code {
			t.Errorf("%s %.40s = %d %s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}
}
