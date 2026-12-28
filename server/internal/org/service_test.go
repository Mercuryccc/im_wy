package org

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// fakeConvs：同在会话里的人和部门群都由测试指定。
type fakeConvs struct {
	shared map[[2]int64]bool
	groups map[int64]map[int64]int64
}

func (f fakeConvs) SharesConv(_ context.Context, a, b int64) (bool, error) {
	return f.shared[[2]int64{a, b}] || f.shared[[2]int64{b, a}], nil
}

func (f fakeConvs) DeptGroups(_ context.Context, userID int64) (map[int64]int64, error) {
	return f.groups[userID], nil
}

type fakeSettings struct{ scopes FieldScopes }

func (f *fakeSettings) FieldScopes(context.Context) (FieldScopes, error) { return f.scopes, nil }

type countNotifier struct{ n int }

func (c *countNotifier) OrgChanged(context.Context) { c.n++ }

type env struct {
	store    *fakeStore
	settings *fakeSettings
	notifier *countNotifier
	presence *fakePresences
	svc      *Service
	now      time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{store: &fakeStore{data: testData()}, settings: &fakeSettings{}, notifier: &countNotifier{},
		presence: newFakePresences(), now: time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)}
	e.svc = New(Config{
		Store: e.store, Settings: e.settings, Notifier: e.notifier,
		Presences: e.presence, Online: func(d string) bool { return d == "d1" },
		Convs: fakeConvs{
			shared: map[[2]int64]bool{{21, 50}: true},
			groups: map[int64]map[int64]int64{21: {1: 3001, 3: 3003, 32: 3032}},
		},
		Now: func() time.Time { return e.now },
	})
	return e
}

func ids[T any](items []T, id func(T) int64) []int64 {
	out := []int64{}
	for _, it := range items {
		out = append(out, id(it))
	}
	return out
}

func contactID(c protocol.OrgContact) int64 { return c.ID }
func deptID(d protocol.OrgDept) int64       { return d.ID }

func TestSyncFullAndUnchanged(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r, err := e.svc.Sync(ctx, 21, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != protocol.OrgSyncModeFull || !strings.HasPrefix(r.Version, "o_10_3_") ||
		!slices.Equal(ids(r.Depts, deptID), []int64{1, 2, 3, 31, 32, 4, 5}) ||
		!slices.Equal(ids(r.Users, contactID), []int64{10, 11, 20, 21, 22, 30, 40, 41}) ||
		r.RemovedDeptIDs == nil || r.RemovedUserIDs == nil {
		t.Fatalf("全量 = %+v", r)
	}
	// 部门群只给 viewer 是成员的部门。
	for _, d := range r.Depts {
		want := map[int64]int64{1: 3001, 3: 3003, 32: 3032}[d.ID]
		if d.GroupConvID != want || d.MemberCount != 0 {
			t.Errorf("部门 %d 的 group_conv_id = %d、member_count = %d", d.ID, d.GroupConvID, d.MemberCount)
		}
	}
	// 没有变化：增量、列表为空、版本不变。
	r2, err := e.svc.Sync(ctx, 21, r.Version)
	if err != nil || r2.Mode != protocol.OrgSyncModeDelta || r2.Version != r.Version || len(r2.Users)+len(r2.Depts) != 0 {
		t.Fatalf("没有变化 = %+v, %v", r2, err)
	}
	// 认不出的、别人的、太旧的版本都给全量。
	for name, since := range map[string]string{
		"格式不对":   "o_1_2",
		"乱写":     "hello",
		"未来的序号":  strings.Replace(r.Version, "o_10_", "o_99_", 1),
		"别人的摘要":  must(e.svc.Sync(ctx, 30, "")).Version,
		"超过 7 天": "",
	} {
		if name == "超过 7 天" {
			e.now = e.now.Add(syncFullAfter + time.Minute)
			since = r.Version
		}
		got, err := e.svc.Sync(ctx, 21, since)
		if err != nil || got.Mode != protocol.OrgSyncModeFull {
			t.Errorf("%s：mode = %v, %v", name, got.Mode, err)
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestSyncDelta(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	v21 := must(e.svc.Sync(ctx, 21, "")).Version
	v30 := must(e.svc.Sync(ctx, 30, "")).Version

	// 刘洋改签名：增量里只有刘洋，并推送 org_changed。
	sig := "新签名"
	me, err := e.svc.UpdateMe(ctx, 22, protocol.OrgUpdateMeRequest{Signature: &sig})
	if err != nil || me.Signature != sig || e.notifier.n != 1 {
		t.Fatalf("UpdateMe = %+v, %v, 推送 %d 次", me, err, e.notifier.n)
	}
	r, err := e.svc.Sync(ctx, 21, v21)
	if err != nil || r.Mode != protocol.OrgSyncModeDelta || !slices.Equal(ids(r.Users, contactID), []int64{22}) ||
		r.Users[0].Signature != sig || len(r.Depts) != 0 || r.Version == v21 || !strings.HasPrefix(r.Version, "o_11_3_") {
		t.Fatalf("增量 = %+v, %v", r, err)
	}
	if again := must(e.svc.Sync(ctx, 21, r.Version)); len(again.Users) != 0 || again.Version != r.Version {
		t.Errorf("再同步 = %+v", again)
	}

	// 刘洋调到纪检组（写入方给人员和涉及的部门及上级记新号）：财务部的钱财务看不到他了，网络组也空了。
	e.store.change(func(d *Data) {
		d.State.Seq = 12
		for i := range d.Users {
			if d.Users[i].ID == 22 {
				d.Users[i].Depts = []Membership{{DeptID: 5, Primary: true, Sort: 3}}
				d.Users[i].Seq = 12
			}
		}
		for i := range d.Depts {
			if slices.Contains([]int64{1, 3, 31, 4, 5}, d.Depts[i].ID) {
				d.Depts[i].Seq = 12
			}
		}
	})
	r, err = e.svc.Sync(ctx, 30, v30)
	if err != nil || r.Mode != protocol.OrgSyncModeDelta {
		t.Fatalf("钱财务的增量 = %+v, %v", r, err)
	}
	if !slices.Equal(r.RemovedUserIDs, []int64{22}) || !slices.Equal(ids(r.Depts, deptID), []int64{1, 3, 4}) ||
		!slices.Equal(r.RemovedDeptIDs, []int64{5, 31}) || len(r.Users) != 0 {
		t.Errorf("钱财务的增量 = %+v", r)
	}

	// 本人的所属部门变了：全量。
	v40 := must(e.svc.Sync(ctx, 40, "")).Version
	e.store.change(func(d *Data) {
		d.State.Seq = 13
		for i := range d.Users {
			if d.Users[i].ID == 40 {
				d.Users[i].Depts = append(d.Users[i].Depts, Membership{DeptID: 2, Sort: 9})
				d.Users[i].Seq = 13
			}
		}
	})
	if r := must(e.svc.Sync(ctx, 40, v40)); r.Mode != protocol.OrgSyncModeFull {
		t.Errorf("本人部门变了 mode = %s", r.Mode)
	}
	// 部门群是随后才调整好的，变更序号没变：也要全量，带上新的 group_conv_id。
	v40 = must(e.svc.Sync(ctx, 40, "")).Version
	e.svc.convs.(fakeConvs).groups[40] = map[int64]int64{2: 3002}
	if r := must(e.svc.Sync(ctx, 40, v40)); r.Mode != protocol.OrgSyncModeFull || !slices.ContainsFunc(r.Depts, func(d protocol.OrgDept) bool { return d.GroupConvID == 3002 }) {
		t.Errorf("部门群变了 = %+v", r)
	}
	// 可见性规则变了（全量序号）：全量。
	v21 = must(e.svc.Sync(ctx, 21, "")).Version
	e.store.change(func(d *Data) { d.State = State{Seq: 14, FullSeq: 14}; d.Rules = nil })
	if r := must(e.svc.Sync(ctx, 21, v21)); r.Mode != protocol.OrgSyncModeFull || !slices.Contains(ids(r.Users, contactID), 50) {
		t.Errorf("规则变了 = %+v", r)
	}
	// 字段可见范围变了：全量，且手机号不公开。
	v21 = must(e.svc.Sync(ctx, 21, "")).Version
	e.settings.scopes = FieldScopes{Default: map[string]string{protocol.OrgFieldPhone: ScopeNobody}}
	r = must(e.svc.Sync(ctx, 21, v21))
	if r.Mode != protocol.OrgSyncModeFull {
		t.Errorf("字段范围变了 mode = %s", r.Mode)
	}
	for _, c := range r.Users {
		if c.ID != 21 && !c.Disabled && (c.Phone != "" || !slices.Contains(c.Restricted, protocol.OrgFieldPhone)) {
			t.Errorf("手机号应不公开：%+v", c)
		}
	}
}

func TestDeptsAndMembers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r, err := e.svc.Depts(ctx, 21)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[int64]int{}
	for _, d := range r.Items {
		counts[d.ID] = d.MemberCount
	}
	want := map[int64]int{1: 7, 2: 2, 3: 3, 31: 1, 32: 1, 4: 2, 5: 1}
	if len(counts) != len(want) {
		t.Fatalf("部门 = %v", counts)
	}
	for id, n := range want {
		if counts[id] != n {
			t.Errorf("部门 %d 人数 = %d，应为 %d", id, counts[id], n)
		}
	}
	// 看不到的部门（隔离、空部门、已删除、不存在）：not_found。
	for _, id := range []int64{5, 6, 7, 99} {
		_, err := e.svc.DeptMembers(ctx, 30, id, protocol.OrgDeptMembersQuery{})
		var ae *Error
		if !errors.As(err, &ae) || ae.Body.Code != protocol.CodeNotFound {
			t.Errorf("钱财务看部门 %d 的成员 = %v", id, err)
		}
	}
	// 分页。
	p1, err := e.svc.DeptMembers(ctx, 21, 1, protocol.OrgDeptMembersQuery{Limit: 4})
	if err != nil || !slices.Equal(ids(p1.Items, contactID), []int64{10, 11, 20, 22}) || p1.NextCursor != "c4" {
		t.Fatalf("第一页 = %+v, %v", p1, err)
	}
	p2, err := e.svc.DeptMembers(ctx, 21, 1, protocol.OrgDeptMembersQuery{Limit: 4, Cursor: p1.NextCursor})
	if err != nil || !slices.Equal(ids(p2.Items, contactID), []int64{21, 30, 40}) || p2.NextCursor != "" {
		t.Fatalf("第二页 = %+v, %v", p2, err)
	}
	for _, q := range []protocol.OrgDeptMembersQuery{{Limit: 201}, {Limit: -1}, {Cursor: "x"}, {Cursor: "c-1"}} {
		_, err := e.svc.DeptMembers(ctx, 21, 1, q)
		var ae *Error
		if !errors.As(err, &ae) || ae.Body.Code != protocol.CodeInvalidRequest {
			t.Errorf("%+v = %v", q, err)
		}
	}
}

func TestUserAndMe(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if c, err := e.svc.User(ctx, 21, 10); err != nil || c.DisplayName != "张主任" || c.Limited {
		t.Errorf("看得到的人 = %+v, %v", c, err)
	}
	// 看不到但同在会话里：只给姓名。
	if c, err := e.svc.User(ctx, 21, 50); err != nil || !c.Limited || c.Username != "" || c.DisplayName != "赵磊" {
		t.Errorf("同在会话里的赵磊 = %+v, %v", c, err)
	}
	// 看不到、不同在会话里，或不存在：not_found。
	for _, pair := range [][2]int64{{30, 50}, {30, 40}, {21, 1}, {21, 404}} {
		_, err := e.svc.User(ctx, pair[0], pair[1])
		var ae *Error
		if !errors.As(err, &ae) || ae.Body.Code != protocol.CodeNotFound {
			t.Errorf("%d 看 %d = %v", pair[0], pair[1], err)
		}
	}
	// 发起单聊按通讯录可见性判断，与是否同群无关。
	if ok, _ := e.svc.CanSee(ctx, 21, 50); ok {
		t.Error("王强不能主动和赵磊单聊")
	}
	// 本人资料不受字段可见范围影响。
	e.settings.scopes = FieldScopes{Default: map[string]string{protocol.OrgFieldPhone: ScopeNobody}}
	me, err := e.svc.Me(ctx, 21)
	if err != nil || me.Phone != "13700000021" || me.Restricted != nil {
		t.Errorf("本人资料 = %+v, %v", me, err)
	}
}

func TestUpdateMeValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	str := func(s string) *string { return &s }
	for _, c := range []struct {
		req   protocol.OrgUpdateMeRequest
		field string
		code  string
	}{
		{protocol.OrgUpdateMeRequest{Signature: str(strings.Repeat("签", 31))}, "signature", "too_long"},
		{protocol.OrgUpdateMeRequest{Extension: str("12345678901234567")}, "extension", "too_long"},
		{protocol.OrgUpdateMeRequest{Extension: str("8021#")}, "extension", "invalid"},
	} {
		_, err := e.svc.UpdateMe(ctx, 21, c.req)
		var ae *Error
		if !errors.As(err, &ae) || ae.Body.Details["fields"].(map[string]string)[c.field] != c.code {
			t.Errorf("%+v = %v", c.req, err)
		}
	}
	// 30 字签名、带横线的分机、清空：可以；只改出现的字段。
	me, err := e.svc.UpdateMe(ctx, 21, protocol.OrgUpdateMeRequest{Signature: str(strings.Repeat("签", 30)), Extension: str("010-8021")})
	if err != nil || me.Extension != "010-8021" || me.Office != "三楼 306" {
		t.Fatalf("改资料 = %+v, %v", me, err)
	}
	me, err = e.svc.UpdateMe(ctx, 21, protocol.OrgUpdateMeRequest{Signature: str("")})
	if err != nil || me.Signature != "" || me.Extension != "010-8021" {
		t.Fatalf("清空签名 = %+v, %v", me, err)
	}
	// 什么都没给：不改、不推送。
	n := e.notifier.n
	if _, err := e.svc.UpdateMe(ctx, 21, protocol.OrgUpdateMeRequest{}); err != nil || e.notifier.n != n {
		t.Errorf("空请求 = %v，推送 %d 次", err, e.notifier.n-n)
	}
}

// ---- HTTP ----

func newHTTP(t *testing.T) (*env, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	e := newEnv(t)
	// 测试用的登录中间件：X-Test-User 头就是当前用户。
	login := func(c *gin.Context) {
		id, err := strconv.ParseInt(c.GetHeader("X-Test-User"), 10, 64)
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set("uid", id)
		c.Next()
	}
	r := gin.New()
	e.svc.avatars = &fakeAvatars{files: map[int64]fakeAvatar{}}
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.MustGet("uid").(int64) },
		func(c *gin.Context) string { return c.GetHeader("X-Test-Device") }).Register(r)
	return e, r
}

func do(r http.Handler, method, path, user, body string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestHTTP(t *testing.T) {
	_, r := newHTTP(t)
	if w := do(r, "GET", "/api/v1/org/me", "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("没登录 = %d", w.Code)
	}
	// 同步：带 gzip 时压缩。
	w := do(r, "GET", "/api/v1/org/contacts/sync", "21", "", "Accept-Encoding", "gzip, deflate")
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("同步 = %d %v", w.Code, w.Header())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(zr)
	var sr protocol.OrgSyncResponse
	if err := json.Unmarshal(raw, &sr); err != nil || sr.Mode != protocol.OrgSyncModeFull || len(sr.Users) != 8 {
		t.Fatalf("同步结果 = %s, %v", raw, err)
	}
	// 不带 gzip、gzip;q=0：不压缩。
	for _, ae := range []string{"", "gzip;q=0"} {
		w = do(r, "GET", "/api/v1/org/contacts/sync?since="+sr.Version, "21", "", "Accept-Encoding", ae)
		if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "" || !strings.Contains(w.Body.String(), `"mode":"delta"`) {
			t.Errorf("Accept-Encoding %q = %d %s", ae, w.Code, w.Body.String())
		}
	}
	for _, c := range []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"GET", "/api/v1/org/depts", "", 200, `"member_count":7`},
		{"GET", "/api/v1/org/depts/3/members?direct_only=true", "", 200, `"display_name":"李技术"`},
		{"GET", "/api/v1/org/depts/3/members?limit=abc", "", 400, `"invalid_request"`},
		{"GET", "/api/v1/org/depts/abc/members", "", 404, `"not_found"`},
		{"GET", "/api/v1/org/depts/6/members", "", 404, `"not_found"`},
		{"GET", "/api/v1/org/users/10", "", 200, `"username":"BG0010"`},
		{"GET", "/api/v1/org/users/0", "", 404, `"not_found"`},
		{"GET", "/api/v1/org/me", "", 200, `"signature":"值班电话 8021"`},
		{"PATCH", "/api/v1/org/me", `{"extension":"8022"}`, 200, `"extension":"8022"`},
		{"PATCH", "/api/v1/org/me", `{`, 400, `"invalid_json"`},
		{"PATCH", "/api/v1/org/me", `{"signature":"` + strings.Repeat("长", 31) + `"}`, 400, `"too_long"`},
		{"PATCH", "/api/v1/org/me", `{"signature":"` + strings.Repeat("长", 20000) + `"}`, 413, `"payload_too_large"`},
	} {
		w := do(r, c.method, c.path, "21", c.body)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %s = %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
}

func TestInternalErrorHidden(t *testing.T) {
	e, r := newHTTP(t)
	e.store.change(func(d *Data) { d.State.Seq = 99 }) // 让缓存重新读
	// 已登录、但组织数据里没有这个人：500 internal，不把细节给客户端。
	w := do(r, "GET", "/api/v1/org/me", "777", "")
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `"internal"`) || strings.Contains(w.Body.String(), "777") {
		t.Errorf("= %d %s", w.Code, w.Body.String())
	}
}
