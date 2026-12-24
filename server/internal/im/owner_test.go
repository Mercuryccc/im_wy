package im

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

func TestAdminsTransferLeaveDissolve(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2, 3, 4)
	e.dir.disabled[4] = true
	set := func(uid, target int64, on bool) error { return e.svc.SetAdmin(ctx, uid, g, target, on) }
	transferTo := func(uid, to int64) error {
		return e.svc.TransferOwner(ctx, uid, g, protocol.ConvTransferOwnerRequest{UserID: to})
	}
	lastEvent := func() protocol.SystemContent {
		evs, _ := events(t, e.push.pushes[len(e.push.pushes)-1:])
		return evs[0]
	}

	// 设、取消群管理员：只有群主能做，重复设不生成事件。
	for _, tc := range []struct {
		uid, target int64
		code        string
	}{{2, 3, protocol.CodeForbidden}, {1, 1, protocol.CodeInvalidRequest}, {1, 9, protocol.CodeInvalidRequest},
		{1, 4, protocol.CodeInvalidRequest}, {1, 0, protocol.CodeInvalidRequest}} {
		wantCode(t, set(tc.uid, tc.target, true), tc.code)
	}
	e.push.pushes = nil
	if err := set(1, 2, true); err != nil {
		t.Fatal(err)
	}
	if ev := lastEvent(); ev.Event != protocol.SysEventAdminsAdded || ev.ActorID != 1 || !slices.Equal(ev.UserIDs, []int64{2}) {
		t.Errorf("admins_added = %+v", ev)
	}
	if err := set(1, 2, true); err != nil || len(e.push.pushes) != 1 {
		t.Errorf("again = %v %d", err, len(e.push.pushes))
	}
	if err := set(1, 3, false); err != nil || len(e.push.pushes) != 1 { // 不是群管理员，什么也不做
		t.Errorf("unset member = %v", err)
	}

	// 转让群主：原群主成为普通成员，新群主原来是群管理员的不再算群管理员。
	wantCode(t, transferTo(2, 3), protocol.CodeForbidden)
	wantCode(t, transferTo(1, 1), protocol.CodeInvalidRequest)
	wantCode(t, transferTo(1, 4), protocol.CodeInvalidRequest) // 已停用
	if err := transferTo(1, 2); err != nil {
		t.Fatal(err)
	}
	if ev := lastEvent(); ev.Event != protocol.SysEventOwnerTransferred || ev.ActorID != 1 || !slices.Equal(ev.UserIDs, []int64{2}) {
		t.Errorf("owner_transferred = %+v", ev)
	}
	if c1, _ := e.svc.Conv(ctx, 1, g); c1.Role != protocol.ConvRoleMember || c1.OwnerID != 2 {
		t.Errorf("old owner = %+v", c1)
	}
	if c2, _ := e.svc.Conv(ctx, 2, g); c2.Role != protocol.ConvRoleOwner {
		t.Errorf("new owner = %+v", c2)
	}

	// 退群：群主要先转让；退群的人自己的终端也收到 member_left。
	wantCode(t, e.svc.Leave(ctx, 2, g), protocol.CodeConvOwnerMustTransfer)
	if err := e.svc.Leave(ctx, 3, g); err != nil {
		t.Fatal(err)
	}
	if ev, p := lastEvent(), e.push.pushes[len(e.push.pushes)-1]; ev.Event != protocol.SysEventMemberLeft || ev.ActorID != 3 ||
		!slices.Contains(p.users, 3) {
		t.Errorf("member_left = %+v %v", ev, p.users)
	}
	if c3, _ := e.svc.Conv(ctx, 3, g); c3.Status != protocol.ConvStatusLeft {
		t.Errorf("left = %+v", c3)
	}
	wantCode(t, e.svc.Leave(ctx, 3, g), protocol.CodeNotMember)

	// 解散：只有群主能做；全部成员变为 dissolved，能看历史，不能发言、改资料。
	wantCode(t, e.svc.Dissolve(ctx, 1, g), protocol.CodeForbidden)
	if err := e.svc.Dissolve(ctx, 2, g); err != nil {
		t.Fatal(err)
	}
	p := e.push.pushes[len(e.push.pushes)-1]
	if ev := lastEvent(); ev.Event != protocol.SysEventGroupDissolved || ev.ActorID != 2 || len(p.users) != 3 {
		t.Errorf("dissolved = %+v %v", ev, p.users)
	}
	c1, _ := e.svc.Conv(ctx, 1, g)
	if c1.Status != protocol.ConvStatusDissolved || c1.LeftSeq != p.msg.Seq || c1.ReadonlyReason != protocol.ConvStatusDissolved {
		t.Errorf("dissolved view = %+v", c1)
	}
	_, err := e.send(1, g, 1, "text", `{"text":"还能发吗"}`)
	wantCode(t, err, protocol.CodeNotMember)
	wantCode(t, e.svc.Dissolve(ctx, 2, g), protocol.CodeNotMember)
	if h, err := e.svc.History(ctx, 1, g, 0, 0); err != nil || len(h.Items) != int(p.msg.Seq) {
		t.Errorf("history = %v %v", h, err)
	}

	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	k := newGroup(t, e.svc.store, 5, 6, 7)
	path := "/api/v1/convs/" + strconv.FormatInt(k, 10)
	for _, tc := range []struct {
		method, path, user, body string
		code                     int
	}{
		{"PUT", path + "/admins/x", "5", "", http.StatusBadRequest},
		{"PUT", path + "/admins/6", "5", "", http.StatusNoContent},
		{"DELETE", path + "/admins/6", "5", "", http.StatusNoContent},
		{"POST", path + "/transfer-owner", "5", `{"user_id":6}`, http.StatusNoContent},
		{"POST", path + "/leave", "7", "", http.StatusNoContent},
		{"POST", path + "/dissolve", "5", "", http.StatusForbidden},
		{"POST", path + "/dissolve", "6", "", http.StatusNoContent},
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

func TestTransferOwnedGroups(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	a := newGroup(t, e.svc.store, 5, 6, 7, 8)
	b := newGroup(t, e.svc.store, 5, 9, 10)
	solo := newGroup(t, e.svc.store, 5, 7)
	e.exec(t, "UPDATE conversation_members SET role = 'admin' WHERE conv_id = ? AND user_id IN (7, 8)", a)
	e.dir.disabled[5] = true
	e.dir.disabled[7] = true
	e.push.pushes = nil
	out, left, err := e.svc.TransferOwnedGroups(ctx, 5)
	// a：群管理员 7 已停用，转给 8；b：没有群管理员，转给入群最早的普通成员 9；solo：没有可用的人，不转。
	if err != nil || !slices.Equal(out, []OwnerTransfer{{ConvID: a, NewOwner: 8}, {ConvID: b, NewOwner: 9}}) || !slices.Equal(left, []int64{solo}) {
		t.Fatalf("out = %+v %v %v", out, left, err)
	}
	evs, _ := events(t, e.push.pushes)
	if len(evs) != 2 || evs[0].Event != protocol.SysEventOwnerTransferred || evs[0].ActorID != 0 || !slices.Equal(evs[0].UserIDs, []int64{8}) {
		t.Errorf("events = %+v", evs)
	}
	m, _ := e.svc.Members(ctx, 6, a)
	if m.Items[0].User.ID != 8 || m.Items[0].Role != protocol.ConvRoleOwner || m.Items[1].User.ID != 7 {
		t.Errorf("members = %+v", m.Items)
	}
	if c, _ := e.svc.Conv(ctx, 5, solo); c.Role != protocol.ConvRoleOwner {
		t.Errorf("solo = %+v", c)
	}
	if out, left, err := e.svc.TransferOwnedGroups(ctx, 5); err != nil || len(out) != 0 || len(left) != 1 { // 只剩 solo，仍然没人可转
		t.Errorf("again = %+v %v", out, err)
	}
}

// 只有一条数据库连接也能转完：转让的事务里不再要第二条。组织数据用真的，它从数据库读。
func TestTransferOneConnection(t *testing.T) {
	e := newSendEnv(t)
	for id := 5; id <= 7; id++ {
		e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at) VALUES (?, ?, 'a', 'x', IF(? = 5, 'disabled', 'active'), 'manual', NOW(), NOW())", id, fmt.Sprintf("T%d", id), id)
	}
	g := newGroup(t, e.svc.store, 5, 6, 7)
	svc := New(Config{Store: e.svc.store, Directory: OrgDirectory{Org: org.New(org.Config{Store: org.NewMySQLStore(e.conn)})}, Pusher: e.push, Settings: settings.New(e.conn)})
	e.conn.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if out, left, err := svc.TransferOwnedGroups(ctx, 5); err != nil || !slices.Equal(out, []OwnerTransfer{{ConvID: g, NewOwner: 6}}) || len(left) != 0 {
		t.Errorf("转让 = %+v %v %v", out, left, err)
	}
}

// 读出他的群以后、锁住群以前，群主已经被别的请求转走：不算转让，也不算没有转让。
func TestTransferOwnedGroupsRace(t *testing.T) {
	e := newSendEnv(t)
	g := newGroup(t, e.svc.store, 5, 6, 7)
	e.dir.disabled[5] = true
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("UPDATE conversations SET owner_id = 6 WHERE id = ?", g); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE conversation_members SET role = IF(user_id = 6, 'owner', 'member') WHERE conv_id = ?", g); err != nil {
		t.Fatal(err)
	}
	type result struct {
		done []OwnerTransfer
		left []int64
		err  error
	}
	res := make(chan result, 1)
	go func() {
		done, left, err := e.svc.TransferOwnedGroups(context.Background(), 5)
		res <- result{done, left, err}
	}()
	select {
	case r := <-res:
		t.Fatalf("没有等群的锁：%+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if r := <-res; r.err != nil || len(r.done) != 0 || len(r.left) != 0 {
		t.Errorf("已经转走的群 = %+v", r)
	}
}

// 转让群主时对方正好被停用：转让要等停用的事务结束，然后被拒绝，不会留下停用的群主。通讯录的缓存还没更新也一样。
func TestTransferOwnerWhileDisabling(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	for _, id := range []int{5, 6, 7} {
		e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at) VALUES (?, ?, ?, 'x', 'active', 'manual', ?, ?)",
			id, id, id, t0, t0)
	}
	g := newGroup(t, e.svc.store, 5, 6, 7)
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("UPDATE users SET status = 'disabled' WHERE id = 6"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.svc.TransferOwner(ctx, 5, g, protocol.ConvTransferOwnerRequest{UserID: 6}) }()
	select {
	case err := <-done:
		t.Fatalf("没有等停用结束：%v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	wantCode(t, <-done, protocol.CodeInvalidRequest)
	e.dir.disabled[5] = true
	if out, _, err := e.svc.TransferOwnedGroups(ctx, 5); err != nil || !slices.Equal(out, []OwnerTransfer{{ConvID: g, NewOwner: 7}}) { // 跳过 6
		t.Errorf("自动转让 = %+v %v", out, err)
	}
}
