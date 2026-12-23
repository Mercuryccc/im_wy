package stub

// 文件库：docs/api/http/spaces.md 的接口桩。空间、目录项、历史版本、共享、回收站、配额都在内存里真实生效；
// 文件内容是 s.files 里用途为 space 的文件记录，上传、下载、预览走 files.go。

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/org"
	"im/server/internal/protocol"
)

const (
	spaceModName       = "space"
	spaceDeptQuota     = 200 << 30 // 部门空间默认 200 GB
	spaceGroupQuota    = 20 << 30  // 群空间默认 20 GB
	spacePersonalQuota = 5 << 30   // 个人空间默认 5 GB
	spaceTrashKeep     = 30 * 24 * time.Hour
	spaceMaxVersions   = 20
	spaceMaxShares     = 100
	spaceMaxDepth      = 20
	spaceNameMax       = 128
	spaceRecentDefault = 10
	spaceRecentMax     = 50
	spacePersonalBase  = 31 // 个人空间 ID = 用户 ID + 31（与 AI 模块的知识库示例数据约定），被占用时另取新 ID
)

var (
	spaceKinds  = []string{protocol.SpaceKindDept, protocol.SpaceKindGroup, protocol.SpaceKindPersonal}
	spaceStates = []string{protocol.SpaceStateActive, protocol.SpaceStateGroupDissolved, protocol.SpaceStateOwnerDisabled,
		protocol.SpaceStateDeptDeleted}
)

func init() {
	registerModule(module{name: spaceModName, seed: spaceSeed, routes: spaceRoutes})
}

func spaceRoutes(s *Server, _, authed *gin.RouterGroup) {
	const g = "/api/v1/spaces"
	authed.GET(g, s.spaceH(s.spaceList))
	authed.POST(g, s.spaceH(s.spaceOpen))
	authed.GET(g+"/recent", s.spaceH(s.spaceRecent))
	authed.GET(g+"/shared-with-me", s.spaceH(s.spaceSharedWithMe))
	authed.GET(g+"/quotas", s.spaceH(s.spaceQuotas))
	authed.GET(g+"/:space_id", s.spaceH(s.spaceGet))
	authed.DELETE(g+"/:space_id", s.spaceH(s.spaceDeleteSpace))
	authed.PUT(g+"/:space_id/quota", s.spaceH(s.spaceSetQuota))
	authed.GET(g+"/:space_id/entries", s.spaceH(s.spaceEntries))
	authed.GET(g+"/:space_id/entries/:entry_id", s.spaceH(s.spaceEntryDetail))
	authed.PATCH(g+"/:space_id/entries/:entry_id", s.spaceH(s.spaceRename))
	authed.DELETE(g+"/:space_id/entries/:entry_id", s.spaceH(s.spaceDelete))
	authed.POST(g+"/:space_id/entries/:entry_id/move", s.spaceH(s.spaceMove))
	authed.GET(g+"/:space_id/entries/:entry_id/versions", s.spaceH(s.spaceVersions))
	authed.POST(g+"/:space_id/entries/:entry_id/versions/:version/restore", s.spaceH(s.spaceRestoreVersion))
	authed.GET(g+"/:space_id/entries/:entry_id/shares", s.spaceH(s.spaceShares))
	authed.PUT(g+"/:space_id/entries/:entry_id/shares", s.spaceH(s.spaceSetShares))
	authed.POST(g+"/:space_id/dirs", s.spaceH(s.spaceMkdir))
	authed.POST(g+"/:space_id/files", s.spaceH(s.spaceAddFile))
	authed.GET(g+"/:space_id/trash", s.spaceH(s.spaceTrash))
	authed.DELETE(g+"/:space_id/trash", s.spaceH(s.spaceEmptyTrash))
	authed.POST(g+"/:space_id/trash/:entry_id/restore", s.spaceH(s.spaceRestore))
	authed.DELETE(g+"/:space_id/trash/:entry_id", s.spaceH(s.spacePurge))
	authed.GET(g+"/:space_id/members", s.spaceH(s.spaceMembers))
	authed.PATCH(g+"/:space_id/members/:user_id", s.spaceH(s.spaceSetMember))
}

// spaceH 把业务函数包成处理函数：业务函数返回状态码、响应体（为 nil 时只写状态码）和错误。
func (s *Server) spaceH(fn func(c *gin.Context, u *user) (int, any, *apiError)) gin.HandlerFunc {
	return func(c *gin.Context) {
		s.spaceAdopt()
		status, v, e := fn(c, s.curUser(c))
		reply(c, status, v, e)
	}
}

type spaceRec struct {
	id        int64
	kind      string
	name      string // 由部门名、群名、姓名生成；部门、群不在了时保留最后的名称
	deptID    int64
	convID    int64
	ownerID   int64 // 个人空间的主人；群空间是最近一次看到的群主，群解散后他保留只读
	quota     int64
	createdAt time.Time
	readonly  map[int64]bool // 部门空间、群空间里被设为只读的成员；退群、调离后保留
}

type spaceEntry struct {
	id         int64
	spaceID    int64
	parentID   int64 // 0 是根目录
	kind       string
	name       string
	versions   []spaceVer // 只有文件有，最后一个是当前版本
	updatedBy  int64
	updatedAt  time.Time
	trashed    bool // 被直接删除、出现在回收站列表里；随目录一起删除的内容不单独标记
	deletedBy  int64
	deletedAt  time.Time
	origParent int64
	origPath   string
	shares     []*spaceShare // 只有个人空间的目录有
}

type spaceVer struct {
	version      int
	fileID       int64
	createdBy    int64
	createdAt    time.Time
	restoredFrom int
}

type spaceShare struct {
	userID   int64
	perm     string
	sharedAt time.Time
}

type spaceState struct {
	spaces   map[int64]*spaceRec
	entries  map[int64]*spaceEntry
	personal map[int64]int64 // 用户 ID → 个人空间 ID
}

// spaceSt 返回文件库模块的状态。调用方持有 mu。
func (s *Server) spaceSt() *spaceState {
	st := modState[spaceState](s, spaceModName)
	if st.spaces == nil {
		st.spaces, st.entries, st.personal = map[int64]*spaceRec{}, map[int64]*spaceEntry{}, map[int64]int64{}
	}
	return st
}

func (s *Server) spaceNow() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

// ---- 示例数据 ----

// spaceSeed 装入示例空间：全部部门的部门空间，项目周会群空间，王强、李娜、陈静（已停用）的个人空间，
// 各有几个目录和文件，与 docs/api/stub.md「文件库」一致。
func spaceSeed(s *Server) {
	st := s.spaceSt()
	now := s.now().UTC().Truncate(time.Minute)
	day := 24 * time.Hour
	created := now.Add(-30 * day)
	for _, id := range []int64{1, 3, 4, 7, 32, 33} { // 示例部门的空间 ID 与部门 ID 相同
		if s.depts[id] != nil {
			s.spaceAdd(&spaceRec{id: id, kind: protocol.SpaceKindDept, deptID: id, quota: spaceDeptQuota, createdAt: created})
		}
	}
	s.spaceAdd(&spaceRec{id: 12, kind: protocol.SpaceKindGroup, convID: 1101, ownerID: 9, quota: spaceGroupQuota, createdAt: created.Add(10 * day)})
	for _, uid := range []int64{9, 21, 35} { // 王强 40、李娜 52、陈静 66
		s.spaceAdd(&spaceRec{id: uid + spacePersonalBase, kind: protocol.SpaceKindPersonal, ownerID: uid, quota: spacePersonalQuota, createdAt: created})
		st.personal[uid] = uid + spacePersonalBase
	}
	if sp := st.spaces[3]; sp != nil {
		sp.readonly[19] = true // 吴昊在信息技术部空间是只读成员
	}

	office := func(name string) []byte {
		return []byte("接口桩示例文件：" + name + "。这不是真正的 Office 文件，只用于联调文件库。\n")
	}
	ver := func(fileID int64, name string, by, spaceID int64, data []byte, at time.Time) spaceVer {
		s.addFile(fileID, name, protocol.FilePurposeSpace, protocol.SenderUser, by, 0, spaceID, data, at)
		return spaceVer{fileID: fileID, createdBy: by, createdAt: at}
	}
	dir := func(id, spaceID, parent int64, name string, by int64, at time.Time) *spaceEntry {
		e := &spaceEntry{id: id, spaceID: spaceID, parentID: parent, kind: protocol.SpaceEntryDir, name: name, updatedBy: by, updatedAt: at}
		st.entries[id] = e
		return e
	}
	doc := func(id, spaceID, parent int64, vers ...spaceVer) *spaceEntry {
		for i := range vers {
			vers[i].version = i + 1
		}
		cur := vers[len(vers)-1]
		e := &spaceEntry{id: id, spaceID: spaceID, parentID: parent, kind: protocol.SpaceEntryFile, name: s.files[cur.fileID].info.Name,
			versions: vers, updatedBy: cur.createdBy, updatedAt: cur.createdAt}
		st.entries[id] = e
		return e
	}

	// 信息技术部空间（3）：李娜是空间管理员，吴昊只读，其他成员读写；回收站里有一个文件。
	dir(880, 3, 0, "技术方案", 17, now.Add(-3*day))
	doc(901, 3, 880,
		ver(6004, "技术设计初稿.docx", 21, 3, office("技术设计初稿.docx"), now.Add(-10*day)),
		ver(6003, "V1 技术设计.docx", 17, 3, office("V1 技术设计.docx（第 2 版）"), now.Add(-6*day)),
		ver(6001, "V1 技术设计.docx", 17, 3, office("V1 技术设计.docx（第 3 版）"), now.Add(-3*day)))
	dir(881, 3, 880, "2026", 17, now.Add(-5*day))
	doc(906, 3, 881, ver(6005, "机房巡检表.xlsx", 17, 3, office("机房巡检表.xlsx"), now.Add(-5*day)))
	dir(884, 3, 0, "规章制度", 21, now.Add(-20*day))
	doc(902, 3, 0, ver(6002, "产品需求文档.docx", 21, 3, office("产品需求文档.docx"), now.Add(-4*day)))
	doc(905, 3, 0, ver(6010, "网络拓扑.pdf", 21, 3, samplePDF("Network topology v2 (stub)"), now.Add(-4*day-2*time.Hour)))
	old := doc(907, 3, 0, ver(6011, "旧版拓扑.png", 21, 3, samplePNG(320, 240), now.Add(-12*day)))
	old.trashed, old.deletedBy, old.deletedAt = true, 21, now.Add(-2*day)

	// 项目周会群空间（12）：群主王强是空间管理员。
	dir(950, 12, 0, "会议纪要", 9, now.Add(-7*day))
	doc(951, 12, 950, ver(6020, "第 1 次周会纪要.txt", 9, 12,
		[]byte("项目周会纪要：\n1. 降级模式方案评审通过。\n2. 下周完成接口桩联调。\n"), now.Add(-7*day)))
	doc(953, 12, 0, ver(6021, "现场照片.png", 17, 12, samplePNG(800, 600), now.Add(-day)))

	// 王强的个人空间（40）：“交接资料”共享给张伟，只能查看。
	dir(1201, 40, 0, "我的文档", 9, now.Add(-9*day))
	doc(1202, 40, 1201, ver(6030, "工作笔记.md", 9, 40, []byte("# 工作笔记\n\n- 12 月 21 日起试点新聊天工作台\n"), now.Add(-9*day)))
	doc(1204, 40, 0, ver(6031, "截图 1215.png", 9, 40, samplePNG(320, 200), now.Add(-3*day)))
	handover := dir(1205, 40, 0, "交接资料", 9, now.Add(-day))
	handover.shares = []*spaceShare{{userID: 17, perm: protocol.SpaceSharePermView, sharedAt: now.Add(-day)}}
	doc(1206, 40, 1205, ver(6032, "交接清单.txt", 9, 40, []byte("交接清单：服务器账号、机房钥匙、备份计划。\n"), now.Add(-day)))

	// 李娜的个人空间（52）：“试点资料”共享给王强，可以编辑。
	pilot := dir(1203, 52, 0, "试点资料", 21, now.Add(-2*day))
	pilot.shares = []*spaceShare{{userID: 9, perm: protocol.SpaceSharePermEdit, sharedAt: now.Add(-2 * day)}}
	doc(1207, 52, 1203, ver(6040, "试点名单.xlsx", 21, 52, office("试点名单.xlsx"), now.Add(-2*day)))
	dir(1208, 52, 1203, "反馈", 21, now.Add(-2*day))

	// 陈静的个人空间（66）：主人已停用，状态为 owner_disabled，供系统管理员测试删除无人管理的空间。
	doc(1209, 66, 0, ver(6041, "离职交接.docx", 35, 66, office("离职交接.docx"), now.Add(-15*day)))

	s.spaceAdopt() // 其他模块的 seed 若已先运行，把它们放进空间的文件登记到根目录
}

func (s *Server) spaceAdd(sp *spaceRec) {
	if sp.readonly == nil {
		sp.readonly = map[int64]bool{}
	}
	s.spaceSt().spaces[sp.id] = sp
	s.spaceSync(sp)
}

// spaceEnsure 为还没有空间的部门补建部门空间（新建部门时自动创建）；u 不为 nil 时为他建个人空间（首次使用时建立）。
func (s *Server) spaceEnsure(u *user) {
	st := s.spaceSt()
	has := map[int64]bool{}
	for _, sp := range st.spaces {
		if sp.kind == protocol.SpaceKindDept {
			has[sp.deptID] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(s.depts)) {
		if !has[id] {
			s.spaceAdd(&spaceRec{id: s.spaceFreeID(id), kind: protocol.SpaceKindDept, deptID: id, quota: spaceDeptQuota, createdAt: s.spaceNow()})
		}
	}
	if u != nil && st.spaces[st.personal[u.id]] == nil {
		sp := &spaceRec{id: s.spaceFreeID(u.id + spacePersonalBase), kind: protocol.SpaceKindPersonal, ownerID: u.id,
			quota: spacePersonalQuota, createdAt: s.spaceNow()}
		s.spaceAdd(sp)
		st.personal[u.id] = sp.id
	}
}

// spaceFreeID 返回约定的空间 ID（部门空间用部门 ID，个人空间用用户 ID + 31）；已被占用时另取新 ID。
func (s *Server) spaceFreeID(want int64) int64 {
	if s.spaceSt().spaces[want] == nil {
		return want
	}
	return s.newID()
}

// spaceAdopt 把其他模块示例数据里放进空间的文件（purpose 为 space、ID 不超过 100000、还没登记到任何目录）登记到该空间的根目录。
// 各模块 seed 的顺序不定，所以本模块的 seed 结束时和每次访问文件库前都调一次。目录项 ID 用文件 ID（被占用时另取新 ID）。
func (s *Server) spaceAdopt() {
	st := s.spaceSt()
	used := map[int64]bool{}
	for _, e := range st.entries {
		for _, v := range e.versions {
			used[v.fileID] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(s.files)) {
		f := s.files[id]
		sp := st.spaces[f.info.SpaceID]
		if id > fileSeedMaxID || used[id] || f.info.Purpose != protocol.FilePurposeSpace || sp == nil {
			continue
		}
		name, problem := spaceCleanName(f.info.Name)
		if problem != "" {
			name = fmt.Sprintf("文件 %d", id)
		}
		name = s.spaceFreeName(sp.id, 0, name, false)
		f.info.Name, f.info.Mime = name, mimeOf(name)
		var by int64
		if f.info.UploaderKind == protocol.SenderUser {
			by = f.info.UploaderID
		}
		eid := id
		if st.entries[eid] != nil {
			eid = s.newID()
		}
		at := f.info.CreatedAt.UTC().Truncate(time.Millisecond)
		st.entries[eid] = &spaceEntry{id: eid, spaceID: sp.id, kind: protocol.SpaceEntryFile, name: name,
			versions: []spaceVer{{version: 1, fileID: id, createdBy: by, createdAt: at}}, updatedBy: by, updatedAt: at}
	}
}

// spaceAll 返回全部空间，按 ID 升序。
func (s *Server) spaceAll() []*spaceRec {
	st := s.spaceSt()
	all := make([]*spaceRec, 0, len(st.spaces))
	for _, sp := range st.spaces {
		all = append(all, sp)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].id < all[j].id })
	return all
}

// ---- 空间状态与权限 ----

// spaceSync 按部门、群、人员的当前数据更新空间名称和群主，返回空间状态。
func (s *Server) spaceSync(sp *spaceRec) string {
	switch sp.kind {
	case protocol.SpaceKindDept:
		d := s.depts[sp.deptID]
		if d == nil {
			return protocol.SpaceStateDeptDeleted
		}
		sp.name = d.name + "空间"
	case protocol.SpaceKindGroup:
		cv := s.convs[sp.convID]
		if cv == nil || cv.dissolved {
			return protocol.SpaceStateGroupDissolved
		}
		sp.name, sp.ownerID = cv.name+"群空间", cv.ownerID
	case protocol.SpaceKindPersonal:
		u := s.users[sp.ownerID]
		if u == nil {
			return protocol.SpaceStateOwnerDisabled
		}
		sp.name = u.name + "的个人空间"
		if u.disabled {
			return protocol.SpaceStateOwnerDisabled
		}
	}
	return protocol.SpaceStateActive
}

// spacePerm 是 u 对整个空间的权限（不含共享）：admin、readwrite、readonly；没有权限时为空。
// 系统管理员在这里没有额外权限。
func (s *Server) spacePerm(sp *spaceRec, u *user) string {
	switch s.spaceSync(sp) {
	case protocol.SpaceStateActive:
	case protocol.SpaceStateGroupDissolved:
		if u.id == sp.ownerID {
			return protocol.SpacePermReadOnly
		}
		return ""
	default:
		return ""
	}
	member := false
	switch sp.kind {
	case protocol.SpaceKindDept:
		if slices.Contains(s.adminDepts(u), sp.deptID) {
			return protocol.SpacePermAdmin
		}
		member = !u.disabled && inDepts(u, s.subDepts(sp.deptID))
	case protocol.SpaceKindGroup:
		cv := s.convs[sp.convID]
		m := cv.members[u.id]
		member = m != nil && convActive(m)
		if member && cv.ownerID == u.id {
			return protocol.SpacePermAdmin
		}
	case protocol.SpaceKindPersonal:
		if sp.ownerID == u.id {
			return protocol.SpacePermAdmin
		}
	}
	switch {
	case !member:
		return ""
	case sp.readonly[u.id]:
		return protocol.SpacePermReadOnly
	}
	return protocol.SpacePermReadWrite
}

// spaceEntryPerm 返回 u 对目录项 e（nil 表示根目录）的权限，以及被共享的人看到的最外层共享文件夹（其他情况为 nil）。
// 嵌套共享时取较大的权限。
func (s *Server) spaceEntryPerm(sp *spaceRec, e *spaceEntry, u *user) (string, *spaceEntry) {
	if p := s.spacePerm(sp, u); p != "" {
		return p, nil
	}
	if sp.kind != protocol.SpaceKindPersonal || s.spaceSync(sp) != protocol.SpaceStateActive {
		return "", nil
	}
	st := s.spaceSt()
	perm := ""
	var root *spaceEntry
	for x := e; x != nil; x = st.entries[x.parentID] {
		for _, sh := range x.shares {
			if sh.userID == u.id {
				if perm != protocol.SpaceSharePermEdit {
					perm = sh.perm
				}
				root = x
			}
		}
	}
	return perm, root
}

func spaceWritable(perm string) bool {
	return perm == protocol.SpacePermAdmin || perm == protocol.SpacePermReadWrite || perm == protocol.SpaceSharePermEdit
}

// spaceSharedTo 判断 e 本身是不是共享给了 userID 的文件夹。
func spaceSharedTo(e *spaceEntry, userID int64) bool {
	for _, sh := range e.shares {
		if sh.userID == userID {
			return true
		}
	}
	return false
}

// spaceAccessors 返回能访问整个空间的人（成员、空间管理员、个人空间的主人、群解散后的原群主），按 ID 升序。
func (s *Server) spaceAccessors(sp *spaceRec) []int64 {
	var ids []int64
	for _, u := range s.sortedUsers() {
		if s.spacePerm(sp, u) != "" {
			ids = append(ids, u.id)
		}
	}
	return ids
}

func spaceNotFound() *apiError {
	return notFoundMsg("空间或目录不存在，或你无权访问")
}

func spaceReadonly() *apiError {
	return fail(http.StatusForbidden, protocol.CodeSpaceReadOnly, "你在这里只有只读权限", nil)
}

// ---- 目录项 ----

// spaceChildren 返回目录 parentID 的直接下级，按 ID 升序；withTrashed 为 false 时不含回收站里的。
func (s *Server) spaceChildren(spaceID, parentID int64, withTrashed bool) []*spaceEntry {
	var out []*spaceEntry
	for _, e := range s.spaceSt().entries {
		if e.spaceID == spaceID && e.parentID == parentID && (withTrashed || !e.trashed) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// spaceSubtree 返回 e 和它的全部下级（含回收站里的）。
func (s *Server) spaceSubtree(e *spaceEntry) []*spaceEntry {
	out := []*spaceEntry{e}
	for i := 0; i < len(out); i++ {
		if out[i].kind == protocol.SpaceEntryDir {
			out = append(out, s.spaceChildren(e.spaceID, out[i].id, true)...)
		}
	}
	return out
}

// spaceInTrash 判断目录项本身或某一级上级在回收站里。
func (s *Server) spaceInTrash(e *spaceEntry) bool {
	st := s.spaceSt()
	for x := e; x != nil; x = st.entries[x.parentID] {
		if x.trashed {
			return true
		}
	}
	return false
}

// spaceIsUnder 判断目录 id 是 anc 本身或在 anc 下面。
func (s *Server) spaceIsUnder(id, anc int64) bool {
	st := s.spaceSt()
	for x := st.entries[id]; x != nil; x = st.entries[x.parentID] {
		if x.id == anc {
			return true
		}
	}
	return false
}

// spaceDepth 是目录 id 的层级：根目录为 0，根目录下第一级为 1。
func (s *Server) spaceDepth(id int64) int {
	st := s.spaceSt()
	n := 0
	for x := st.entries[id]; x != nil; x = st.entries[x.parentID] {
		n++
	}
	return n
}

// spaceDirHeight 是以 e 为根的目录层数：文件为 0，没有下级目录的目录为 1。
func (s *Server) spaceDirHeight(e *spaceEntry) int {
	if e.kind != protocol.SpaceEntryDir {
		return 0
	}
	h := 0
	for _, x := range s.spaceChildren(e.spaceID, e.id, false) {
		h = max(h, s.spaceDirHeight(x))
	}
	return h + 1
}

func (s *Server) spaceCurFile(e *spaceEntry) *fileRec {
	if len(e.versions) == 0 {
		return nil
	}
	return s.files[e.versions[len(e.versions)-1].fileID]
}

func (s *Server) spaceEntrySize(e *spaceEntry) int64 {
	if f := s.spaceCurFile(e); f != nil {
		return f.info.Size
	}
	return 0
}

// spaceUsed 是空间里全部文件之和，含历史版本和回收站里的。
func (s *Server) spaceUsed(sp *spaceRec) int64 {
	var n int64
	for _, e := range s.spaceSt().entries {
		if e.spaceID != sp.id {
			continue
		}
		for _, v := range e.versions {
			if f := s.files[v.fileID]; f != nil {
				n += f.info.Size
			}
		}
	}
	return n
}

// spaceEntryOfFile 找引用这个文件记录的目录项（当前版本或历史版本）；还没登记时返回 nil。
func (s *Server) spaceEntryOfFile(fileID int64) *spaceEntry {
	for _, e := range s.spaceSt().entries {
		for _, v := range e.versions {
			if v.fileID == fileID {
				return e
			}
		}
	}
	return nil
}

func (s *Server) spaceFileRef(fileID int64) protocol.FileRef {
	ref := protocol.FileRef{ID: fileID}
	if f := s.files[fileID]; f != nil {
		ref.Name, ref.Size, ref.Mime = f.info.Name, f.info.Size, f.info.Mime
	}
	return ref
}

// spaceEntryView 是目录项对象（不带 path、my_perm、link）。
func (s *Server) spaceEntryView(sp *spaceRec, e *spaceEntry, u *user) protocol.SpaceEntry {
	v := protocol.SpaceEntry{ID: e.id, SpaceID: e.spaceID, ParentID: e.parentID, Kind: e.kind, Name: e.name,
		UpdatedBy: s.userRef(e.updatedBy), UpdatedAt: e.updatedAt}
	if e.kind == protocol.SpaceEntryFile {
		cur := e.versions[len(e.versions)-1]
		ref := s.spaceFileRef(cur.fileID)
		v.File, v.Version = &ref, cur.version
		return v
	}
	for _, x := range s.spaceChildren(e.spaceID, e.id, false) {
		if x.kind == protocol.SpaceEntryDir {
			v.DirCount++
		} else {
			v.FileCount++
		}
	}
	if sp.kind == protocol.SpaceKindPersonal && sp.ownerID == u.id {
		v.ShareCount = len(e.shares)
	}
	return v
}

// spacePath 返回从根目录下第一级到 e（含）的各级目录；stop 不为 nil 时从 stop 开始（被共享的人）。
func (s *Server) spacePath(e, stop *spaceEntry) []protocol.SpacePathItem {
	st := s.spaceSt()
	items := []protocol.SpacePathItem{}
	for x := e; x != nil; x = st.entries[x.parentID] {
		items = append(items, protocol.SpacePathItem{ID: x.id, Name: x.name})
		if stop != nil && x.id == stop.id {
			break
		}
	}
	slices.Reverse(items)
	return items
}

func (s *Server) spacePathString(dirID int64) string {
	var names []string
	for _, p := range s.spacePath(s.spaceSt().entries[dirID], nil) {
		names = append(names, p.Name)
	}
	return strings.Join(names, " / ")
}

// spaceCleanName 去掉首尾空白后按名称规则检查：1～128 字，不含 / \ : * ? " < > | 和控制字符，不能是 . 或 ..。
func spaceCleanName(name string) (string, string) {
	n := strings.TrimSpace(name)
	if n == "." || n == ".." {
		return n, "invalid"
	}
	return n, fileNameProblem(n, spaceNameMax)
}

// spaceSameName 返回目录 parentID 下与 name 同名（不区分大小写）的目录项，except 除外。
func (s *Server) spaceSameName(spaceID, parentID int64, name string, except int64) *spaceEntry {
	for _, x := range s.spaceChildren(spaceID, parentID, false) {
		if x.id != except && strings.EqualFold(x.name, name) {
			return x
		}
	}
	return nil
}

// spaceFreeName 返回目录 parentID 下不重名的名称：name 本身，或“技术方案 (1)”“报告 (1).docx”。
func (s *Server) spaceFreeName(spaceID, parentID int64, name string, isDir bool) string {
	base, ext := name, ""
	if !isDir {
		ext = path.Ext(name)
		base = strings.TrimSuffix(name, ext)
	}
	free := name
	for i := 1; s.spaceSameName(spaceID, parentID, free, 0) != nil; i++ {
		free = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
	return free
}

// spaceNameTaken 是 space_name_exists，带服务端建议的新名称。
func (s *Server) spaceNameTaken(spaceID, parentID int64, name string, isDir bool) *apiError {
	return fail(http.StatusConflict, protocol.CodeSpaceNameExists, "这个目录里已有同名的文件或目录",
		details(protocol.SpaceNameExistsDetails{SuggestedName: s.spaceFreeName(spaceID, parentID, name, isDir)}))
}

// spaceQuotaErr 检查剩余容量够不够放 need 字节。
func (s *Server) spaceQuotaErr(sp *spaceRec, need int64) *apiError {
	used := s.spaceUsed(sp)
	if used+need <= sp.quota {
		return nil
	}
	return fail(http.StatusConflict, protocol.CodeSpaceQuotaExceeded, "空间剩余容量不足",
		details(protocol.SpaceQuotaExceededDetails{QuotaBytes: sp.quota, UsedBytes: used, NeedBytes: need}))
}

// spaceTouch 记下目录的修改（直接下级的增减和改名）；根目录不记。
func (s *Server) spaceTouch(dirID int64, u *user, at time.Time) {
	if d := s.spaceSt().entries[dirID]; d != nil {
		d.updatedBy, d.updatedAt = u.id, at
	}
}

// spaceAddVersion 为文件追加一个版本；超过 20 个时删除最早的版本和它的文件记录。
func (s *Server) spaceAddVersion(e *spaceEntry, fileID, by int64, at time.Time, from int) {
	next := e.versions[len(e.versions)-1].version + 1
	e.versions = append(e.versions, spaceVer{version: next, fileID: fileID, createdBy: by, createdAt: at, restoredFrom: from})
	for len(e.versions) > spaceMaxVersions {
		delete(s.files, e.versions[0].fileID)
		e.versions = e.versions[1:]
	}
	e.updatedBy, e.updatedAt = by, at
}

// spacePurgeEntry 彻底删除 e 和它的全部下级、全部版本的文件记录，返回腾出的字节数。
func (s *Server) spacePurgeEntry(e *spaceEntry) int64 {
	st := s.spaceSt()
	var freed int64
	for _, x := range s.spaceSubtree(e) {
		for _, v := range x.versions {
			if f := s.files[v.fileID]; f != nil {
				freed += f.info.Size
				delete(s.files, v.fileID)
			}
		}
		delete(st.entries, x.id)
	}
	return freed
}

// spaceDropShares 删除 e 和它的各级下级文件夹的共享，返回失去共享的人。
func (s *Server) spaceDropShares(e *spaceEntry) []int64 {
	var ids []int64
	for _, x := range s.spaceSubtree(e) {
		for _, sh := range x.shares {
			if !slices.Contains(ids, sh.userID) {
				ids = append(ids, sh.userID)
			}
		}
		x.shares = nil
	}
	slices.Sort(ids)
	return ids
}

// ---- 推送 ----

func (s *Server) spacePushUpdated(sp *spaceRec, userIDs []int64) {
	if len(userIDs) > 0 {
		s.pushEvent(userIDs, protocol.SpaceUpdatedEvent{Kind: protocol.EventSpaceUpdated, SpaceID: sp.id})
	}
}

// spacePushEntries 推 space_entries_changed 给能访问这些目录的人（含被共享了相关文件夹的人）。接口桩不合并 2 秒内的变化。
func (s *Server) spacePushEntries(sp *spaceRec, dirIDs ...int64) {
	st := s.spaceSt()
	var dirs []int64
	for _, d := range dirIDs {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	var to []int64
	for _, u := range s.sortedUsers() {
		for _, d := range dirs {
			e := st.entries[d]
			if d != 0 && e == nil {
				continue
			}
			if p, _ := s.spaceEntryPerm(sp, e, u); p != "" {
				to = append(to, u.id)
				break
			}
		}
	}
	if len(to) > 0 {
		s.pushEvent(to, protocol.SpaceEntriesChangedEvent{Kind: protocol.EventSpaceEntriesChanged, SpaceID: sp.id, DirIDs: dirs})
	}
}

// ---- 请求参数 ----

func spaceQuery(c *gin.Context, v any) *apiError {
	if err := c.ShouldBindQuery(v); err != nil {
		return invalidRequest(map[string]any{"query": "invalid"})
	}
	return nil
}

// spaceBody 读 JSON 请求体到 v，检查 required 里的字段都出现且不为 null；optional 为 true 时允许空请求体。
func spaceBody(c *gin.Context, v any, optional bool, required ...string) *apiError {
	raw, err := c.GetRawData()
	if err != nil {
		return badField("body", "unreadable")
	}
	if optional && len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, v) != nil || json.Unmarshal(raw, &m) != nil {
		return badField("body", "invalid_json")
	}
	fields := map[string]any{}
	for _, k := range required {
		if r, ok := m[k]; !ok || string(r) == "null" {
			fields[k] = "required"
		}
	}
	if len(fields) > 0 {
		return invalidRequest(fields)
	}
	return nil
}

// spaceOf 读路径参数 space_id 对应的空间（不检查权限）。
func (s *Server) spaceOf(c *gin.Context) (*spaceRec, *apiError) {
	id, e := pathID(c, "space_id")
	if e != nil {
		return nil, spaceNotFound()
	}
	sp := s.spaceSt().spaces[id]
	if sp == nil {
		return nil, spaceNotFound()
	}
	return sp, nil
}

// spaceDirAt 找本空间的目录 id（0 为根目录）：必须存在、不在回收站、u 能访问；返回目录、权限和共享根。
func (s *Server) spaceDirAt(sp *spaceRec, id int64, u *user) (*spaceEntry, string, *spaceEntry, *apiError) {
	var d *spaceEntry
	if id != 0 {
		d = s.spaceSt().entries[id]
		if d == nil || d.spaceID != sp.id || d.kind != protocol.SpaceEntryDir || s.spaceInTrash(d) {
			return nil, "", nil, spaceNotFound()
		}
	}
	perm, root := s.spaceEntryPerm(sp, d, u)
	if perm == "" {
		return nil, "", nil, spaceNotFound()
	}
	return d, perm, root, nil
}

// spaceEntryAt 读路径参数 entry_id：必须在这个空间、不在回收站、u 能访问；返回目录项、权限和共享根。
func (s *Server) spaceEntryAt(c *gin.Context, sp *spaceRec, u *user) (*spaceEntry, string, *spaceEntry, *apiError) {
	id, e := pathID(c, "entry_id")
	if e != nil {
		return nil, "", nil, spaceNotFound()
	}
	x := s.spaceSt().entries[id]
	if x == nil || x.spaceID != sp.id || s.spaceInTrash(x) {
		return nil, "", nil, spaceNotFound()
	}
	perm, root := s.spaceEntryPerm(sp, x, u)
	if perm == "" {
		return nil, "", nil, spaceNotFound()
	}
	return x, perm, root, nil
}

// ---- 给 files.go 用的检查 ----

// spaceUploadCheck 是创建、完成上传（purpose 为 space）时的检查：目录存在且不在回收站、u 有写权限、剩余容量够。
func (s *Server) spaceUploadCheck(u *user, spaceID, parentID, size int64) *apiError {
	s.spaceAdopt()
	sp := s.spaceSt().spaces[spaceID]
	if sp == nil {
		return spaceNotFound()
	}
	_, perm, _, e := s.spaceDirAt(sp, parentID, u)
	if e != nil {
		return e
	}
	if !spaceWritable(perm) {
		return spaceReadonly()
	}
	return s.spaceQuotaErr(sp, size)
}

// spaceFileCheck 判断 u 能否访问文件库文件（含历史版本）：还没登记到目录的只有上传人；
// 已登记的要求 u 能访问这个目录项，且它不在回收站里。
func (s *Server) spaceFileCheck(f *fileRec, u *user, own bool) *apiError {
	s.spaceAdopt()
	e := s.spaceEntryOfFile(f.info.ID)
	if e == nil {
		if own {
			return nil
		}
		return fileNotFound()
	}
	sp := s.spaceSt().spaces[e.spaceID]
	if sp == nil || s.spaceInTrash(e) {
		return fileNotFound()
	}
	if p, _ := s.spaceEntryPerm(sp, e, u); p == "" {
		return fileNotFound()
	}
	return nil
}

// ---- 给其他模块用的权限函数（调用方持有 mu）----

// spaceCanRead 判断 userID 能否读整个空间：成员、空间管理员、个人空间的主人、群解散后的原群主。
// 只被共享了个人空间里某个文件夹的人不算（按文件判断用 spaceFileAccess）；系统管理员没有额外权限；停用的人一律不能。
func (s *Server) spaceCanRead(userID, spaceID int64) bool {
	s.spaceAdopt()
	u, sp := s.users[userID], s.spaceSt().spaces[spaceID]
	return u != nil && !u.disabled && sp != nil && s.spacePerm(sp, u) != ""
}

// spaceFileAccess 判断 userID 能否下载、预览这个 purpose 为 space 的文件（含历史版本、共享给他的文件夹里的）；
// 规则与 GET /api/v1/files/{file_id} 相同。其他用途的文件返回 false。
func (s *Server) spaceFileAccess(userID, fileID int64) bool {
	u, f := s.users[userID], s.files[fileID]
	if u == nil || u.disabled || f == nil || f.info.Purpose != protocol.FilePurposeSpace {
		return false
	}
	own := f.info.UploaderKind == protocol.SenderUser && f.info.UploaderID == u.id
	return s.spaceFileCheck(f, u, own) == nil
}

// ---- 空间 ----

func (s *Server) spaceView(sp *spaceRec, u *user) protocol.Space {
	state := s.spaceSync(sp)
	v := protocol.Space{ID: sp.id, Kind: sp.kind, Name: sp.name, State: state, QuotaBytes: sp.quota,
		UsedBytes: s.spaceUsed(sp), CreatedAt: sp.createdAt}
	switch sp.kind {
	case protocol.SpaceKindDept:
		d := s.deptRef(sp.deptID)
		v.Dept = &d
		for _, m := range s.users {
			if !m.disabled && inDepts(m, s.subDepts(sp.deptID)) {
				v.MemberCount++
			}
		}
	case protocol.SpaceKindGroup:
		v.ConvID = sp.convID
		if cv := s.convs[sp.convID]; cv != nil {
			v.MemberCount = len(cv.members)
		}
	case protocol.SpaceKindPersonal:
		o := s.userRef(sp.ownerID)
		v.Owner, v.MemberCount = &o, 1
		if m := s.users[sp.ownerID]; m != nil && u == nil { // 系统管理员的容量列表
			v.OwnerUsername = m.username
		}
	}
	if u != nil {
		v.MyPerm = s.spacePerm(sp, u)
	}
	return v
}

func (s *Server) spaceList(c *gin.Context, u *user) (int, any, *apiError) {
	var q protocol.SpaceListQuery
	if e := spaceQuery(c, &q); e != nil {
		return 0, nil, e
	}
	if q.Kind != "" && !slices.Contains(spaceKinds, q.Kind) {
		return 0, nil, badField("kind", "invalid")
	}
	s.spaceEnsure(u)
	var deptOfConv int64 // 部门群的“群文件”是部门空间
	if cv := s.convs[q.ConvID]; cv != nil {
		deptOfConv = cv.deptID
	}
	ofConv := func(sp *spaceRec) bool {
		switch sp.kind {
		case protocol.SpaceKindGroup:
			return sp.convID == q.ConvID
		case protocol.SpaceKindDept:
			return deptOfConv != 0 && sp.deptID == deptOfConv
		}
		return false
	}
	items := []protocol.Space{}
	for _, sp := range s.spaceAll() {
		switch {
		case s.spacePerm(sp, u) == "",
			q.Kind != "" && sp.kind != q.Kind,
			q.DeptID != 0 && (sp.kind != protocol.SpaceKindDept || sp.deptID != q.DeptID),
			q.ConvID != 0 && !ofConv(sp):
			continue
		}
		items = append(items, s.spaceView(sp, u))
	}
	rank := map[string]int{protocol.SpaceKindPersonal: 0, protocol.SpaceKindDept: 1, protocol.SpaceKindGroup: 2}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if rank[a.Kind] != rank[b.Kind] {
			return rank[a.Kind] < rank[b.Kind]
		}
		return cmp.Or(strings.Compare(org.SortKey(a.Name), org.SortKey(b.Name)), strings.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) < 0
	})
	return http.StatusOK, protocol.SpaceListResponse{Items: items}, nil
}

func (s *Server) spaceOpen(c *gin.Context, u *user) (int, any, *apiError) {
	var req protocol.SpaceOpenRequest
	if e := spaceBody(c, &req, false, "conv_id"); e != nil {
		return 0, nil, e
	}
	cv := s.convs[req.ConvID]
	if cv == nil || cv.members[u.id] == nil || !convActive(cv.members[u.id]) {
		return 0, nil, fail(http.StatusForbidden, protocol.CodeNotMember, "你不在这个群里", nil)
	}
	if cv.typ != protocol.ConvTypeGroup {
		return 0, nil, badField("conv_id", "not_group")
	}
	s.spaceEnsure(nil)
	for _, sp := range s.spaceAll() {
		if cv.deptID != 0 && sp.kind == protocol.SpaceKindDept && sp.deptID == cv.deptID {
			return 0, nil, fail(http.StatusConflict, protocol.CodeConflict, "部门群的群文件就是部门空间，不能另开群空间",
				map[string]any{"space_id": sp.id})
		}
		if sp.kind == protocol.SpaceKindGroup && sp.convID == cv.id {
			return 0, nil, fail(http.StatusConflict, protocol.CodeConflict, "这个群已经开启了群空间", map[string]any{"space_id": sp.id})
		}
	}
	if cv.ownerID != u.id {
		return 0, nil, forbidden("只有群主可以开启群空间")
	}
	sp := &spaceRec{id: s.newID(), kind: protocol.SpaceKindGroup, convID: cv.id, ownerID: u.id, quota: spaceGroupQuota,
		createdAt: s.spaceNow()}
	s.spaceAdd(sp)
	s.spacePushUpdated(sp, s.spaceAccessors(sp))
	return http.StatusCreated, s.spaceView(sp, u), nil
}

func (s *Server) spaceRecent(c *gin.Context, u *user) (int, any, *apiError) {
	var q protocol.SpaceRecentQuery
	if e := spaceQuery(c, &q); e != nil {
		return 0, nil, e
	}
	limit := spaceRecentDefault
	if _, ok := c.GetQuery("limit"); ok {
		if q.Limit < 1 || q.Limit > spaceRecentMax {
			return 0, nil, badField("limit", "out_of_range")
		}
		limit = q.Limit
	}
	st := s.spaceSt()
	var hits []*spaceEntry
	for _, e := range st.entries {
		sp := st.spaces[e.spaceID]
		if e.kind != protocol.SpaceEntryFile || sp == nil || s.spaceInTrash(e) {
			continue
		}
		if p, _ := s.spaceEntryPerm(sp, e, u); p != "" {
			hits = append(hits, e)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if !hits[i].updatedAt.Equal(hits[j].updatedAt) {
			return hits[i].updatedAt.After(hits[j].updatedAt)
		}
		return hits[i].id > hits[j].id
	})
	items := []protocol.SpaceRecentItem{}
	for _, e := range hits[:min(limit, len(hits))] {
		sp := st.spaces[e.spaceID]
		items = append(items, protocol.SpaceRecentItem{SpaceName: sp.name, Entry: s.spaceEntryView(sp, e, u)})
	}
	return http.StatusOK, protocol.SpaceRecentResponse{Items: items}, nil
}

func (s *Server) spaceSharedWithMe(_ *gin.Context, u *user) (int, any, *apiError) {
	st := s.spaceSt()
	items := []protocol.SpaceSharedItem{}
	for _, e := range st.entries {
		sp := st.spaces[e.spaceID]
		if len(e.shares) == 0 || sp == nil || sp.kind != protocol.SpaceKindPersonal || sp.ownerID == u.id ||
			s.spaceSync(sp) != protocol.SpaceStateActive || s.spaceInTrash(e) {
			continue
		}
		for _, sh := range e.shares {
			if sh.userID == u.id {
				items = append(items, protocol.SpaceSharedItem{SpaceID: sp.id, Entry: s.spaceEntryView(sp, e, u),
					Owner: s.userRef(sp.ownerID), Perm: sh.perm, SharedAt: sh.sharedAt})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].SharedAt.Equal(items[j].SharedAt) {
			return items[i].SharedAt.After(items[j].SharedAt)
		}
		return items[i].Entry.ID < items[j].Entry.ID
	})
	return http.StatusOK, protocol.SpaceSharedWithMeResponse{Items: items}, nil
}

func (s *Server) spaceGet(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	if s.spacePerm(sp, u) == "" { // 只通过共享访问的人也看不到空间信息
		return 0, nil, spaceNotFound()
	}
	return http.StatusOK, s.spaceView(sp, u), nil
}

// ---- 目录 ----

func (s *Server) spaceSortEntries(list []*spaceEntry, key, order string) {
	if key == "" {
		key = protocol.SpaceSortUpdatedAt
	}
	if order == "" {
		order = protocol.SpaceOrderDesc
		if key == protocol.SpaceSortName {
			order = protocol.SpaceOrderAsc
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.kind != b.kind {
			return a.kind == protocol.SpaceEntryDir // 目录总在文件前面
		}
		r := 0
		switch {
		case key == protocol.SpaceSortUpdatedAt:
			r = a.updatedAt.Compare(b.updatedAt)
		case key == protocol.SpaceSortSize && a.kind == protocol.SpaceEntryFile:
			r = cmp.Compare(s.spaceEntrySize(a), s.spaceEntrySize(b))
		}
		if r == 0 { // 按拼音，读音相同的按名称
			r = cmp.Or(strings.Compare(org.SortKey(a.name), org.SortKey(b.name)), strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)))
		}
		if r == 0 {
			r = cmp.Compare(a.id, b.id)
		}
		if order == protocol.SpaceOrderDesc {
			return r > 0
		}
		return r < 0
	})
}

func (s *Server) spaceEntries(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	var q protocol.SpaceEntriesQuery
	if e := spaceQuery(c, &q); e != nil {
		return 0, nil, e
	}
	switch {
	case q.Sort != "" && q.Sort != protocol.SpaceSortUpdatedAt && q.Sort != protocol.SpaceSortName && q.Sort != protocol.SpaceSortSize:
		return 0, nil, badField("sort", "invalid")
	case q.Order != "" && q.Order != protocol.SpaceOrderAsc && q.Order != protocol.SpaceOrderDesc:
		return 0, nil, badField("order", "invalid")
	}
	dir, perm, root, e := s.spaceDirAt(sp, q.ParentID, u)
	if e != nil {
		return 0, nil, e
	}
	kids := s.spaceChildren(sp.id, q.ParentID, false)
	s.spaceSortEntries(kids, q.Sort, q.Order)
	resp := protocol.SpaceEntriesResponse{Path: []protocol.SpacePathItem{}, MyPerm: perm}
	views := make([]protocol.SpaceEntry, 0, len(kids))
	for _, x := range kids {
		views = append(views, s.spaceEntryView(sp, x, u))
		if x.kind == protocol.SpaceEntryDir {
			resp.DirCount++
		} else {
			resp.FileCount++
		}
	}
	if resp.Items, resp.NextCursor, e = page(c, views); e != nil {
		return 0, nil, e
	}
	if dir != nil {
		resp.Path = s.spacePath(dir, root)
	}
	return http.StatusOK, resp, nil
}

func (s *Server) spaceEntryDetail(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	x, perm, root, e := s.spaceEntryAt(c, sp, u)
	if e != nil {
		return 0, nil, e
	}
	v := s.spaceEntryView(sp, x, u)
	items := []protocol.SpacePathItem{}
	if parent := s.spaceSt().entries[x.parentID]; parent != nil && (root == nil || root.id != x.id) {
		items = append(items, s.spacePath(parent, root)...)
	}
	v.Path = &items
	scheme := "https"
	if c.Request.TLS == nil {
		scheme = "http" // 接口桩一般不开 TLS，按实际访问的地址生成
	}
	v.MyPerm, v.Link = perm, fmt.Sprintf("%s://%s/spaces/%d/entries/%d", scheme, c.Request.Host, sp.id, x.id)
	return http.StatusOK, v, nil
}

func (s *Server) spaceMkdir(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.SpaceMkdirRequest
	if e := spaceBody(c, &req, false, "parent_id", "name"); e != nil {
		return 0, nil, e
	}
	name, problem := spaceCleanName(req.Name)
	if problem != "" {
		return 0, nil, badField("name", problem)
	}
	_, perm, _, e := s.spaceDirAt(sp, req.ParentID, u)
	switch {
	case e != nil:
		return 0, nil, e
	case !spaceWritable(perm):
		return 0, nil, spaceReadonly()
	case s.spaceDepth(req.ParentID)+1 > spaceMaxDepth:
		return 0, nil, badField("parent_id", "too_deep")
	case s.spaceSameName(sp.id, req.ParentID, name, 0) != nil:
		return 0, nil, s.spaceNameTaken(sp.id, req.ParentID, name, true)
	}
	now := s.spaceNow()
	x := &spaceEntry{id: s.newID(), spaceID: sp.id, parentID: req.ParentID, kind: protocol.SpaceEntryDir, name: name,
		updatedBy: u.id, updatedAt: now}
	s.spaceSt().entries[x.id] = x
	s.spaceTouch(req.ParentID, u, now)
	s.spacePushEntries(sp, req.ParentID)
	return http.StatusCreated, s.spaceEntryView(sp, x, u), nil
}

func (s *Server) spaceAddFile(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.SpaceAddFileRequest
	if e := spaceBody(c, &req, false, "parent_id", "file_id"); e != nil {
		return 0, nil, e
	}
	if req.FileID <= 0 {
		return 0, nil, badField("file_id", "invalid")
	}
	name := ""
	if req.Name != "" {
		n, problem := spaceCleanName(req.Name)
		if problem != "" {
			return 0, nil, badField("name", problem)
		}
		name = n
	}
	_, perm, _, e := s.spaceDirAt(sp, req.ParentID, u)
	if e != nil {
		return 0, nil, e
	}
	if !spaceWritable(perm) {
		return 0, nil, spaceReadonly()
	}
	f := s.files[req.FileID]
	if f == nil {
		return 0, nil, notFoundMsg("文件不存在，或你无权下载")
	}
	own := f.info.UploaderKind == protocol.SenderUser && f.info.UploaderID == u.id
	// 本人用 purpose=space 上传到本空间、还没登记的文件直接登记；其他文件（聊天文件、别的空间的文件）复制一条记录。
	direct := own && f.info.Purpose == protocol.FilePurposeSpace && f.info.SpaceID == sp.id && s.spaceEntryOfFile(f.info.ID) == nil
	if !direct && ((f.info.Purpose != protocol.FilePurposeChat && f.info.Purpose != protocol.FilePurposeSpace) || s.fileAccess(f, u) != nil) {
		return 0, nil, notFoundMsg("文件不存在，或你无权下载")
	}
	if name == "" {
		n, problem := spaceCleanName(f.info.Name)
		if problem != "" {
			return 0, nil, badField("name", problem)
		}
		name = n
	}
	if e := s.spaceQuotaErr(sp, f.info.Size); e != nil {
		return 0, nil, e
	}
	same := s.spaceSameName(sp.id, req.ParentID, name, 0)
	if same != nil && same.kind == protocol.SpaceEntryDir {
		return 0, nil, s.spaceNameTaken(sp.id, req.ParentID, name, false)
	}
	if same != nil {
		name = same.name // 成为已有文件的新版本，名称与目录项一致
	}
	now := s.spaceNow()
	if direct {
		f.info.Name, f.info.Mime = name, mimeOf(name)
	} else {
		data := f.data
		f = s.addFile(0, name, protocol.FilePurposeSpace, protocol.SenderUser, u.id, 0, sp.id, data, now)
		f.info.ThumbStatus = fileThumbStatusOf(name, data)
	}
	if same != nil {
		s.spaceAddVersion(same, f.info.ID, u.id, now, 0)
		s.spaceTouch(req.ParentID, u, now)
		s.spacePushEntries(sp, req.ParentID)
		return http.StatusOK, s.spaceEntryView(sp, same, u), nil
	}
	x := &spaceEntry{id: s.newID(), spaceID: sp.id, parentID: req.ParentID, kind: protocol.SpaceEntryFile, name: name,
		versions: []spaceVer{{version: 1, fileID: f.info.ID, createdBy: u.id, createdAt: now}}, updatedBy: u.id, updatedAt: now}
	s.spaceSt().entries[x.id] = x
	s.spaceTouch(req.ParentID, u, now)
	s.spacePushEntries(sp, req.ParentID)
	return http.StatusCreated, s.spaceEntryView(sp, x, u), nil
}

func (s *Server) spaceRename(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.SpaceRenameRequest
	if e := spaceBody(c, &req, false, "name"); e != nil {
		return 0, nil, e
	}
	name, problem := spaceCleanName(req.Name)
	if problem != "" {
		return 0, nil, badField("name", problem)
	}
	x, perm, _, e := s.spaceEntryAt(c, sp, u)
	switch {
	case e != nil:
		return 0, nil, e
	case !spaceWritable(perm):
		return 0, nil, spaceReadonly()
	case spaceSharedTo(x, u.id):
		return 0, nil, forbidden("不能重命名共享给你的文件夹本身")
	case s.spaceSameName(sp.id, x.parentID, name, x.id) != nil:
		return 0, nil, s.spaceNameTaken(sp.id, x.parentID, name, x.kind == protocol.SpaceEntryDir)
	}
	now := s.spaceNow()
	s.spaceSetName(x, name)
	x.updatedBy, x.updatedAt = u.id, now
	s.spaceTouch(x.parentID, u, now)
	s.spacePushEntries(sp, x.parentID)
	return http.StatusOK, s.spaceEntryView(sp, x, u), nil
}

// spaceSetName 改目录项的名称；文件当前版本的文件记录名称一起改（历史版本保留各自的名称）。
func (s *Server) spaceSetName(x *spaceEntry, name string) {
	x.name = name
	if f := s.spaceCurFile(x); f != nil {
		f.info.Name, f.info.Mime = name, mimeOf(name)
	}
}

func (s *Server) spaceMove(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.SpaceMoveRequest
	if e := spaceBody(c, &req, false, "parent_id"); e != nil {
		return 0, nil, e
	}
	x, perm, _, e := s.spaceEntryAt(c, sp, u)
	switch {
	case e != nil:
		return 0, nil, e
	case !spaceWritable(perm):
		return 0, nil, spaceReadonly()
	case spaceSharedTo(x, u.id):
		return 0, nil, forbidden("不能移动共享给你的文件夹本身")
	}
	_, tperm, _, e := s.spaceDirAt(sp, req.ParentID, u)
	switch {
	case e != nil:
		return 0, nil, e
	case !spaceWritable(tperm):
		return 0, nil, spaceReadonly()
	case x.kind == protocol.SpaceEntryDir && s.spaceIsUnder(req.ParentID, x.id):
		return 0, nil, badField("parent_id", "inside_self")
	case req.ParentID == x.parentID:
		return http.StatusOK, s.spaceEntryView(sp, x, u), nil
	case s.spaceDepth(req.ParentID)+s.spaceDirHeight(x) > spaceMaxDepth:
		return 0, nil, badField("parent_id", "too_deep")
	case s.spaceSameName(sp.id, req.ParentID, x.name, x.id) != nil:
		return 0, nil, s.spaceNameTaken(sp.id, req.ParentID, x.name, x.kind == protocol.SpaceEntryDir)
	}
	now := s.spaceNow()
	old := x.parentID
	x.parentID, x.updatedBy, x.updatedAt = req.ParentID, u.id, now
	s.spaceTouch(old, u, now)
	s.spaceTouch(req.ParentID, u, now)
	s.spacePushEntries(sp, old, req.ParentID)
	return http.StatusOK, s.spaceEntryView(sp, x, u), nil
}

func (s *Server) spaceDelete(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	x, perm, _, e := s.spaceEntryAt(c, sp, u)
	switch {
	case e != nil:
		return 0, nil, e
	case !spaceWritable(perm):
		return 0, nil, spaceReadonly()
	case spaceSharedTo(x, u.id):
		return 0, nil, forbidden("不能删除共享给你的文件夹本身")
	}
	now := s.spaceNow()
	lost := s.spaceDropShares(x) // 删除共享过的文件夹时共享一并删除，恢复后不恢复
	x.trashed, x.deletedBy, x.deletedAt = true, u.id, now
	x.origParent, x.origPath = x.parentID, s.spacePathString(x.parentID)
	s.spaceTouch(x.parentID, u, now)
	s.spacePushEntries(sp, x.parentID)
	s.spacePushUpdated(sp, lost)
	return http.StatusNoContent, nil, nil
}

// ---- 历史版本 ----

func (s *Server) spaceVersions(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	x, _, _, e := s.spaceEntryAt(c, sp, u)
	if e != nil {
		return 0, nil, e
	}
	if x.kind != protocol.SpaceEntryFile {
		return 0, nil, badField("entry_id", "not_file")
	}
	items := make([]protocol.SpaceVersion, 0, len(x.versions))
	for i := len(x.versions) - 1; i >= 0; i-- {
		v := x.versions[i]
		items = append(items, protocol.SpaceVersion{Version: v.version, File: s.spaceFileRef(v.fileID), CreatedBy: s.userRef(v.createdBy),
			CreatedAt: v.createdAt, RestoredFrom: v.restoredFrom, Current: i == len(x.versions)-1})
	}
	return http.StatusOK, protocol.SpaceVersionsResponse{Items: items}, nil
}

func (s *Server) spaceRestoreVersion(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	x, perm, _, e := s.spaceEntryAt(c, sp, u)
	switch {
	case e != nil:
		return 0, nil, e
	case x.kind != protocol.SpaceEntryFile:
		return 0, nil, notFoundMsg("文件不存在")
	case !spaceWritable(perm):
		return 0, nil, spaceReadonly()
	}
	ver, err := strconv.Atoi(c.Param("version"))
	var src *fileRec
	for _, v := range x.versions {
		if err == nil && v.version == ver {
			src = s.files[v.fileID]
		}
	}
	switch {
	case src == nil:
		return 0, nil, notFoundMsg("这个版本不存在或已被自动删除")
	case ver == x.versions[len(x.versions)-1].version:
		return 0, nil, conflictMsg("这已经是当前版本")
	}
	if e := s.spaceQuotaErr(sp, src.info.Size); e != nil {
		return 0, nil, e
	}
	// 恢复也是新建一个版本：同一份内容的新文件记录，名称用目录项当前的名称。
	now := s.spaceNow()
	nf := s.addFile(0, x.name, protocol.FilePurposeSpace, protocol.SenderUser, u.id, 0, sp.id, src.data, now)
	nf.info.ThumbStatus = fileThumbStatusOf(x.name, src.data)
	s.spaceAddVersion(x, nf.info.ID, u.id, now, ver)
	s.spaceTouch(x.parentID, u, now)
	s.spacePushEntries(sp, x.parentID)
	return http.StatusOK, s.spaceEntryView(sp, x, u), nil
}

// ---- 共享 ----

// spaceShareTarget 找本人个人空间里的文件夹；不是个人空间时返回 notPersonal。
func (s *Server) spaceShareTarget(c *gin.Context, u *user, notPersonal *apiError) (*spaceRec, *spaceEntry, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return nil, nil, e
	}
	if s.spacePerm(sp, u) == "" {
		return nil, nil, spaceNotFound()
	}
	if sp.kind != protocol.SpaceKindPersonal {
		return nil, nil, notPersonal
	}
	id, e := pathID(c, "entry_id")
	x := s.spaceSt().entries[id]
	if e != nil || x == nil || x.spaceID != sp.id || s.spaceInTrash(x) {
		return nil, nil, spaceNotFound()
	}
	if x.kind != protocol.SpaceEntryDir {
		return nil, nil, badField("entry_id", "not_dir")
	}
	return sp, x, nil
}

func (s *Server) spaceShareViews(x *spaceEntry) protocol.SpaceSharesResponse {
	items := make([]protocol.SpaceShare, 0, len(x.shares))
	for _, sh := range x.shares {
		items = append(items, protocol.SpaceShare{User: s.userRef(sh.userID), Perm: sh.perm, SharedAt: sh.sharedAt})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].SharedAt.Before(items[j].SharedAt) })
	return protocol.SpaceSharesResponse{Items: items}
}

func (s *Server) spaceShares(c *gin.Context, u *user) (int, any, *apiError) {
	_, x, e := s.spaceShareTarget(c, u, spaceNotFound())
	if e != nil {
		return 0, nil, e
	}
	return http.StatusOK, s.spaceShareViews(x), nil
}

func (s *Server) spaceSetShares(c *gin.Context, u *user) (int, any, *apiError) {
	sp, x, e := s.spaceShareTarget(c, u, badField("space_id", "not_personal"))
	if e != nil {
		return 0, nil, e
	}
	var req protocol.SpaceSetSharesRequest
	if e := spaceBody(c, &req, false, "items"); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	bad := []int64{}
	seen := map[int64]bool{}
	for i, it := range req.Items {
		if it.Perm != protocol.SpaceSharePermView && it.Perm != protocol.SpaceSharePermEdit {
			fields[fmt.Sprintf("items[%d].perm", i)] = "invalid"
		}
		// 接口桩不按通讯录可见性规则过滤，在职的人都算看得到。
		if tu := s.users[it.UserID]; tu == nil || tu.disabled || tu.id == u.id {
			bad = append(bad, it.UserID)
			fields["items"] = "user_not_allowed"
		} else if seen[it.UserID] {
			fields["items"] = "duplicate"
		}
		seen[it.UserID] = true
	}
	if len(req.Items) > spaceMaxShares {
		fields["items"] = "too_many"
	}
	if len(fields) > 0 {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "共享名单有误",
			map[string]any{"fields": fields, "user_ids": bad})
	}
	now := s.spaceNow()
	old := map[int64]*spaceShare{}
	for _, sh := range x.shares {
		old[sh.userID] = sh
	}
	var next []*spaceShare
	var changed []int64 // 新增、取消和改了权限的人
	for _, it := range req.Items {
		sh := &spaceShare{userID: it.UserID, perm: it.Perm, sharedAt: now}
		if o := old[it.UserID]; o != nil {
			sh.sharedAt = o.sharedAt // 改权限不改共享时间
			if o.perm != it.Perm {
				changed = append(changed, it.UserID)
			}
			delete(old, it.UserID)
		} else {
			changed = append(changed, it.UserID)
		}
		next = append(next, sh)
	}
	for id := range old {
		changed = append(changed, id)
	}
	x.shares = next
	slices.Sort(changed)
	s.spacePushUpdated(sp, changed)
	return http.StatusOK, s.spaceShareViews(x), nil
}

// ---- 回收站 ----

// spaceTrashPerm 是看回收站、从回收站恢复的权限：只读成员看不到，被共享的人返回 not_found。
func (s *Server) spaceTrashPerm(sp *spaceRec, u *user) *apiError {
	switch s.spacePerm(sp, u) {
	case "":
		return spaceNotFound()
	case protocol.SpacePermReadOnly:
		return spaceReadonly()
	}
	return nil
}

// spaceTrashed 返回回收站列表里的项（被直接删除的），按删除时间倒序。
func (s *Server) spaceTrashed(sp *spaceRec) []*spaceEntry {
	var list []*spaceEntry
	for _, e := range s.spaceSt().entries {
		if e.spaceID == sp.id && e.trashed {
			list = append(list, e)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].deletedAt.Equal(list[j].deletedAt) {
			return list[i].deletedAt.After(list[j].deletedAt)
		}
		return list[i].id > list[j].id
	})
	return list
}

func (s *Server) spaceTrash(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	if e := s.spaceTrashPerm(sp, u); e != nil {
		return 0, nil, e
	}
	var q protocol.SpaceTrashQuery
	if e := spaceQuery(c, &q); e != nil {
		return 0, nil, e
	}
	items := []protocol.SpaceTrashItem{}
	for _, x := range s.spaceTrashed(sp) {
		items = append(items, protocol.SpaceTrashItem{Entry: s.spaceEntryView(sp, x, u), OriginalPath: x.origPath,
			DeletedBy: s.userRef(x.deletedBy), DeletedAt: x.deletedAt, PurgeAt: x.deletedAt.Add(spaceTrashKeep)})
	}
	var resp protocol.SpaceTrashResponse
	if resp.Items, resp.NextCursor, e = page(c, items); e != nil {
		return 0, nil, e
	}
	return http.StatusOK, resp, nil
}

func (s *Server) spaceRestore(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	if e := s.spaceTrashPerm(sp, u); e != nil {
		return 0, nil, e
	}
	st := s.spaceSt()
	id, e := pathID(c, "entry_id")
	x := st.entries[id]
	if e != nil || x == nil || x.spaceID != sp.id || !x.trashed {
		return 0, nil, notFoundMsg("回收站里没有这一项")
	}
	var req protocol.SpaceRestoreRequest
	if e := spaceBody(c, &req, true); e != nil {
		return 0, nil, e
	}
	name := x.name
	if req.Name != "" {
		n, problem := spaceCleanName(req.Name)
		if problem != "" {
			return 0, nil, badField("name", problem)
		}
		name = n
	}
	target := x.origParent // 原目录已删除或已不存在时恢复到根目录
	if t := st.entries[target]; target != 0 && (t == nil || t.spaceID != sp.id || s.spaceInTrash(t)) {
		target = 0
	}
	if s.spaceSameName(sp.id, target, name, x.id) != nil {
		return 0, nil, s.spaceNameTaken(sp.id, target, name, x.kind == protocol.SpaceEntryDir)
	}
	now := s.spaceNow()
	x.trashed, x.parentID, x.updatedBy, x.updatedAt = false, target, u.id, now
	s.spaceSetName(x, name)
	s.spaceTouch(target, u, now)
	s.spacePushEntries(sp, target)
	return http.StatusOK, s.spaceEntryView(sp, x, u), nil
}

// spaceAdminOf 是彻底删除、成员设置要求的空间管理员权限。
func (s *Server) spaceAdminOf(c *gin.Context, u *user, msg string) (*spaceRec, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return nil, e
	}
	switch s.spacePerm(sp, u) {
	case "":
		return nil, spaceNotFound()
	case protocol.SpacePermAdmin:
		return sp, nil
	}
	return nil, forbidden(msg)
}

func (s *Server) spacePurge(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceAdminOf(c, u, "只有空间管理员可以彻底删除")
	if e != nil {
		return 0, nil, e
	}
	id, e := pathID(c, "entry_id")
	x := s.spaceSt().entries[id]
	if e != nil || x == nil || x.spaceID != sp.id || !x.trashed {
		return 0, nil, notFoundMsg("回收站里没有这一项")
	}
	s.spacePurgeEntry(x)
	s.spacePushUpdated(sp, s.spaceAccessors(sp))
	return http.StatusNoContent, nil, nil
}

func (s *Server) spaceEmptyTrash(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceAdminOf(c, u, "只有空间管理员可以清空回收站")
	if e != nil {
		return 0, nil, e
	}
	st := s.spaceSt()
	list := s.spaceTrashed(sp)
	resp := protocol.SpaceEmptyTrashResponse{PurgedCount: len(list)}
	for _, x := range list {
		if st.entries[x.id] != nil { // 可能已随上级目录一起删除
			resp.FreedBytes += s.spacePurgeEntry(x)
		}
	}
	s.spacePushUpdated(sp, s.spaceAccessors(sp))
	return http.StatusOK, resp, nil
}

// ---- 成员 ----

// spaceMemberAdmin 是成员设置的前置检查：个人空间返回 invalid_request，不是空间管理员返回 forbidden。
func (s *Server) spaceMemberAdmin(c *gin.Context, u *user) (*spaceRec, *apiError) {
	sp, e := s.spaceOf(c)
	if e != nil {
		return nil, e
	}
	perm := s.spacePerm(sp, u)
	switch {
	case perm == "":
		return nil, spaceNotFound()
	case sp.kind == protocol.SpaceKindPersonal:
		return nil, badField("space_id", "personal")
	case perm != protocol.SpacePermAdmin:
		return nil, forbidden("只有空间管理员可以设置成员权限")
	}
	return sp, nil
}

func (s *Server) spaceMembers(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceMemberAdmin(c, u)
	if e != nil {
		return 0, nil, e
	}
	var q protocol.SpaceMembersQuery
	if e := spaceQuery(c, &q); e != nil {
		return 0, nil, e
	}
	rank := map[string]int{protocol.SpacePermAdmin: 0, protocol.SpacePermReadOnly: 1, protocol.SpacePermReadWrite: 2}
	if _, ok := rank[q.Perm]; q.Perm != "" && !ok {
		return 0, nil, badField("perm", "invalid")
	}
	kw := strings.ToLower(strings.TrimSpace(q.Keyword))
	type row struct {
		u    *user
		perm string
	}
	var rows []row
	for _, m := range s.sortedUsers() {
		p := s.spacePerm(sp, m)
		hit := kw == "" || strings.Contains(strings.ToLower(m.name), kw) || strings.Contains(m.pinyin, kw) ||
			strings.Contains(m.initials, kw) || strings.Contains(strings.ToLower(m.username), kw)
		if p != "" && hit && (q.Perm == "" || p == q.Perm) {
			rows = append(rows, row{m, p})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rank[rows[i].perm] != rank[rows[j].perm] {
			return rank[rows[i].perm] < rank[rows[j].perm]
		}
		return rows[i].u.pinyin < rows[j].u.pinyin
	})
	items := make([]protocol.SpaceMember, 0, len(rows))
	for _, r := range rows {
		items = append(items, protocol.SpaceMember{User: s.userRef(r.u.id), Perm: r.perm})
	}
	var resp protocol.SpaceMembersResponse
	if resp.Items, resp.NextCursor, e = page(c, items); e != nil {
		return 0, nil, e
	}
	return http.StatusOK, resp, nil
}

func (s *Server) spaceSetMember(c *gin.Context, u *user) (int, any, *apiError) {
	sp, e := s.spaceMemberAdmin(c, u)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.SpaceSetMemberRequest
	if e := spaceBody(c, &req, false, "perm"); e != nil {
		return 0, nil, e
	}
	if req.Perm != protocol.SpacePermReadOnly && req.Perm != protocol.SpacePermReadWrite {
		return 0, nil, badField("perm", "invalid")
	}
	id, e := pathID(c, "user_id")
	target := s.users[id]
	if e != nil || target == nil {
		return 0, nil, notFoundMsg("这个人不是空间成员")
	}
	switch s.spacePerm(sp, target) {
	case protocol.SpacePermAdmin:
		return 0, nil, forbidden("不能修改空间管理员的权限")
	case "":
		return 0, nil, notFoundMsg("这个人不是空间成员")
	}
	if req.Perm == protocol.SpacePermReadOnly {
		sp.readonly[id] = true
	} else {
		delete(sp.readonly, id)
	}
	s.spacePushUpdated(sp, []int64{id})
	return http.StatusOK, protocol.SpaceMember{User: s.userRef(id), Perm: req.Perm}, nil
}

// ---- 系统管理员 ----

func (s *Server) spaceQuotas(c *gin.Context, u *user) (int, any, *apiError) {
	if !isSysadmin(u) {
		return 0, nil, forbidden("只有系统管理员可以查看全部空间的容量")
	}
	var q protocol.SpaceQuotaListQuery
	if e := spaceQuery(c, &q); e != nil {
		return 0, nil, e
	}
	switch {
	case q.Kind != "" && !slices.Contains(spaceKinds, q.Kind):
		return 0, nil, badField("kind", "invalid")
	case q.State != "" && !slices.Contains(spaceStates, q.State):
		return 0, nil, badField("state", "invalid")
	}
	s.spaceEnsure(nil)
	kw := strings.ToLower(strings.TrimSpace(q.Keyword))
	items := []protocol.Space{}
	for _, sp := range s.spaceAll() {
		v := s.spaceView(sp, nil)
		if (q.Kind == "" || v.Kind == q.Kind) && (q.State == "" || v.State == q.State) &&
			(kw == "" || strings.Contains(strings.ToLower(v.Name), kw)) {
			items = append(items, v)
		}
	}
	ratio := func(v protocol.Space) float64 {
		switch {
		case v.QuotaBytes > 0:
			return float64(v.UsedBytes) / float64(v.QuotaBytes)
		case v.UsedBytes > 0:
			return math.Inf(1)
		}
		return 0
	}
	sort.SliceStable(items, func(i, j int) bool {
		if ri, rj := ratio(items[i]), ratio(items[j]); ri != rj {
			return ri > rj
		}
		return items[i].ID < items[j].ID
	})
	var resp protocol.SpaceQuotaListResponse
	var e *apiError
	if resp.Items, resp.NextCursor, e = page(c, items); e != nil {
		return 0, nil, e
	}
	return http.StatusOK, resp, nil
}

func (s *Server) spaceSetQuota(c *gin.Context, u *user) (int, any, *apiError) {
	if !isSysadmin(u) {
		return 0, nil, forbidden("只有系统管理员可以调整空间容量")
	}
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.SpaceSetQuotaRequest
	if e := spaceBody(c, &req, false, "quota_bytes"); e != nil {
		return 0, nil, e
	}
	if req.QuotaBytes < 0 {
		return 0, nil, badField("quota_bytes", "negative")
	}
	sp.quota = req.QuotaBytes
	s.spacePushUpdated(sp, s.spaceAccessors(sp))
	return http.StatusOK, s.spaceView(sp, nil), nil
}

func (s *Server) spaceDeleteSpace(c *gin.Context, u *user) (int, any, *apiError) {
	if !isSysadmin(u) {
		return 0, nil, forbidden("只有系统管理员可以删除空间")
	}
	sp, e := s.spaceOf(c)
	if e != nil {
		return 0, nil, e
	}
	if state := s.spaceSync(sp); state == protocol.SpaceStateActive {
		return 0, nil, fail(http.StatusConflict, protocol.CodeConflict, "空间还在正常使用，不能删除", map[string]any{"state": state})
	}
	notify := s.spaceAccessors(sp) // 群解散后的原群主
	st := s.spaceSt()
	for _, x := range st.entries {
		if x.spaceID == sp.id && st.entries[x.id] != nil {
			s.spacePurgeEntry(x)
		}
	}
	for id, f := range s.files { // 还没登记到目录的上传
		if f.info.Purpose == protocol.FilePurposeSpace && f.info.SpaceID == sp.id {
			delete(s.files, id)
		}
	}
	delete(st.spaces, sp.id)
	if sp.kind == protocol.SpaceKindPersonal && st.personal[sp.ownerID] == sp.id {
		delete(st.personal, sp.ownerID)
	}
	s.spacePushUpdated(sp, notify)
	return http.StatusNoContent, nil, nil
}
