package stub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// spaceTokens 登录常用的几个人（REST 用 web），返回 用户名 → 令牌。
func spaceTokens(t *testing.T, srv *httptest.Server, usernames ...string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, n := range usernames {
		m[n] = login(t, srv, n, protocol.PlatformWeb).AccessToken
	}
	return m
}

// spaceExpectPush 要求下一帧是 kind 的事件，返回它的 d。
func spaceExpectPush[T any](t *testing.T, c *client, kind string) T {
	t.Helper()
	f := c.read()
	if head := decode[protocol.SpaceUpdatedEvent](t, f.D); f.T != protocol.FrameEventPush || head.Kind != kind {
		t.Fatalf("want %s, got %+v", kind, f)
	}
	return decode[T](t, f.D)
}

func spaceEntriesOf(t *testing.T, srv *httptest.Server, token string, spaceID int64, query string) protocol.SpaceEntriesResponse {
	t.Helper()
	r := call(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/spaces/%d/entries%s", spaceID, query), token, "", nil)
	if r.status != http.StatusOK {
		t.Fatalf("entries %d%s = %d %s", spaceID, query, r.status, r.body)
	}
	return decode[protocol.SpaceEntriesResponse](t, r.body)
}

// spaceNoKB 去掉 AI 知识库示例文件（5600～5699）：它们由 AI 模块装入、自动登记在空间根目录，本文件的测试不关心。
func spaceNoKB(items []protocol.SpaceEntry) []protocol.SpaceEntry {
	out := []protocol.SpaceEntry{}
	for _, e := range items {
		if e.ID < 5600 || e.ID > 5699 {
			out = append(out, e)
		}
	}
	return out
}

func spaceIDsOf(items []protocol.SpaceEntry) []int64 {
	ids := make([]int64, 0, len(items))
	for _, e := range items {
		ids = append(ids, e.ID)
	}
	return ids
}

func spaceMkdir(t *testing.T, srv *httptest.Server, token string, spaceID, parentID int64, name string) result {
	t.Helper()
	return call(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/spaces/%d/dirs", spaceID), token, "",
		protocol.SpaceMkdirRequest{ParentID: parentID, Name: name})
}

func TestSpaceListAndGet(t *testing.T) {
	_, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0012", "IT0019", "BG0041", "IT0002")
	list := func(token, query string) []protocol.Space {
		r := call(t, srv, http.MethodGet, "/api/v1/spaces"+query, token, "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("list%s = %d %s", query, r.status, r.body)
		}
		return decode[protocol.SpaceListResponse](t, r.body).Items
	}
	ids := func(items []protocol.Space) []int64 {
		var out []int64
		for _, sp := range items {
			out = append(out, sp.ID)
		}
		return out
	}

	// 王强：个人空间在最前，然后部门空间（本单位、信息技术部），群空间（项目周会）。
	items := list(tk["IT0021"], "")
	if got := ids(items); len(got) != 4 || got[0] != 40 || got[3] != 12 || !slices.Contains(got, 1) || !slices.Contains(got, 3) {
		t.Fatalf("王强 spaces = %v", got)
	}
	if p := items[0]; p.Kind != protocol.SpaceKindPersonal || p.Name != "王强的个人空间" || p.Owner == nil || p.Owner.ID != 9 ||
		p.MyPerm != protocol.SpacePermAdmin || p.MemberCount != 1 || p.QuotaBytes != 5368709120 || p.State != protocol.SpaceStateActive {
		t.Fatalf("personal = %+v", p)
	}
	if g := items[3]; g.Name != "项目周会群空间" || g.ConvID != 1101 || g.MyPerm != protocol.SpacePermAdmin || g.MemberCount != 3 {
		t.Fatalf("group = %+v", g)
	}
	for q, want := range map[string][]int64{"?kind=dept&dept_id=3": {3}, "?conv_id=1024": {3}, "?conv_id=1101": {12}, "?kind=personal": {40}} {
		if got := ids(list(tk["IT0021"], q)); !slices.Equal(got, want) {
			t.Fatalf("%s = %v", q, got)
		}
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces?kind=bad", tk["IT0021"], "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)

	// 张伟第一次用：当场建个人空间（ID = 用户 ID + 31）；部门空间含上级部门的。
	items = list(tk["IT0012"], "")
	if p := items[0]; p.Kind != protocol.SpaceKindPersonal || p.Owner.ID != 17 || p.ID != 48 || p.Name != "张伟的个人空间" {
		t.Fatalf("张伟 personal = %+v", p)
	}
	if got := ids(items[1:]); len(got) != 4 || !slices.Contains(got, 32) || !slices.Contains(got, 3) || !slices.Contains(got, 1) {
		t.Fatalf("张伟 spaces = %v", got)
	}
	if again := list(tk["IT0012"], "?kind=personal"); len(again) != 1 || again[0].ID != items[0].ID {
		t.Fatalf("personal again = %+v", again)
	}

	// 李娜是信息技术部的部门管理员：信息技术部和下级部门的空间都是 admin。
	for _, sp := range list(tk["IT0002"], "?kind=dept") {
		want := protocol.SpacePermReadWrite
		if sp.ID == 3 || sp.ID == 32 || sp.ID == 33 {
			want = protocol.SpacePermAdmin
		}
		if sp.MyPerm != want {
			t.Fatalf("李娜 %d = %s", sp.ID, sp.MyPerm)
		}
	}

	r := call(t, srv, http.MethodGet, "/api/v1/spaces/3", tk["IT0019"], "", nil)
	if sp := decode[protocol.Space](t, r.body); r.status != http.StatusOK || sp.MyPerm != protocol.SpacePermReadOnly || sp.Dept == nil ||
		sp.Dept.ID != 3 || sp.Name != "信息技术部空间" || sp.UsedBytes <= 0 || sp.MemberCount != 6 {
		t.Fatalf("吴昊 space 3 = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3", tk["BG0041"], "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/40", tk["IT0012"], "", nil), http.StatusNotFound, protocol.CodeNotFound) // 只被共享了文件夹
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/66", tk["IT0021"], "", nil), http.StatusNotFound, protocol.CodeNotFound) // 主人已停用
}

func TestSpaceOpenGroup(t *testing.T) {
	_, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0002")
	ws := connect(t, srv, "IT0012", protocol.PlatformWindows)
	open := func(token string, body any) result {
		return call(t, srv, http.MethodPost, "/api/v1/spaces", token, "", body)
	}

	for _, tc := range []struct {
		body   any
		status int
		code   string
	}{
		{map[string]any{}, 400, protocol.CodeInvalidRequest},
		{protocol.SpaceOpenRequest{ConvID: 2050}, 403, protocol.CodeNotMember},
		{protocol.SpaceOpenRequest{ConvID: 9999}, 403, protocol.CodeNotMember},
		{protocol.SpaceOpenRequest{ConvID: 2048}, 400, protocol.CodeInvalidRequest},
		{protocol.SpaceOpenRequest{ConvID: 1101}, 409, protocol.CodeConflict},
		{protocol.SpaceOpenRequest{ConvID: 1024}, 409, protocol.CodeConflict},
		{protocol.SpaceOpenRequest{ConvID: 1102}, 403, protocol.CodeForbidden}, // 不是群主
	} {
		e := apiErr(t, open(tk["IT0021"], tc.body), tc.status, tc.code)
		if tc.code == protocol.CodeConflict && e.Details["space_id"] == nil {
			t.Fatalf("%+v: details = %v", tc.body, e.Details)
		}
	}
	r := open(tk["IT0002"], protocol.SpaceOpenRequest{ConvID: 1102})
	sp := decode[protocol.Space](t, r.body)
	if r.status != http.StatusCreated || sp.Kind != protocol.SpaceKindGroup || sp.ConvID != 1102 || sp.Name != "降级模式评审群空间" ||
		sp.MyPerm != protocol.SpacePermAdmin || sp.QuotaBytes != 21474836480 || sp.UsedBytes != 0 {
		t.Fatalf("open = %d %s", r.status, r.body)
	}
	if ev := spaceExpectPush[protocol.SpaceUpdatedEvent](t, ws, protocol.EventSpaceUpdated); ev.SpaceID != sp.ID {
		t.Fatalf("push = %+v", ev)
	}
	e := apiErr(t, open(tk["IT0002"], protocol.SpaceOpenRequest{ConvID: 1102}), http.StatusConflict, protocol.CodeConflict)
	if e.Details["space_id"] != float64(sp.ID) {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestSpaceEntriesAndDetail(t *testing.T) {
	_, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0012", "BG0041")
	wq, zw := tk["IT0021"], tk["IT0012"]

	// 根目录：目录在前，各自按修改时间倒序；回收站里的不出现。
	root := spaceEntriesOf(t, srv, wq, 3, "")
	kb := len(root.Items) - len(spaceNoKB(root.Items))
	if got := spaceIDsOf(spaceNoKB(root.Items)); !slices.Equal(got, []int64{880, 884, 902, 905}) || root.DirCount != 2 || root.FileCount != 2+kb ||
		root.MyPerm != protocol.SpacePermReadWrite || root.Path == nil || len(root.Path) != 0 {
		t.Fatalf("root = %+v", root)
	}
	if d := root.Items[0]; d.DirCount != 1 || d.FileCount != 1 || d.File != nil || d.UpdatedBy.ID != 17 {
		t.Fatalf("dir = %+v", d)
	}
	if f := spaceNoKB(root.Items)[2]; f.File == nil || f.File.ID != 6002 || f.Version != 1 || f.Name != "产品需求文档.docx" {
		t.Fatalf("file = %+v", f)
	}
	if got := spaceIDsOf(spaceNoKB(spaceEntriesOf(t, srv, wq, 3, "?sort=name").Items)); !slices.Equal(got, []int64{884, 880, 902, 905}) {
		t.Fatalf("by name = %v", got)
	}
	if got := spaceIDsOf(spaceNoKB(spaceEntriesOf(t, srv, wq, 3, "?sort=name&order=desc").Items)); !slices.Equal(got, []int64{880, 884, 905, 902}) {
		t.Fatalf("by name desc = %v", got)
	}
	// 每页 3 条翻完，拼起来与不分页的结果相同（根目录里还有 AI 知识库的示例文件，所以不止一页）。
	var paged []int64
	for cursor := ""; ; {
		pg := spaceEntriesOf(t, srv, wq, 3, "?limit=3&cursor="+cursor)
		if len(pg.Items) > 3 || pg.FileCount != root.FileCount {
			t.Fatalf("page = %+v", pg)
		}
		paged = append(paged, spaceIDsOf(pg.Items)...)
		if cursor = pg.NextCursor; cursor == "" {
			break
		}
	}
	if !slices.Equal(paged, spaceIDsOf(root.Items)) {
		t.Fatalf("paged = %v, want %v", paged, spaceIDsOf(root.Items))
	}
	sub := spaceEntriesOf(t, srv, wq, 3, "?parent_id=881")
	if len(sub.Path) != 2 || sub.Path[0].Name != "技术方案" || sub.Path[1].ID != 881 || len(sub.Items) != 1 || sub.Items[0].ID != 906 {
		t.Fatalf("sub = %+v", sub)
	}
	for _, q := range []string{"?sort=bad", "?order=up", "?limit=0"} {
		apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries"+q, wq, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	for _, q := range []string{"?parent_id=902", "?parent_id=9999", "?parent_id=950"} {
		apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries"+q, wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries", tk["BG0041"], "", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 详情：路径到上级目录、我的权限、链接。
	r := call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries/901", zw, "", nil)
	d := decode[protocol.SpaceEntry](t, r.body)
	if r.status != http.StatusOK || d.Path == nil || len(*d.Path) != 1 || (*d.Path)[0].ID != 880 || d.MyPerm != protocol.SpacePermReadWrite || d.Version != 3 ||
		d.File.ID != 6001 || d.Link != srv.URL+"/spaces/3/entries/901" {
		t.Fatalf("detail = %d %s", r.status, r.body)
	}
	// 根目录下的项：path 为空数组（不是缺省）。
	r = call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries/902", zw, "", nil)
	if d := decode[protocol.SpaceEntry](t, r.body); d.Path == nil || len(*d.Path) != 0 || d.MyPerm == "" ||
		!strings.Contains(string(r.body), `"path":[]`) {
		t.Fatalf("root detail = %s", r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries/907", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/12/entries/901", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 被共享的人：只能进共享的文件夹，路径从它开始；共享人数只给主人看。
	shared := spaceEntriesOf(t, srv, zw, 40, "?parent_id=1205")
	if shared.MyPerm != protocol.SpaceSharePermView || len(shared.Path) != 1 || shared.Path[0].ID != 1205 || len(shared.Items) != 1 {
		t.Fatalf("shared = %+v", shared)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/entries", zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/entries/1201", zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	if d := decode[protocol.SpaceEntry](t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/entries/1206", zw, "", nil).body); d.Path == nil || len(*d.Path) != 1 || (*d.Path)[0].ID != 1205 {
		t.Fatalf("shared detail = %+v", d)
	}
	if d := decode[protocol.SpaceEntry](t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/entries/1205", zw, "", nil).body); d.ShareCount != 0 || d.MyPerm != protocol.SpaceSharePermView {
		t.Fatalf("shared root = %+v", d)
	}
	if d := decode[protocol.SpaceEntry](t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/entries/1205", wq, "", nil).body); d.ShareCount != 1 || d.MyPerm != protocol.SpacePermAdmin {
		t.Fatalf("owner view = %+v", d)
	}
	if got := spaceEntriesOf(t, srv, wq, 52, "?parent_id=1203"); got.MyPerm != protocol.SpaceSharePermEdit || len(got.Items) != 2 {
		t.Fatalf("edit share = %+v", got)
	}
}

func TestSpaceMkdirRenameMoveDelete(t *testing.T) {
	_, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0019")
	wq := tk["IT0021"]
	ws := connect(t, srv, "IT0002", protocol.PlatformWindows)

	r := spaceMkdir(t, srv, wq, 3, 0, "  测试目录 ")
	dir := decode[protocol.SpaceEntry](t, r.body)
	if r.status != http.StatusCreated || dir.Name != "测试目录" || dir.Kind != protocol.SpaceEntryDir || dir.ParentID != 0 || dir.UpdatedBy.ID != 9 {
		t.Fatalf("mkdir = %d %s", r.status, r.body)
	}
	if ev := spaceExpectPush[protocol.SpaceEntriesChangedEvent](t, ws, protocol.EventSpaceEntriesChanged); ev.SpaceID != 3 || !slices.Equal(ev.DirIDs, []int64{0}) {
		t.Fatalf("push = %+v", ev)
	}
	e := apiErr(t, spaceMkdir(t, srv, wq, 3, 0, "技术方案"), http.StatusConflict, protocol.CodeSpaceNameExists)
	if e.Details["suggested_name"] != "技术方案 (1)" {
		t.Fatalf("details = %v", e.Details)
	}
	for _, name := range []string{"", "a/b", "..", strings.Repeat("长", 129)} {
		apiErr(t, spaceMkdir(t, srv, wq, 3, 0, name), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/spaces/3/dirs", wq, "", map[string]any{"name": "x"}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, spaceMkdir(t, srv, tk["IT0019"], 3, 0, "x"), http.StatusForbidden, protocol.CodeSpaceReadOnly)
	apiErr(t, spaceMkdir(t, srv, wq, 3, 902, "x"), http.StatusNotFound, protocol.CodeNotFound)

	// 最多 20 层。
	parent := dir.ID
	for i := 2; i <= 20; i++ {
		r := spaceMkdir(t, srv, wq, 3, parent, fmt.Sprintf("第 %d 层", i))
		if r.status != http.StatusCreated {
			t.Fatalf("level %d = %d %s", i, r.status, r.body)
		}
		parent = decode[protocol.SpaceEntry](t, r.body).ID
	}
	apiErr(t, spaceMkdir(t, srv, wq, 3, parent, "第 21 层"), http.StatusBadRequest, protocol.CodeInvalidRequest)
	move := func(token string, id, to int64) result {
		return call(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/spaces/3/entries/%d/move", id), token, "", protocol.SpaceMoveRequest{ParentID: to})
	}
	apiErr(t, move(wq, 880, parent), http.StatusBadRequest, protocol.CodeInvalidRequest) // 技术方案有 2 层，放进第 20 层就超了

	// 重命名：同步改当前版本文件记录的名称；同名不区分大小写。
	rename := func(token string, id int64, name string) result {
		return call(t, srv, http.MethodPatch, fmt.Sprintf("/api/v1/spaces/3/entries/%d", id), token, "", protocol.SpaceRenameRequest{Name: name})
	}
	if r := rename(wq, 902, "需求.docx"); r.status != http.StatusOK || decode[protocol.SpaceEntry](t, r.body).File.Name != "需求.docx" {
		t.Fatalf("rename = %d %s", r.status, r.body)
	}
	if info := decode[protocol.FileInfo](t, call(t, srv, http.MethodGet, "/api/v1/files/6002", wq, "", nil).body); info.Name != "需求.docx" {
		t.Fatalf("file name = %+v", info)
	}
	e = apiErr(t, rename(wq, 902, "网络拓扑.PDF"), http.StatusConflict, protocol.CodeSpaceNameExists)
	if e.Details["suggested_name"] != "网络拓扑 (1).PDF" {
		t.Fatalf("details = %v", e.Details)
	}
	if r := rename(wq, 902, "需求.docx"); r.status != http.StatusOK { // 改成自己现在的名字不算冲突
		t.Fatalf("rename same = %d %s", r.status, r.body)
	}
	apiErr(t, rename(tk["IT0019"], 902, "x.docx"), http.StatusForbidden, protocol.CodeSpaceReadOnly)

	// 移动。
	if r := move(wq, 906, 0); r.status != http.StatusOK || decode[protocol.SpaceEntry](t, r.body).ParentID != 0 {
		t.Fatalf("move = %d %s", r.status, r.body)
	}
	apiErr(t, move(wq, 880, 881), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, move(wq, 880, 880), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, move(wq, 902, 950), http.StatusNotFound, protocol.CodeNotFound) // 别的空间的目录
	apiErr(t, move(tk["IT0019"], 902, 884), http.StatusForbidden, protocol.CodeSpaceReadOnly)
	for range 2 { // 第二次已在目标目录，不变
		if r := move(wq, 902, 884); r.status != http.StatusOK || decode[protocol.SpaceEntry](t, r.body).ParentID != 884 {
			t.Fatalf("move to 884 = %d %s", r.status, r.body)
		}
	}
	if r := spaceMkdir(t, srv, wq, 3, 880, "规章制度"); r.status != http.StatusCreated {
		t.Fatalf("mkdir = %d %s", r.status, r.body)
	}
	apiErr(t, move(wq, 884, 880), http.StatusConflict, protocol.CodeSpaceNameExists)

	// 删除进回收站：下级一起看不到，文件也不能下载。
	del := func(token string, id int64) result {
		return call(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/spaces/3/entries/%d", id), token, "", nil)
	}
	apiErr(t, del(tk["IT0019"], 880), http.StatusForbidden, protocol.CodeSpaceReadOnly)
	if r := del(wq, 880); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.status, r.body)
	}
	if got := spaceIDsOf(spaceEntriesOf(t, srv, wq, 3, "?sort=name").Items); slices.Contains(got, 880) {
		t.Fatalf("after delete = %v", got)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries/901", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/6001", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, del(wq, 880), http.StatusNotFound, protocol.CodeNotFound)
}

func TestSpaceAddFileAndVersions(t *testing.T) {
	s, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0012", "IT0019", "BG0041")
	wq, zw := tk["IT0021"], tk["IT0012"]
	add := func(token string, spaceID int64, req protocol.SpaceAddFileRequest) result {
		return call(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/spaces/%d/files", spaceID), token, "", req)
	}

	// 上传到空间：登记前只有上传人能访问，登记后空间成员都能访问。
	data := []byte("会议室预约规则\n")
	req := fileReq("预约规则.txt", data, protocol.FilePurposeSpace)
	req.SpaceID = 3
	f := fileUploadAll(t, srv, wq, req, data)
	apiErr(t, call(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/files/%d", f.ID), zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	r := add(wq, 3, protocol.SpaceAddFileRequest{ParentID: 884, FileID: f.ID})
	entry := decode[protocol.SpaceEntry](t, r.body)
	if r.status != http.StatusCreated || entry.File == nil || entry.File.ID != f.ID || entry.Version != 1 || entry.ParentID != 884 || entry.Name != "预约规则.txt" {
		t.Fatalf("add = %d %s", r.status, r.body)
	}
	if r := call(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/files/%d", f.ID), zw, "", nil); r.status != http.StatusOK {
		t.Fatalf("member access = %d %s", r.status, r.body)
	}

	// 聊天文件存入文件库：同名文件成为新版本（200），否则新建（201）。
	r = add(wq, 3, protocol.SpaceAddFileRequest{ParentID: 880, FileID: 5200})
	if e := decode[protocol.SpaceEntry](t, r.body); r.status != http.StatusOK || e.ID != 901 || e.Version != 4 || e.File.ID == 5200 || e.UpdatedBy.ID != 9 {
		t.Fatalf("new version = %d %s", r.status, r.body)
	}
	r = add(wq, 3, protocol.SpaceAddFileRequest{ParentID: 0, FileID: 5204, Name: "现场照片（存档）.zip"})
	if e := decode[protocol.SpaceEntry](t, r.body); r.status != http.StatusCreated || e.Name != "现场照片（存档）.zip" || e.File.Name != "现场照片（存档）.zip" {
		t.Fatalf("save chat file = %d %s", r.status, r.body)
	}
	apiErr(t, add(tk["BG0041"], 4, protocol.SpaceAddFileRequest{FileID: 5202}), http.StatusNotFound, protocol.CodeNotFound) // 看不到的聊天文件
	apiErr(t, add(wq, 3, protocol.SpaceAddFileRequest{FileID: 5300}), http.StatusNotFound, protocol.CodeNotFound)           // 表情不能存
	apiErr(t, add(tk["IT0019"], 3, protocol.SpaceAddFileRequest{FileID: 5200}), http.StatusForbidden, protocol.CodeSpaceReadOnly)
	apiErr(t, add(wq, 3, protocol.SpaceAddFileRequest{FileID: 5203, Name: "技术方案"}), http.StatusConflict, protocol.CodeSpaceNameExists)
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/spaces/3/files", wq, "", map[string]any{"parent_id": 0}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	s.mu.Lock()
	s.spaceSt().spaces[12].quota = 100
	s.mu.Unlock()
	e := apiErr(t, add(wq, 12, protocol.SpaceAddFileRequest{FileID: 5203}), http.StatusConflict, protocol.CodeSpaceQuotaExceeded)
	if e.Details["need_bytes"] == nil || e.Details["quota_bytes"] != float64(100) {
		t.Fatalf("details = %v", e.Details)
	}

	// 历史版本：新的在前；恢复旧版本产生新版本，名称用目录项当前的名称。
	versions := func() []protocol.SpaceVersion {
		r := call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries/901/versions", zw, "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("versions = %d %s", r.status, r.body)
		}
		return decode[protocol.SpaceVersionsResponse](t, r.body).Items
	}
	vs := versions()
	if len(vs) != 4 || vs[0].Version != 4 || !vs[0].Current || vs[3].Version != 1 || vs[3].File.ID != 6004 || vs[3].File.Name != "技术设计初稿.docx" || vs[1].Current {
		t.Fatalf("versions = %+v", vs)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries/880/versions", zw, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	restore := func(token string, v string) result {
		return call(t, srv, http.MethodPost, "/api/v1/spaces/3/entries/901/versions/"+v+"/restore", token, "", nil)
	}
	r = restore(zw, "1")
	if e := decode[protocol.SpaceEntry](t, r.body); r.status != http.StatusOK || e.Version != 5 || e.File.Name != "V1 技术设计.docx" || e.UpdatedBy.ID != 17 {
		t.Fatalf("restore = %d %s", r.status, r.body)
	}
	if vs = versions(); vs[0].RestoredFrom != 1 || vs[0].File.ID == 6004 || vs[0].CreatedBy.ID != 17 {
		t.Fatalf("after restore = %+v", vs[0])
	}
	apiErr(t, restore(zw, "5"), http.StatusConflict, protocol.CodeConflict)
	apiErr(t, restore(zw, "99"), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, restore(zw, "x"), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, restore(tk["IT0019"], "2"), http.StatusForbidden, protocol.CodeSpaceReadOnly)

	// 最多保留 20 个版本，超出时删除最早的版本和它的文件。
	for range 16 {
		if r := add(wq, 3, protocol.SpaceAddFileRequest{ParentID: 880, FileID: 5200}); r.status != http.StatusOK {
			t.Fatalf("add version = %d %s", r.status, r.body)
		}
	}
	if vs = versions(); len(vs) != 20 || vs[0].Version != 21 || vs[19].Version != 2 {
		t.Fatalf("capped = %d %+v", len(vs), vs[19])
	}
	s.mu.Lock()
	_, kept := s.files[6004]
	s.mu.Unlock()
	if kept {
		t.Fatal("version 1 file should be deleted")
	}
}

func TestSpaceShares(t *testing.T) {
	_, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0012")
	wq, zw := tk["IT0021"], tk["IT0012"]
	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	ws := connect(t, srv, "IT0002", protocol.PlatformWindows)
	shares := "/api/v1/spaces/40/entries/1205/shares"
	put := func(token, path string, items ...protocol.SpaceShareInput) result {
		if items == nil {
			items = []protocol.SpaceShareInput{} // 发 "items":[]，表示取消全部共享
		}
		return call(t, srv, http.MethodPut, path, token, "", protocol.SpaceSetSharesRequest{Items: items})
	}

	r := call(t, srv, http.MethodGet, shares, wq, "", nil)
	old := decode[protocol.SpaceSharesResponse](t, r.body).Items
	if r.status != http.StatusOK || len(old) != 1 || old[0].User.ID != 17 || old[0].Perm != protocol.SpaceSharePermView {
		t.Fatalf("shares = %d %s", r.status, r.body)
	}
	r = put(wq, shares, protocol.SpaceShareInput{UserID: 17, Perm: protocol.SpaceSharePermEdit}, protocol.SpaceShareInput{UserID: 21, Perm: protocol.SpaceSharePermView})
	items := decode[protocol.SpaceSharesResponse](t, r.body).Items
	if r.status != http.StatusOK || len(items) != 2 || items[0].User.ID != 17 || !items[0].SharedAt.Equal(old[0].SharedAt) ||
		items[0].Perm != protocol.SpaceSharePermEdit || items[1].User.ID != 21 {
		t.Fatalf("put = %d %s", r.status, r.body)
	}
	if ev := spaceExpectPush[protocol.SpaceUpdatedEvent](t, ws, protocol.EventSpaceUpdated); ev.SpaceID != 40 {
		t.Fatalf("push = %+v", ev)
	}
	r = call(t, srv, http.MethodGet, "/api/v1/spaces/shared-with-me", ln, "", nil)
	if got := decode[protocol.SpaceSharedWithMeResponse](t, r.body).Items; len(got) != 1 || got[0].Entry.ID != 1205 || got[0].Owner.ID != 9 ||
		got[0].Perm != protocol.SpaceSharePermView || got[0].SpaceID != 40 {
		t.Fatalf("李娜 shared = %s", r.body)
	}
	r = call(t, srv, http.MethodGet, "/api/v1/spaces/shared-with-me", wq, "", nil)
	if got := decode[protocol.SpaceSharedWithMeResponse](t, r.body).Items; len(got) != 1 || got[0].Entry.ID != 1203 || got[0].Perm != protocol.SpaceSharePermEdit {
		t.Fatalf("王强 shared = %s", r.body)
	}

	// 张伟现在能编辑文件夹里的内容，但不能改名、移动、删除共享的文件夹本身，也看不到共享名单。
	if r := spaceMkdir(t, srv, zw, 40, 1205, "补充"); r.status != http.StatusCreated {
		t.Fatalf("mkdir in share = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodPatch, "/api/v1/spaces/40/entries/1205", zw, "", protocol.SpaceRenameRequest{Name: "x"}), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/spaces/40/entries/1205", zw, "", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/spaces/40/entries/1205/move", zw, "", protocol.SpaceMoveRequest{ParentID: 1201}), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, call(t, srv, http.MethodGet, shares, zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/trash", zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 名单有误。
	for _, items := range [][]protocol.SpaceShareInput{
		{{UserID: 17, Perm: "admin"}},
		{{UserID: 9, Perm: protocol.SpaceSharePermView}},  // 自己
		{{UserID: 35, Perm: protocol.SpaceSharePermView}}, // 已停用
		{{UserID: 17, Perm: protocol.SpaceSharePermView}, {UserID: 17, Perm: protocol.SpaceSharePermEdit}},
	} {
		apiErr(t, put(wq, shares, items...), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	many := make([]protocol.SpaceShareInput, 101)
	for i := range many {
		many[i] = protocol.SpaceShareInput{UserID: 17, Perm: protocol.SpaceSharePermView}
	}
	e := apiErr(t, put(wq, shares, many...), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fields, _ := e.Details["fields"].(map[string]any); fields["items"] != "too_many" {
		t.Fatalf("details = %v", e.Details)
	}
	e = apiErr(t, put(wq, shares, protocol.SpaceShareInput{UserID: 9999, Perm: protocol.SpaceSharePermView}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if ids, _ := e.Details["user_ids"].([]any); len(ids) != 1 || ids[0] != float64(9999) {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, call(t, srv, http.MethodPut, shares, wq, "", map[string]any{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, put(wq, "/api/v1/spaces/40/entries/1204/shares"), http.StatusBadRequest, protocol.CodeInvalidRequest) // 文件
	apiErr(t, put(wq, "/api/v1/spaces/3/entries/880/shares"), http.StatusBadRequest, protocol.CodeInvalidRequest)   // 不是个人空间
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/entries/880/shares", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, put(wq, "/api/v1/spaces/52/entries/1203/shares"), http.StatusNotFound, protocol.CodeNotFound) // 别人的个人空间

	// 取消全部共享后张伟就进不去了。
	if r := put(wq, shares); r.status != http.StatusOK || !strings.Contains(string(r.body), `"items":[]`) {
		t.Fatalf("clear = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/entries?parent_id=1205", zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 删除共享过的文件夹：共享一并删除，从回收站恢复后不恢复。
	if r := call(t, srv, http.MethodDelete, "/api/v1/spaces/52/entries/1203", ln, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.status, r.body)
	}
	if r := call(t, srv, http.MethodPost, "/api/v1/spaces/52/trash/1203/restore", ln, "", nil); r.status != http.StatusOK {
		t.Fatalf("restore = %d %s", r.status, r.body)
	}
	if r := call(t, srv, http.MethodGet, "/api/v1/spaces/shared-with-me", wq, "", nil); !strings.Contains(string(r.body), `"items":[]`) {
		t.Fatalf("王强 shared after delete = %s", r.body)
	}
}

func TestSpaceTrash(t *testing.T) {
	s, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0002", "IT0019", "BG0041")
	wq, ln := tk["IT0021"], tk["IT0002"]
	trash := func(token string) []protocol.SpaceTrashItem {
		r := call(t, srv, http.MethodGet, "/api/v1/spaces/3/trash", token, "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("trash = %d %s", r.status, r.body)
		}
		return decode[protocol.SpaceTrashResponse](t, r.body).Items
	}
	del := func(id int64) {
		t.Helper()
		if r := call(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/spaces/3/entries/%d", id), wq, "", nil); r.status != http.StatusNoContent {
			t.Fatalf("delete %d = %d %s", id, r.status, r.body)
		}
	}
	restore := func(token string, id int64, body any) result {
		return call(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/spaces/3/trash/%d/restore", id), token, "", body)
	}

	items := trash(ln)
	if len(items) != 1 || items[0].Entry.ID != 907 || items[0].OriginalPath != "" || items[0].DeletedBy.ID != 21 ||
		!items[0].PurgeAt.Equal(items[0].DeletedAt.Add(30*24*time.Hour)) {
		t.Fatalf("trash = %+v", items)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/trash", tk["IT0019"], "", nil), http.StatusForbidden, protocol.CodeSpaceReadOnly)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/trash", tk["BG0041"], "", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 删除后原路径记在回收站里；原目录也被删除时恢复到根目录。
	del(906)
	if items = trash(wq); items[0].Entry.ID != 906 || items[0].OriginalPath != "技术方案 / 2026" {
		t.Fatalf("trash = %+v", items[0])
	}
	del(881)
	apiErr(t, restore(wq, 901, nil), http.StatusNotFound, protocol.CodeNotFound) // 不在回收站
	r := restore(wq, 906, nil)
	if e := decode[protocol.SpaceEntry](t, r.body); r.status != http.StatusOK || e.ParentID != 0 {
		t.Fatalf("restore = %d %s", r.status, r.body)
	}
	if r := restore(wq, 881, nil); r.status != http.StatusOK || decode[protocol.SpaceEntry](t, r.body).ParentID != 880 {
		t.Fatalf("restore dir = %d %s", r.status, r.body)
	}
	apiErr(t, restore(tk["IT0019"], 907, nil), http.StatusForbidden, protocol.CodeSpaceReadOnly)

	// 同名冲突：换个名字恢复。
	del(902)
	if r := call(t, srv, http.MethodPost, "/api/v1/spaces/3/files", wq, "", protocol.SpaceAddFileRequest{FileID: 5203, Name: "产品需求文档.docx"}); r.status != http.StatusCreated {
		t.Fatalf("add = %d %s", r.status, r.body)
	}
	apiErr(t, restore(wq, 902, nil), http.StatusConflict, protocol.CodeSpaceNameExists)
	apiErr(t, restore(wq, 902, protocol.SpaceRestoreRequest{Name: "a/b"}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if r := restore(wq, 902, protocol.SpaceRestoreRequest{Name: "产品需求文档（旧）.docx"}); r.status != http.StatusOK ||
		decode[protocol.SpaceEntry](t, r.body).File.Name != "产品需求文档（旧）.docx" {
		t.Fatalf("restore renamed = %d %s", r.status, r.body)
	}

	// 彻底删除只有空间管理员能做。
	used := func() int64 {
		return decode[protocol.Space](t, call(t, srv, http.MethodGet, "/api/v1/spaces/3", ln, "", nil).body).UsedBytes
	}
	before := used()
	apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/spaces/3/trash/907", wq, "", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/spaces/3/trash", wq, "", nil), http.StatusForbidden, protocol.CodeForbidden)
	if r := call(t, srv, http.MethodDelete, "/api/v1/spaces/3/trash/907", ln, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("purge = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/spaces/3/trash/907", ln, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	s.mu.Lock()
	_, kept := s.files[6011]
	s.mu.Unlock()
	if kept || used() >= before {
		t.Fatalf("purge should free file 6011: kept=%v used=%d before=%d", kept, used(), before)
	}
	del(880)
	r = call(t, srv, http.MethodDelete, "/api/v1/spaces/3/trash", ln, "", nil)
	if res := decode[protocol.SpaceEmptyTrashResponse](t, r.body); r.status != http.StatusOK || res.PurgedCount != 1 || res.FreedBytes <= 0 {
		t.Fatalf("empty = %d %s", r.status, r.body)
	}
	if items = trash(ln); len(items) != 0 {
		t.Fatalf("trash after empty = %+v", items)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/6001", ln, "", nil), http.StatusNotFound, protocol.CodeNotFound)
}

func TestSpaceMembers(t *testing.T) {
	_, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0002", "IT0012", "BG0041")
	ln := tk["IT0002"]
	ws := connect(t, srv, "IT0012", protocol.PlatformWindows)
	members := func(token, path string) []protocol.SpaceMember {
		r := call(t, srv, http.MethodGet, path, token, "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("members %s = %d %s", path, r.status, r.body)
		}
		return decode[protocol.SpaceMembersResponse](t, r.body).Items
	}
	set := func(token string, spaceID, userID int64, perm string) result {
		return call(t, srv, http.MethodPatch, fmt.Sprintf("/api/v1/spaces/%d/members/%d", spaceID, userID), token, "", protocol.SpaceSetMemberRequest{Perm: perm})
	}

	ms := members(ln, "/api/v1/spaces/3/members")
	if len(ms) < 4 || ms[0].User.ID != 21 || ms[0].Perm != protocol.SpacePermAdmin || ms[1].User.ID != 19 || ms[1].Perm != protocol.SpacePermReadOnly {
		t.Fatalf("members = %+v", ms)
	}
	for _, m := range ms {
		if m.User.ID == 35 {
			t.Fatal("停用的人不是成员")
		}
	}
	if ms = members(ln, "/api/v1/spaces/3/members?keyword=it0012"); len(ms) != 1 || ms[0].User.ID != 17 {
		t.Fatalf("keyword = %+v", ms)
	}
	if ms = members(ln, "/api/v1/spaces/3/members?perm=readonly"); len(ms) != 1 || ms[0].User.ID != 19 {
		t.Fatalf("perm filter = %+v", ms)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/members?perm=owner", ln, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/members", tk["IT0021"], "", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/3/members", tk["BG0041"], "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/40/members", tk["IT0021"], "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if ms = members(tk["IT0021"], "/api/v1/spaces/12/members"); len(ms) != 3 || ms[0].User.ID != 9 || ms[0].Perm != protocol.SpacePermAdmin {
		t.Fatalf("group members = %+v", ms)
	}

	// 把张伟设为只读：推给他，他不能再写；再改回来。
	if r := set(ln, 3, 17, protocol.SpacePermReadOnly); r.status != http.StatusOK || decode[protocol.SpaceMember](t, r.body).Perm != protocol.SpacePermReadOnly {
		t.Fatalf("set = %d %s", r.status, r.body)
	}
	if ev := spaceExpectPush[protocol.SpaceUpdatedEvent](t, ws, protocol.EventSpaceUpdated); ev.SpaceID != 3 {
		t.Fatalf("push = %+v", ev)
	}
	apiErr(t, spaceMkdir(t, srv, tk["IT0012"], 3, 0, "x"), http.StatusForbidden, protocol.CodeSpaceReadOnly)
	if r := set(ln, 3, 17, protocol.SpacePermReadWrite); r.status != http.StatusOK {
		t.Fatalf("set back = %d %s", r.status, r.body)
	}
	if r := spaceMkdir(t, srv, tk["IT0012"], 3, 0, "x"); r.status != http.StatusCreated {
		t.Fatalf("mkdir = %d %s", r.status, r.body)
	}
	apiErr(t, set(ln, 3, 21, protocol.SpacePermReadOnly), http.StatusForbidden, protocol.CodeForbidden) // 空间管理员
	apiErr(t, set(ln, 3, 41, protocol.SpacePermReadOnly), http.StatusNotFound, protocol.CodeNotFound)   // 不是成员
	apiErr(t, set(ln, 3, 17, protocol.SpacePermAdmin), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, set(tk["IT0012"], 3, 19, protocol.SpacePermReadWrite), http.StatusForbidden, protocol.CodeForbidden)
}

func TestSpaceQuotasAndDelete(t *testing.T) {
	s, srv := newTestServer(t)
	tk := spaceTokens(t, srv, "IT0021", "IT0002", "IT0012")
	wq, ln := tk["IT0021"], tk["IT0002"]
	quotas := func(query string) []protocol.Space {
		r := call(t, srv, http.MethodGet, "/api/v1/spaces/quotas"+query, wq, "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("quotas%s = %d %s", query, r.status, r.body)
		}
		return decode[protocol.SpaceQuotaListResponse](t, r.body).Items
	}

	all := quotas("")
	if len(all) < 10 || all[0].MyPerm != "" {
		t.Fatalf("quotas = %+v", all)
	}
	for i := 1; i < len(all); i++ {
		if a, b := all[i-1], all[i]; float64(a.UsedBytes)/float64(a.QuotaBytes) < float64(b.UsedBytes)/float64(b.QuotaBytes) {
			t.Fatalf("not sorted by ratio at %d", i)
		}
	}
	if got := quotas("?state=owner_disabled"); len(got) != 1 || got[0].ID != 66 || got[0].Owner.ID != 35 || got[0].OwnerUsername == "" {
		t.Fatalf("owner_disabled = %+v", got)
	}
	if got := quotas("?keyword=信息"); len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("keyword = %+v", got)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/quotas?state=bad", wq, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/quotas", ln, "", nil), http.StatusForbidden, protocol.CodeForbidden)

	// 调整容量：可以小于已用，之后上传报容量不足。
	setQuota := func(token string, body any) result {
		return call(t, srv, http.MethodPut, "/api/v1/spaces/3/quota", token, "", body)
	}
	if r := setQuota(wq, protocol.SpaceSetQuotaRequest{QuotaBytes: 100}); r.status != http.StatusOK ||
		decode[protocol.Space](t, r.body).QuotaBytes != 100 || strings.Contains(string(r.body), "my_perm") {
		t.Fatalf("set quota = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/spaces/3/files", tk["IT0012"], "", protocol.SpaceAddFileRequest{FileID: 5203}),
		http.StatusConflict, protocol.CodeSpaceQuotaExceeded)
	apiErr(t, setQuota(wq, protocol.SpaceSetQuotaRequest{QuotaBytes: -1}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, setQuota(wq, map[string]any{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, setQuota(ln, protocol.SpaceSetQuotaRequest{QuotaBytes: 1}), http.StatusForbidden, protocol.CodeForbidden)

	// 删除空间：只能删不是 active 的。
	e := apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/spaces/3", wq, "", nil), http.StatusConflict, protocol.CodeConflict)
	if e.Details["state"] != protocol.SpaceStateActive {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/spaces/66", ln, "", nil), http.StatusForbidden, protocol.CodeForbidden)
	if r := call(t, srv, http.MethodDelete, "/api/v1/spaces/66", wq, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodDelete, "/api/v1/spaces/66", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	s.mu.Lock()
	_, kept := s.files[6041]
	s.mu.Unlock()
	if kept || len(quotas("?state=owner_disabled")) != 0 {
		t.Fatal("space 66 should be gone")
	}

	// 群解散后：原群主只读，其他成员看不到；系统管理员可以删除。
	s.mu.Lock()
	delete(s.convs, 1101)
	s.mu.Unlock()
	r := call(t, srv, http.MethodGet, "/api/v1/spaces/12", wq, "", nil)
	if sp := decode[protocol.Space](t, r.body); r.status != http.StatusOK || sp.State != protocol.SpaceStateGroupDissolved ||
		sp.MyPerm != protocol.SpacePermReadOnly || sp.Name != "项目周会群空间" {
		t.Fatalf("dissolved = %d %s", r.status, r.body)
	}
	if got := spaceEntriesOf(t, srv, wq, 12, ""); got.MyPerm != protocol.SpacePermReadOnly || len(spaceNoKB(got.Items)) != 2 {
		t.Fatalf("dissolved entries = %+v", got)
	}
	apiErr(t, spaceMkdir(t, srv, wq, 12, 0, "x"), http.StatusForbidden, protocol.CodeSpaceReadOnly)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/12", tk["IT0012"], "", nil), http.StatusNotFound, protocol.CodeNotFound)
	if r := call(t, srv, http.MethodDelete, "/api/v1/spaces/12", wq, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("delete dissolved = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/6020", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
}

func TestSpaceRecent(t *testing.T) {
	_, srv := newTestServer(t)
	zw := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	recent := func(query string) []protocol.SpaceRecentItem {
		r := call(t, srv, http.MethodGet, "/api/v1/spaces/recent"+query, zw, "", nil)
		if r.status != http.StatusOK {
			t.Fatalf("recent%s = %d %s", query, r.status, r.body)
		}
		return decode[protocol.SpaceRecentResponse](t, r.body).Items
	}
	var items []protocol.SpaceRecentItem
	for _, it := range recent("?limit=50") {
		if it.Entry.ID < 5600 || it.Entry.ID > 5699 { // AI 知识库示例文件，见 spaceNoKB
			items = append(items, it)
		}
	}
	if len(items) != 7 || items[0].Entry.ID != 1206 || items[0].SpaceName != "王强的个人空间" || items[1].Entry.ID != 953 {
		t.Fatalf("recent = %+v", items)
	}
	for i, it := range items {
		if it.Entry.Kind != protocol.SpaceEntryFile || it.Entry.ID == 907 || it.Entry.ID == 1202 ||
			(i > 0 && it.Entry.UpdatedAt.After(items[i-1].Entry.UpdatedAt)) {
			t.Fatalf("recent[%d] = %+v", i, it)
		}
	}
	if items = recent("?limit=2"); len(items) != 2 {
		t.Fatalf("limit = %d", len(items))
	}
	for _, q := range []string{"?limit=0", "?limit=51", "?limit=x"} {
		apiErr(t, call(t, srv, http.MethodGet, "/api/v1/spaces/recent"+q, zw, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
}

func TestSpaceAdoptAndAccessFuncs(t *testing.T) {
	// 模拟其他模块（如 AI 知识库）在 seed 里放进空间的文件（用 5691 起的 ID，避开 AI 模块的 5601～5611）：登记到空间根目录，同名时自动改名。
	s, srv := newTestServer(t, func(s *Server) {
		at := time.Now().Add(-time.Hour)
		s.addFile(5691, "运维手册.pdf", protocol.FilePurposeSpace, protocol.SenderUser, 21, 0, 3, samplePDF("ops manual"), at)
		s.addFile(5692, "产品需求文档.docx", protocol.FilePurposeSpace, protocol.SenderUser, 21, 0, 3, []byte("kb"), at)
		s.addFile(5693, "值班安排.txt", protocol.FilePurposeSpace, protocol.SenderUser, 9, 0, 40, []byte("duty"), at)
		s.addFile(5694, "孤立.txt", protocol.FilePurposeSpace, protocol.SenderUser, 9, 0, 9999, []byte("orphan"), at)
	})
	tk := spaceTokens(t, srv, "IT0021", "IT0012", "BG0041")
	root := spaceEntriesOf(t, srv, tk["IT0021"], 3, "?sort=name")
	names := map[int64]string{}
	for _, e := range root.Items {
		names[e.ID] = e.Name
	}
	if names[5691] != "运维手册.pdf" || names[5692] != "产品需求文档 (1).docx" || names[902] != "产品需求文档.docx" {
		t.Fatalf("adopted = %v", names)
	}
	if got := spaceEntriesOf(t, srv, tk["IT0021"], 40, ""); !slices.Contains(spaceIDsOf(got.Items), 5693) {
		t.Fatalf("personal = %v", spaceIDsOf(got.Items))
	}
	if r := call(t, srv, http.MethodGet, "/api/v1/files/5691", tk["IT0012"], "", nil); r.status != http.StatusOK {
		t.Fatalf("member access = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/5691", tk["BG0041"], "", nil), http.StatusNotFound, protocol.CodeNotFound)

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range []struct {
		user, space int64
		want        bool
	}{
		{17, 3, true}, {19, 3, true}, {21, 33, true}, {9, 12, true}, {9, 40, true},
		{41, 3, false}, {17, 40, false}, {35, 3, false}, {9, 66, false}, {9, 9999, false}, {9999, 3, false},
	} {
		if got := s.spaceCanRead(c.user, c.space); got != c.want {
			t.Errorf("spaceCanRead(%d, %d) = %v", c.user, c.space, got)
		}
	}
	for _, c := range []struct {
		user, file int64
		want       bool
	}{
		{17, 5691, true}, {17, 6004, true}, {17, 6032, true}, {9, 6040, true}, {9, 5694, true},
		{41, 5691, false}, {17, 6031, false}, {21, 6011, false}, {9, 5200, false}, {17, 5694, false}, {9, 99999, false},
	} {
		if got := s.spaceFileAccess(c.user, c.file); got != c.want {
			t.Errorf("spaceFileAccess(%d, %d) = %v", c.user, c.file, got)
		}
	}
}

// 名称的次序和真实实现（internal/space 的 TestEntriesByPinyin）一样。
func TestSpaceSortByPinyin(t *testing.T) {
	s, _ := newTestServer(t)
	want := []string{"报告.docx", "报告2.docx", "Beta.txt", "采购.docx", "第10章.docx", "第2章.docx", "反感.docx", "方案.docx", "zz.txt", "（一）.txt"}
	var list []*spaceEntry
	for i := range want {
		list = append(list, &spaceEntry{id: int64(i), kind: protocol.SpaceEntryFile, name: want[len(want)-1-i]})
	}
	s.spaceSortEntries(list, protocol.SpaceSortName, "")
	var got []string
	for _, e := range list {
		got = append(got, e.name)
	}
	if !slices.Equal(got, want) {
		t.Errorf("次序 = %v，应为 %v", got, want)
	}
}
