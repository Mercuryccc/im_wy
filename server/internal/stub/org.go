package stub

// 通讯录同步、部门、部门成员、人员资料、本人资料和头像：docs/api/http/org.md 的接口桩；在线状态在 org_presence.go。
//
// 可见性只模拟字段可见范围（user.hidden，本人看自己不过滤，系统管理员也受限）：接口桩没有部门隔离和人员隐藏规则，
// 所以人人互相可见，limited 不会出现。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	orgModName         = "org"
	orgSignatureMaxLen = 30
	orgExtensionMaxLen = 16
	orgAvatarMaxBytes  = 512 << 10
	orgAvatarMinSide   = 64
	orgAvatarMaxSide   = 512
	orgSnapMax         = 256 // 最多记住多少个通讯录版本，超过时清空（之后的同步回全量）
)

var orgExtensionPattern = regexp.MustCompile(`^[0-9-]*$`)

// orgState 是 org 模块自己的数据。
type orgState struct {
	snaps     map[string]*orgSnap  // 通讯录版本 → 当时的同步结果，用来算增量
	avatars   map[int64]*orgAvatar // 用户 ID → 头像
	avatarSeq map[int64]int64      // 用户 ID → 用过的最大头像版本；删除后再上传也不重复
	manual    map[int64]orgManual  // 用户 ID → 手动设置的在线状态
	idle      map[string]*wsConn   // 设备 ID → 上报空闲时的连接；连接换了（断开重连）就不算空闲
}

// orgSnap 是某个版本的同步结果。
type orgSnap struct {
	depts map[int64]protocol.OrgDept
	users map[int64]protocol.OrgContact
}

type orgAvatar struct {
	data []byte
	mime string
}

func init() {
	registerModule(module{name: orgModName, seed: orgSeed, routes: orgRoutes})
}

// orgSt 返回 org 模块的状态。调用方持有 mu。
func orgSt(s *Server) *orgState {
	st := modState[orgState](s, orgModName)
	if st.snaps == nil {
		st.snaps = map[string]*orgSnap{}
		st.avatars = map[int64]*orgAvatar{}
		st.avatarSeq = map[int64]int64{}
		st.manual = map[int64]orgManual{}
		st.idle = map[string]*wsConn{}
	}
	return st
}

// orgSeed：王强有头像（256×256 的渐变 PNG），版本 1；其余人员没有头像。
func orgSeed(s *Server) {
	st := orgSt(s)
	if u := s.users[9]; u != nil {
		st.avatars[u.id] = &orgAvatar{data: samplePNG(256, 256), mime: "image/png"}
		st.avatarSeq[u.id] = 1
		u.avatarVer = 1
	}
}

func orgRoutes(s *Server, _, authed *gin.RouterGroup) {
	authed.GET("/api/v1/org/contacts/sync", s.orgSync)
	authed.GET("/api/v1/org/depts", s.orgDepts)
	authed.GET("/api/v1/org/depts/:dept_id/members", s.orgDeptMembers)
	authed.GET("/api/v1/org/users/:user_id", s.orgUser)
	authed.GET("/api/v1/org/users/:user_id/avatar", s.orgGetAvatar)
	authed.GET("/api/v1/org/me", s.orgMe)
	authed.PATCH("/api/v1/org/me", s.orgUpdateMe)
	authed.PUT("/api/v1/org/me/avatar", s.orgPutAvatar)
	authed.DELETE("/api/v1/org/me/avatar", s.orgDeleteAvatar)
	authed.GET("/api/v1/org/presence", s.orgPresence)
	authed.PUT("/api/v1/org/presence/me", s.orgSetPresence)
	authed.PUT("/api/v1/org/presence/idle", s.orgSetIdle)
}

// ---- 部门 ----

// orgDeptOrder 返回全部部门：先上级后下级，同级按 sort、再按 ID。
func (s *Server) orgDeptOrder() []*dept {
	children := map[int64][]*dept{}
	for _, d := range s.depts {
		children[d.parentID] = append(children[d.parentID], d)
	}
	for _, ds := range children {
		sort.Slice(ds, func(i, j int) bool {
			if ds[i].sort != ds[j].sort {
				return ds[i].sort < ds[j].sort
			}
			return ds[i].id < ds[j].id
		})
	}
	var out []*dept
	var walk func(parent int64)
	walk = func(parent int64) {
		for _, d := range children[parent] {
			out = append(out, d)
			walk(d.id)
		}
	}
	walk(0)
	return out
}

func orgParentID(d *dept) *int64 {
	if d.parentID == 0 {
		return nil
	}
	id := d.parentID
	return &id
}

// orgVisibleDepts 返回 viewer 能看到的部门，顺序同 orgDeptOrder：本人所在部门及其各级上级，
// 以及本部门或下级部门里有人（含已停用的人，他们也在同步结果里）的部门。
func (s *Server) orgVisibleDepts(viewer *user) []*dept {
	own := map[int64]bool{}
	for _, m := range viewer.depts {
		for id := m.DeptID; id != 0 && !own[id]; {
			own[id] = true
			d := s.depts[id]
			if d == nil {
				break
			}
			id = d.parentID
		}
	}
	var out []*dept
	for _, d := range s.orgDeptOrder() {
		if own[d.id] || len(s.orgDeptUsers(s.subDepts(d.id), true)) > 0 {
			out = append(out, d)
		}
	}
	return out
}

// orgDeptUsers 返回属于 ids 里某个部门的人，按 ID 升序；withDisabled 为 false 时不含已停用的人。
func (s *Server) orgDeptUsers(ids []int64, withDisabled bool) []*user {
	var us []*user
	for _, u := range s.sortedUsers() {
		if (withDisabled || !u.disabled) && inDepts(u, ids) {
			us = append(us, u)
		}
	}
	return us
}

// orgDeptView 是 viewer 看到的部门；部门群只在 viewer 是它的成员时给出。不含 member_count。
func (s *Server) orgDeptView(viewer *user, d *dept) protocol.OrgDept {
	v := protocol.OrgDept{ID: d.id, ParentID: orgParentID(d), Name: d.name, Sort: d.sort}
	if len(d.leaderIDs) > 0 {
		v.LeaderIDs = slices.Clone(d.leaderIDs)
	}
	if c := s.convs[d.groupConvID]; c != nil && c.members[viewer.id] != nil {
		v.GroupConvID = d.groupConvID
	}
	return v
}

func (s *Server) orgDepts(c *gin.Context) {
	viewer := s.curUser(c)
	items := []protocol.OrgDept{}
	for _, d := range s.orgVisibleDepts(viewer) {
		v := s.orgDeptView(viewer, d)
		v.MemberCount = len(s.orgDeptUsers(s.subDepts(d.id), false))
		items = append(items, v)
	}
	reply(c, http.StatusOK, protocol.OrgDeptListResponse{Items: items}, nil)
}

func (s *Server) orgDeptMembers(c *gin.Context) {
	viewer := s.curUser(c)
	id, e := pathID(c, "dept_id")
	if e == nil && !slices.ContainsFunc(s.orgVisibleDepts(viewer), func(d *dept) bool { return d.id == id }) {
		e = notFoundMsg("部门不存在")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var q protocol.OrgDeptMembersQuery
	if !bindQuery(c, &q) {
		return
	}
	ids := []int64{id}
	if !q.DirectOnly {
		ids = s.subDepts(id)
	}
	rank := map[int64]int{}
	for i, d := range s.orgDeptOrder() {
		rank[d.id] = i
	}
	// 每人只出现一次，放在主部门（主部门在范围内时）或范围内排在最前的部门；
	// 按部门的先后、部门内排序、拼音、ID 排列。
	type entry struct {
		u    *user
		m    protocol.OrgMembership
		rank int
	}
	var es []entry
	for _, u := range s.orgDeptUsers(ids, false) {
		var best *protocol.OrgMembership
		for i := range u.depts {
			m := &u.depts[i]
			if !slices.Contains(ids, m.DeptID) {
				continue
			}
			if best == nil || m.Primary || (!best.Primary && rank[m.DeptID] < rank[best.DeptID]) {
				best = m
			}
		}
		es = append(es, entry{u: u, m: *best, rank: rank[best.DeptID]})
	}
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.m.Sort != b.m.Sort {
			return a.m.Sort < b.m.Sort
		}
		return a.u.pinyin < b.u.pinyin
	})
	contacts := make([]protocol.OrgContact, 0, len(es))
	for _, en := range es {
		contacts = append(contacts, s.orgContact(viewer, en.u))
	}
	items, next, e := page(c, contacts)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.OrgContactPage{Items: items, NextCursor: next}, nil)
}

// ---- 人员 ----

// orgContact 是 viewer 看到的 u：已停用的只给姓名和部门；不公开的字段去掉值并列进 restricted，本人看自己不过滤。
func (s *Server) orgContact(viewer, u *user) protocol.OrgContact {
	v := protocol.OrgContact{
		ID:             u.id,
		Username:       u.username,
		DisplayName:    u.name,
		Pinyin:         u.pinyin,
		PinyinInitials: u.initials,
		Depts:          slices.Clone(u.depts),
	}
	if u.disabled {
		v.Disabled = true
		return v
	}
	v.Phone, v.Extension, v.Office, v.Signature, v.AvatarVer = u.phone, u.extension, u.office, u.signature, u.avatarVer
	if viewer.id == u.id {
		return v
	}
	for _, f := range u.hidden {
		switch f {
		case protocol.OrgFieldPhone:
			v.Phone = ""
		case protocol.OrgFieldExtension:
			v.Extension = ""
		case protocol.OrgFieldOffice:
			v.Office = ""
		}
		v.Restricted = append(v.Restricted, f)
	}
	return v
}

func (s *Server) orgUser(c *gin.Context) {
	id, e := pathID(c, "user_id")
	if e == nil && s.users[id] == nil {
		e = notFoundMsg("人员不存在")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, s.orgContact(s.curUser(c), s.users[id]), nil)
}

func (s *Server) orgMe(c *gin.Context) {
	u := s.curUser(c)
	reply(c, http.StatusOK, s.orgContact(u, u), nil)
}

func (s *Server) orgUpdateMe(c *gin.Context) {
	var req protocol.OrgUpdateMeRequest
	if !bindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	if req.Signature != nil && utf8.RuneCountInString(*req.Signature) > orgSignatureMaxLen {
		fields["signature"] = "too_long"
	}
	if req.Extension != nil {
		switch {
		case utf8.RuneCountInString(*req.Extension) > orgExtensionMaxLen:
			fields["extension"] = "too_long"
		case !orgExtensionPattern.MatchString(*req.Extension):
			fields["extension"] = "invalid"
		}
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	u := s.curUser(c)
	changed := false
	if req.Signature != nil && *req.Signature != u.signature {
		u.signature, changed = *req.Signature, true
	}
	if req.Extension != nil && *req.Extension != u.extension {
		u.extension, changed = *req.Extension, true
	}
	if changed {
		s.orgPushChanged()
	}
	reply(c, http.StatusOK, s.orgContact(u, u), nil)
}

// orgPushChanged 给全部在线终端推 org_changed（真实实现 10 秒内合并成一次，接口桩每次都推）。调用方持有 mu。
func (s *Server) orgPushChanged() {
	var ids []int64
	for _, conn := range s.conns {
		if !slices.Contains(ids, conn.userID) {
			ids = append(ids, conn.userID)
		}
	}
	s.pushEvent(ids, protocol.OrgChangedEvent{Kind: protocol.EventOrgChanged})
}

// ---- 同步 ----

func (s *Server) orgSync(c *gin.Context) {
	var q protocol.OrgSyncQuery
	if !bindQuery(c, &q) {
		return
	}
	viewer := s.curUser(c)
	cur := &orgSnap{depts: map[int64]protocol.OrgDept{}, users: map[int64]protocol.OrgContact{}}
	depts := []protocol.OrgDept{}
	for _, d := range s.orgVisibleDepts(viewer) {
		v := s.orgDeptView(viewer, d)
		depts = append(depts, v)
		cur.depts[d.id] = v
	}
	users := []protocol.OrgContact{}
	for _, u := range s.sortedUsers() {
		v := s.orgContact(viewer, u)
		users = append(users, v)
		cur.users[u.id] = v
	}
	sum := sha256.Sum256(mustJSON(protocol.OrgSyncResponse{Depts: depts, Users: users}))
	version := "o_" + hex.EncodeToString(sum[:8])

	st := orgSt(s)
	old := st.snaps[q.Since]
	if len(st.snaps) >= orgSnapMax {
		st.snaps = map[string]*orgSnap{}
	}
	st.snaps[version] = cur
	if old != nil && !orgNeedFull(old, cur, viewer.id) {
		reply(c, http.StatusOK, orgDelta(old, cur, version), nil)
		return
	}
	reply(c, http.StatusOK, protocol.OrgSyncResponse{Mode: protocol.OrgSyncModeFull, Version: version,
		Depts: depts, Users: users, RemovedDeptIDs: []int64{}, RemovedUserIDs: []int64{}}, nil)
}

// orgNeedFull：本人的所属部门变了，或者有人的不公开字段变了（字段可见范围变化），按文档返回全量。
func orgNeedFull(old, cur *orgSnap, viewerID int64) bool {
	if !bytes.Equal(mustJSON(old.users[viewerID].Depts), mustJSON(cur.users[viewerID].Depts)) {
		return true
	}
	for id, v := range cur.users {
		if ov, ok := old.users[id]; ok && !slices.Equal(ov.Restricted, v.Restricted) {
			return true
		}
	}
	return false
}

// orgDelta 是从 old 到 cur 的增量：内容有变化或新出现的对象，以及不再出现的 ID，都按 ID 升序。
func orgDelta(old, cur *orgSnap, version string) protocol.OrgSyncResponse {
	r := protocol.OrgSyncResponse{Mode: protocol.OrgSyncModeDelta, Version: version,
		Depts: []protocol.OrgDept{}, Users: []protocol.OrgContact{}, RemovedDeptIDs: []int64{}, RemovedUserIDs: []int64{}}
	for id, v := range cur.depts {
		if ov, ok := old.depts[id]; !ok || !bytes.Equal(mustJSON(ov), mustJSON(v)) {
			r.Depts = append(r.Depts, v)
		}
	}
	for id := range old.depts {
		if _, ok := cur.depts[id]; !ok {
			r.RemovedDeptIDs = append(r.RemovedDeptIDs, id)
		}
	}
	for id, v := range cur.users {
		if ov, ok := old.users[id]; !ok || !bytes.Equal(mustJSON(ov), mustJSON(v)) {
			r.Users = append(r.Users, v)
		}
	}
	for id := range old.users {
		if _, ok := cur.users[id]; !ok {
			r.RemovedUserIDs = append(r.RemovedUserIDs, id)
		}
	}
	sort.Slice(r.Depts, func(i, j int) bool { return r.Depts[i].ID < r.Depts[j].ID })
	sort.Slice(r.Users, func(i, j int) bool { return r.Users[i].ID < r.Users[j].ID })
	slices.Sort(r.RemovedDeptIDs)
	slices.Sort(r.RemovedUserIDs)
	return r
}

// ---- 头像 ----

func (s *Server) orgPutAvatar(c *gin.Context) {
	mime := c.ContentType()
	if mime != "image/png" && mime != "image/jpeg" {
		reply(c, 0, nil, badField("content_type", "invalid"))
		return
	}
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, orgAvatarMaxBytes+1))
	if err != nil {
		reply(c, 0, nil, badField("body", "unreadable"))
		return
	}
	if len(data) > orgAvatarMaxBytes {
		reply(c, 0, nil, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "头像不能超过 512 KB", nil))
		return
	}
	var cfg image.Config
	if mime == "image/png" {
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	} else {
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	}
	switch {
	case err != nil:
		reply(c, 0, nil, badField("body", "invalid_image"))
		return
	case cfg.Width != cfg.Height:
		reply(c, 0, nil, badField("body", "not_square"))
		return
	case cfg.Width < orgAvatarMinSide || cfg.Width > orgAvatarMaxSide:
		reply(c, 0, nil, badField("body", "size_out_of_range"))
		return
	}
	u := s.curUser(c)
	st := orgSt(s)
	ver := max(st.avatarSeq[u.id], u.avatarVer) + 1
	st.avatars[u.id] = &orgAvatar{data: data, mime: mime}
	st.avatarSeq[u.id], u.avatarVer = ver, ver
	s.orgPushChanged()
	reply(c, http.StatusOK, protocol.OrgAvatarResponse{AvatarVer: ver}, nil)
}

func (s *Server) orgDeleteAvatar(c *gin.Context) {
	u := s.curUser(c)
	st := orgSt(s)
	if st.avatars[u.id] != nil || u.avatarVer != 0 {
		delete(st.avatars, u.id)
		u.avatarVer = 0
		s.orgPushChanged()
	}
	reply(c, http.StatusOK, protocol.OrgAvatarResponse{AvatarVer: 0}, nil)
}

func (s *Server) orgGetAvatar(c *gin.Context) {
	id, e := pathID(c, "user_id")
	var a *orgAvatar
	if u := s.users[id]; e == nil && u != nil && !u.disabled && u.avatarVer != 0 {
		a = orgSt(s).avatars[id]
	}
	if e != nil || a == nil {
		reply(c, 0, nil, notFoundMsg("没有头像"))
		return
	}
	c.Header("Cache-Control", "private, max-age=31536000")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, a.mime, a.data)
}
