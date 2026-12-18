package stub

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// orgGet 发 GET 并要求 200，返回解码后的结果。
func orgGet[T any](t *testing.T, srv *httptest.Server, path, token string) T {
	t.Helper()
	r := call(t, srv, http.MethodGet, path, token, "", nil)
	if r.status != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, r.status, r.body)
	}
	return decode[T](t, r.body)
}

// orgDo 发一个请求体为原始字节的请求，返回状态、响应头和响应体。
func orgDo(t *testing.T, srv *httptest.Server, method, path, token, contentType string, body []byte) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, b
}

func orgStr(s string) *string { return &s }

// orgExpectChanged 要求下一帧是 org_changed。
func orgExpectChanged(t *testing.T, c *client) {
	t.Helper()
	f := c.read()
	if ev := decode[protocol.OrgChangedEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventOrgChanged {
		t.Fatalf("want org_changed, got %+v", f)
	}
}

func orgUserIDs(us []protocol.OrgContact) string {
	ids := make([]int64, 0, len(us))
	for _, u := range us {
		ids = append(ids, u.ID)
	}
	return fmt.Sprint(ids)
}

func TestOrgContactsSync(t *testing.T) {
	_, srv := newTestServer(t)
	ln := login(t, srv, "IT0002", protocol.PlatformWindows)
	r := call(t, srv, http.MethodGet, "/api/v1/org/contacts/sync", ln.AccessToken, "", nil)
	full := decode[protocol.OrgSyncResponse](t, r.body)
	if r.status != http.StatusOK || full.Mode != protocol.OrgSyncModeFull || !strings.HasPrefix(full.Version, "o_") ||
		len(full.Depts) != 6 || orgUserIDs(full.Users) != "[9 12 17 19 21 31 35 41 51]" ||
		!bytes.Contains(r.body, []byte(`"removed_dept_ids":[],"removed_user_ids":[]`)) {
		t.Fatalf("full sync = %d %s", r.status, r.body)
	}
	users := map[int64]protocol.OrgContact{}
	for _, u := range full.Users {
		users[u.ID] = u
	}
	if u := users[12]; u.Phone != "" || !slices.Equal(u.Restricted, []string{"phone"}) || u.Extension != "8001" || u.Pinyin != "zhaolei" {
		t.Fatalf("赵磊 = %+v", u)
	}
	if u := users[21]; u.Phone != "13800000002" || u.Restricted != nil { // 本人看自己不过滤
		t.Fatalf("self = %+v", u)
	}
	if u := users[35]; !u.Disabled || u.Phone != "" || len(u.Depts) != 1 || u.DisplayName != "陈静" {
		t.Fatalf("disabled = %+v", u)
	}
	if users[9].AvatarVer != 1 || users[17].AvatarVer != 0 {
		t.Fatalf("avatar_ver = %d, %d", users[9].AvatarVer, users[17].AvatarVer)
	}
	if d := full.Depts[2]; d.ID != 3 || d.GroupConvID != 1024 || !slices.Equal(d.LeaderIDs, []int64{12, 21}) || d.MemberCount != 0 {
		t.Fatalf("dept 3 = %+v", d)
	}
	if full.Depts[0].ParentID != nil || full.Depts[0].Name != "本单位" {
		t.Fatalf("dept 1 = %+v", full.Depts[0])
	}

	sync := func(since string) protocol.OrgSyncResponse {
		return orgGet[protocol.OrgSyncResponse](t, srv, "/api/v1/org/contacts/sync?since="+since, ln.AccessToken)
	}
	if d := sync(full.Version); d.Mode != protocol.OrgSyncModeDelta || d.Version != full.Version || len(d.Depts)+len(d.Users) != 0 {
		t.Fatalf("unchanged = %+v", d)
	}

	// 赵磊改了签名：增量里只有他。
	zl := login(t, srv, "IT0010", protocol.PlatformWindows)
	if r := call(t, srv, http.MethodPatch, "/api/v1/org/me", zl.AccessToken, "", protocol.OrgUpdateMeRequest{Signature: orgStr("值班电话 8001")}); r.status != http.StatusOK {
		t.Fatalf("patch = %d %s", r.status, r.body)
	}
	d := sync(full.Version)
	if d.Mode != protocol.OrgSyncModeDelta || d.Version == full.Version || len(d.Depts) != 0 || orgUserIDs(d.Users) != "[12]" ||
		d.Users[0].Signature != "值班电话 8001" || d.Users[0].Phone != "" {
		t.Fatalf("delta = %+v", d)
	}
	if f := sync("o_unknown"); f.Mode != protocol.OrgSyncModeFull || f.Version != d.Version {
		t.Fatalf("unknown since = %+v", f)
	}

	// 周敏不在部门群里，看不到 group_conv_id。
	zm := login(t, srv, "BG0041", protocol.PlatformWindows)
	for _, dept := range orgGet[protocol.OrgSyncResponse](t, srv, "/api/v1/org/contacts/sync", zm.AccessToken).Depts {
		if dept.GroupConvID != 0 {
			t.Fatalf("周敏 sees group_conv_id: %+v", dept)
		}
	}
}

func TestOrgDeptsAndMembers(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows)
	depts := orgGet[protocol.OrgDeptListResponse](t, srv, "/api/v1/org/depts", wq.AccessToken).Items
	var ids []int64
	counts := map[int64]int{}
	for _, d := range depts {
		ids = append(ids, d.ID)
		counts[d.ID] = d.MemberCount
	}
	if fmt.Sprint(ids) != "[1 4 3 32 33 7]" || fmt.Sprint(counts) != "map[1:8 3:6 4:2 7:1 32:1 33:1]" || depts[2].GroupConvID != 1024 {
		t.Fatalf("depts = %+v", depts)
	}

	members := func(path string) protocol.OrgContactPage {
		return orgGet[protocol.OrgContactPage](t, srv, path, wq.AccessToken)
	}
	if m := members("/api/v1/org/depts/1/members"); orgUserIDs(m.Items) != "[41 12 21 9 31 17 19 51]" || m.NextCursor != "" {
		t.Fatalf("dept 1 = %+v", m)
	}
	m := members("/api/v1/org/depts/3/members")
	if orgUserIDs(m.Items) != "[12 21 9 31 17 19]" || !slices.Equal(m.Items[0].Restricted, []string{"phone"}) { // 已停用的陈静不列出
		t.Fatalf("dept 3 = %+v", m)
	}
	if m := members("/api/v1/org/depts/3/members?direct_only=true"); orgUserIDs(m.Items) != "[12 21 9 31]" {
		t.Fatalf("direct only = %+v", m)
	}
	m = members("/api/v1/org/depts/3/members?limit=4")
	if orgUserIDs(m.Items) != "[12 21 9 31]" || m.NextCursor == "" {
		t.Fatalf("page 1 = %+v", m)
	}
	if m := members("/api/v1/org/depts/3/members?limit=4&cursor=" + m.NextCursor); orgUserIDs(m.Items) != "[17 19]" || m.NextCursor != "" {
		t.Fatalf("page 2 = %+v", m)
	}

	for path, code := range map[string]string{
		"/api/v1/org/depts/999/members":                   protocol.CodeNotFound,
		"/api/v1/org/depts/abc/members":                   protocol.CodeNotFound,
		"/api/v1/org/depts/3/members?direct_only=maybe":   protocol.CodeInvalidRequest,
		"/api/v1/org/depts/3/members?limit=0":             protocol.CodeInvalidRequest,
		"/api/v1/org/depts/3/members?limit=201":           protocol.CodeInvalidRequest,
		"/api/v1/org/depts/3/members?cursor=not-a-cursor": protocol.CodeInvalidRequest,
	} {
		r := call(t, srv, http.MethodGet, path, wq.AccessToken, "", nil)
		if e := decode[protocol.ErrorBody](t, r.body).Err; e.Code != code {
			t.Errorf("%s: got %d %s, want %s", path, r.status, r.body, code)
		}
	}
}

func TestOrgUserAndMe(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows)
	// 系统管理员在通讯录里也受字段可见范围限制。
	if u := orgGet[protocol.OrgContact](t, srv, "/api/v1/org/users/12", wq.AccessToken); u.Phone != "" ||
		!slices.Equal(u.Restricted, []string{"phone"}) || u.Office != "三楼 301" || u.Username != "IT0010" {
		t.Fatalf("赵磊 = %+v", u)
	}
	if u := orgGet[protocol.OrgContact](t, srv, "/api/v1/org/users/35", wq.AccessToken); !u.Disabled || u.Phone != "" {
		t.Fatalf("陈静 = %+v", u)
	}
	for _, id := range []string{"999", "abc"} {
		apiErr(t, call(t, srv, http.MethodGet, "/api/v1/org/users/"+id, wq.AccessToken, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	}
	ln := login(t, srv, "IT0002", protocol.PlatformWindows)
	if me := orgGet[protocol.OrgContact](t, srv, "/api/v1/org/me", ln.AccessToken); me.ID != 21 || me.Phone != "13800000002" ||
		me.Restricted != nil || len(me.Depts) != 2 || !me.Depts[0].Primary {
		t.Fatalf("me = %+v", me)
	}
	l31 := login(t, srv, "IT0031", protocol.PlatformWindows)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/org/me", l31.AccessToken, "", nil), http.StatusForbidden, protocol.CodePasswordChangeRequired)

	patch := func(req protocol.OrgUpdateMeRequest) result {
		return call(t, srv, http.MethodPatch, "/api/v1/org/me", wq.AccessToken, "", req)
	}
	for req, want := range map[protocol.OrgUpdateMeRequest]string{
		{Signature: orgStr(strings.Repeat("字", 31))}: "signature",
		{Extension: orgStr("80a1")}:                  "extension",
		{Extension: orgStr(strings.Repeat("1", 17))}: "extension",
	} {
		r := patch(req)
		if e := apiErr(t, r, http.StatusBadRequest, protocol.CodeInvalidRequest); e.Details["fields"].(map[string]any)[want] == nil {
			t.Fatalf("patch %s: %s", want, r.body)
		}
	}

	zw := connect(t, srv, "IT0012", protocol.PlatformAndroid)
	r := patch(protocol.OrgUpdateMeRequest{Signature: orgStr(""), Extension: orgStr("8021-1")})
	if me := decode[protocol.OrgContact](t, r.body); r.status != http.StatusOK || me.Signature != "" || me.Extension != "8021-1" || me.Office != "三楼 305" {
		t.Fatalf("patch = %d %s", r.status, r.body)
	}
	orgExpectChanged(t, zw)
	if u := orgGet[protocol.OrgContact](t, srv, "/api/v1/org/users/9", ln.AccessToken); u.Signature != "" || u.Extension != "8021-1" {
		t.Fatalf("王强 after patch = %+v", u)
	}
}

func TestOrgAvatar(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows)
	wc := authed(t, srv, wq)
	zw := login(t, srv, "IT0012", protocol.PlatformAndroid)
	get := func(id int64) (int, http.Header, []byte) {
		return orgDo(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/org/users/%d/avatar?v=1", id), zw.AccessToken, "", nil)
	}
	put := func(contentType string, data []byte) (int, []byte) {
		st, _, b := orgDo(t, srv, http.MethodPut, "/api/v1/org/me/avatar", zw.AccessToken, contentType, data)
		return st, b
	}

	// 王强有示例头像，张伟没有。
	st, h, b := get(9)
	if cfg, err := png.DecodeConfig(bytes.NewReader(b)); st != http.StatusOK || err != nil || cfg.Width != 256 ||
		h.Get("Content-Type") != "image/png" || h.Get("Cache-Control") != "private, max-age=31536000" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("avatar 9 = %d %v %v", st, h, err)
	}
	if st, _, _ := get(17); st != http.StatusNotFound {
		t.Fatalf("avatar 17 = %d", st)
	}

	pic := samplePNG(128, 128)
	st, b = put("image/png", pic)
	if v := decode[protocol.OrgAvatarResponse](t, b); st != http.StatusOK || v.AvatarVer != 1 {
		t.Fatalf("put = %d %s", st, b)
	}
	orgExpectChanged(t, wc)
	if st, _, b := get(17); st != http.StatusOK || !bytes.Equal(b, pic) {
		t.Fatalf("avatar 17 after put = %d", st)
	}

	for name, tc := range map[string]struct {
		contentType string
		data        []byte
		status      int
	}{
		"不是正方形":     {"image/png", samplePNG(128, 100), http.StatusBadRequest},
		"太小":        {"image/png", samplePNG(32, 32), http.StatusBadRequest},
		"类型不对":      {"image/gif", sampleGIF(), http.StatusBadRequest},
		"内容与类型不符":   {"image/jpeg", pic, http.StatusBadRequest},
		"超过 512 KB": {"image/png", bytes.Repeat([]byte{1}, 600<<10), http.StatusRequestEntityTooLarge},
	} {
		if st, b := put(tc.contentType, tc.data); st != tc.status {
			t.Errorf("%s: got %d %s, want %d", name, st, b, tc.status)
		}
	}

	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 64, 64)), nil); err != nil {
		t.Fatal(err)
	}
	if st, b := put("image/jpeg", jb.Bytes()); st != http.StatusOK || decode[protocol.OrgAvatarResponse](t, b).AvatarVer != 2 {
		t.Fatalf("put jpeg = %d %s", st, b)
	}
	orgExpectChanged(t, wc)
	if _, h, _ := get(17); h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("jpeg content type = %s", h.Get("Content-Type"))
	}

	st, _, b = orgDo(t, srv, http.MethodDelete, "/api/v1/org/me/avatar", zw.AccessToken, "", nil)
	if v := decode[protocol.OrgAvatarResponse](t, b); st != http.StatusOK || v.AvatarVer != 0 {
		t.Fatalf("delete = %d %s", st, b)
	}
	orgExpectChanged(t, wc)
	if st, _, _ := get(17); st != http.StatusNotFound {
		t.Fatalf("avatar after delete = %d", st)
	}
	// 删除后再上传，版本继续往上加，旧缓存不会被误用。
	if st, b := put("image/png", pic); st != http.StatusOK || decode[protocol.OrgAvatarResponse](t, b).AvatarVer != 3 {
		t.Fatalf("put again = %d %s", st, b)
	}
	orgExpectChanged(t, wc)
	if u := orgGet[protocol.OrgContact](t, srv, "/api/v1/org/users/17", wq.AccessToken); u.AvatarVer != 3 {
		t.Fatalf("avatar_ver = %d", u.AvatarVer)
	}
}
