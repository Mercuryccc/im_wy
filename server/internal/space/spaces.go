package space

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

var kindRank = map[string]int{protocol.SpaceKindPersonal: 1, protocol.SpaceKindDept: 2, protocol.SpaceKindGroup: 3}

// name 是空间名称，随部门名、群名、姓名变化。
func (sp *space) name(snap *org.Snapshot) string {
	switch sp.Kind {
	case protocol.SpaceKindDept:
		if d, ok := snap.Dept(sp.OwnerRef); ok {
			return d.Name + "空间"
		}
		return "空间"
	case protocol.SpaceKindGroup:
		return sp.group.Name + "群空间"
	}
	return userRef(snap, sp.OwnerRef).DisplayName + "的个人空间"
}

// Names 是这些空间的名称，给后台显示；没有的不在结果里。
func (s *Service) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.SpacesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	all, err := withGroups(ctx, s.q, rows, 0)
	for i := range all {
		out[all[i].ID] = all[i].name(snap)
	}
	return out, err
}

// view 是空间对象（spaces.md「空间对象」）；perm 为空时是系统管理员的容量列表：不带 my_perm，个人空间带主人的工号。
func (sp *space) view(snap *org.Snapshot, perm string) protocol.Space {
	out := protocol.Space{ID: sp.ID, Kind: sp.Kind, Name: sp.name(snap), State: sp.state(snap), MyPerm: perm, QuotaBytes: sp.QuotaBytes,
		UsedBytes: sp.UsedBytes, CreatedAt: sp.CreatedAt.UTC()}
	switch sp.Kind {
	case protocol.SpaceKindDept:
		ref := protocol.DeptRef{ID: sp.OwnerRef}
		if d, ok := snap.Dept(sp.OwnerRef); ok {
			ref.Name = d.Name
		}
		out.Dept, out.MemberCount = &ref, len(snap.ActiveIn(sp.OwnerRef))
	case protocol.SpaceKindGroup:
		out.ConvID, out.MemberCount = sp.OwnerRef, int(sp.group.Members)
	case protocol.SpaceKindPersonal:
		ref := userRef(snap, sp.OwnerRef)
		out.Owner, out.MemberCount = &ref, 1
		if u, ok := snap.User(sp.OwnerRef); ok && perm == "" {
			out.OwnerUsername = u.Username
		}
	}
	return out
}

func userRef(snap *org.Snapshot, id int64) protocol.UserRef {
	ref := protocol.UserRef{ID: id}
	if u, ok := snap.User(id); ok {
		ref.DisplayName = u.DisplayName
	}
	return ref
}

// quota 是新建 kind 空间时的默认容量（后台的消息与文件设置）；已有的空间不受影响。
func (s *Service) quota(ctx context.Context, kind string) (int64, error) {
	st, err := s.settings.MessageSettings(ctx)
	switch kind {
	case protocol.SpaceKindDept:
		return st.DeptSpaceQuota, err
	case protocol.SpaceKindGroup:
		return st.GroupSpaceQuota, err
	}
	return st.PersonalSpaceQuota, err
}

// ensure 返回 refs 的 kind 空间，还没有的当场建立。部门空间由新建部门的操作自动建立；没赶上的（导入的部门、
// 本模块上线前就有的）在这里补。
func (s *Service) ensure(ctx context.Context, kind string, refs []int64) ([]db.Space, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	rows, err := s.q.SpacesByOwner(ctx, db.SpacesByOwnerParams{Kind: kind, Refs: refs})
	if err != nil || len(rows) == len(refs) {
		return rows, err
	}
	quota, err := s.quota(ctx, kind)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		if slices.ContainsFunc(rows, func(r db.Space) bool { return r.OwnerRef == ref }) {
			continue
		}
		if err := s.q.InsertSpaces(ctx, db.InsertSpacesParams{Kind: kind, OwnerRef: ref, QuotaBytes: quota, CreatedAt: s.now()}); err != nil {
			return nil, err
		}
	}
	return s.q.SpacesByOwner(ctx, db.SpacesByOwnerParams{Kind: kind, Refs: refs})
}

// mine 返回 v 能访问的全部空间，不含共享给他的文件夹。
func (s *Service) mine(ctx context.Context, v *viewer) ([]space, error) {
	depts := v.snap.DeptsOf(v.id)
	for _, a := range v.admin {
		for _, d := range v.snap.Subtree(a) {
			if !slices.Contains(depts, d) {
				depts = append(depts, d)
			}
		}
	}
	rows, err := s.ensure(ctx, protocol.SpaceKindDept, depts)
	if err != nil {
		return nil, err
	}
	own, err := s.ensure(ctx, protocol.SpaceKindPersonal, []int64{v.id})
	if err != nil {
		return nil, err
	}
	rows = append(rows, own...)
	convs, err := s.q.GroupsOfUser(ctx, v.id)
	if err != nil {
		return nil, err
	}
	if len(convs) > 0 {
		groups, err := s.q.SpacesByOwner(ctx, db.SpacesByOwnerParams{Kind: protocol.SpaceKindGroup, Refs: convs})
		if err != nil {
			return nil, err
		}
		rows = append(rows, groups...)
	}
	all, err := withGroups(ctx, s.q, rows, v.id)
	return slices.DeleteFunc(all, func(sp space) bool { return v.perm(&sp) == "" }), err
}

// List 是我能访问的空间（spaces.md「GET /api/v1/spaces」）：本人的个人空间在最前，然后部门空间、群空间，各组按名称。
func (s *Service) List(ctx context.Context, userID int64, req protocol.SpaceListQuery) (*protocol.SpaceListResponse, error) {
	if req.Kind != "" && kindRank[req.Kind] == 0 {
		return nil, invalid("kind", "invalid")
	}
	v, err := s.viewer(ctx, userID)
	if err != nil {
		return nil, err
	}
	all, err := s.mine(ctx, v)
	if err != nil {
		return nil, err
	}
	convDept := int64(0) // 部门群的“群文件”就是部门空间
	if req.ConvID != 0 {
		gs, err := s.q.SpaceGroups(ctx, db.SpaceGroupsParams{UserID: userID, Ids: []int64{req.ConvID}})
		if err != nil {
			return nil, err
		}
		if len(gs) == 1 {
			convDept = gs[0].DeptID.Int64
		}
	}
	resp := &protocol.SpaceListResponse{Items: []protocol.Space{}}
	for i := range all {
		sp := &all[i]
		dept, group := sp.Kind == protocol.SpaceKindDept, sp.Kind == protocol.SpaceKindGroup
		switch {
		case req.Kind != "" && sp.Kind != req.Kind,
			req.DeptID != 0 && (!dept || sp.OwnerRef != req.DeptID),
			req.ConvID != 0 && (!group || sp.OwnerRef != req.ConvID) && (!dept || sp.OwnerRef != convDept):
			continue
		}
		resp.Items = append(resp.Items, sp.view(v.snap, v.perm(sp)))
	}
	slices.SortFunc(resp.Items, func(a, b protocol.Space) int {
		return cmp.Or(kindRank[a.Kind]-kindRank[b.Kind], cmp.Compare(org.SortKey(a.Name), org.SortKey(b.Name)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return resp, nil
}

// load 取一个空间和 userID 要用的群数据；不存在时回 not_found。
func load(ctx context.Context, q *db.Queries, spaceID, userID int64) (*space, error) {
	row, err := q.GetSpace(ctx, spaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound()
	} else if err != nil {
		return nil, err
	}
	all, err := withGroups(ctx, q, []db.Space{row}, userID)
	if err != nil {
		return nil, err
	}
	return &all[0], nil
}

// Get 是空间信息（spaces.md「GET /api/v1/spaces/{space_id}」）；只通过共享访问的人也回 not_found。
func (s *Service) Get(ctx context.Context, userID, spaceID int64) (*protocol.Space, error) {
	v, err := s.viewer(ctx, userID)
	if err != nil {
		return nil, err
	}
	sp, err := load(ctx, s.q, spaceID, userID)
	if err != nil {
		return nil, err
	}
	perm := v.perm(sp)
	if perm == "" {
		return nil, errNotFound()
	}
	out := sp.view(v.snap, perm)
	return &out, nil
}

// Open 由群主为本群开启群空间（spaces.md「POST /api/v1/spaces」）；开启后不能关闭。
func (s *Service) Open(ctx context.Context, a Actor, convID int64) (*protocol.Space, error) {
	gs, err := s.q.SpaceGroups(ctx, db.SpaceGroupsParams{UserID: a.UserID, Ids: []int64{convID}})
	if err != nil {
		return nil, err
	}
	switch {
	case len(gs) == 0 || gs[0].MyStatus.String != protocol.ConvStatusActive:
		return nil, fail(http.StatusForbidden, protocol.CodeNotMember, "你不在这个群里", nil)
	case gs[0].Type != protocol.ConvTypeGroup:
		return nil, invalid("conv_id", "not_group")
	}
	taken := func(id int64, msg string) error {
		return fail(http.StatusConflict, protocol.CodeConflict, msg, map[string]any{"space_id": id})
	}
	if dept := gs[0].DeptID; dept.Valid {
		rows, err := s.ensure(ctx, protocol.SpaceKindDept, []int64{dept.Int64})
		if err != nil {
			return nil, err
		}
		return nil, taken(rows[0].ID, "部门群的群文件就是部门空间，不能另开群空间")
	}
	ref := db.SpacesByOwnerParams{Kind: protocol.SpaceKindGroup, Refs: []int64{convID}}
	rows, err := s.q.SpacesByOwner(ctx, ref)
	switch {
	case err != nil:
		return nil, err
	case len(rows) > 0:
		return nil, taken(rows[0].ID, "这个群已经开启了群空间")
	case gs[0].OwnerID.Int64 != a.UserID:
		return nil, errForbidden("只有群主可以开启群空间")
	}
	quota, err := s.quota(ctx, protocol.SpaceKindGroup)
	if err != nil {
		return nil, err
	}
	id, err := s.q.InsertGroupSpace(ctx, db.InsertGroupSpaceParams{OwnerRef: convID, QuotaBytes: quota, CreatedAt: s.now()})
	if mysql.IsDuplicateKey(err) { // 群主在两个终端上同时点了开启
		if rows, err = s.q.SpacesByOwner(ctx, ref); err != nil || len(rows) == 0 {
			return nil, errors.Join(err, errNotFound())
		}
		return nil, taken(rows[0].ID, "这个群已经开启了群空间")
	} else if err != nil {
		return nil, err
	}
	s.auditor.Record(ctx, auth.AuditEntry{Action: "space.open", ActorID: a.UserID, Target: "space:" + strconv.FormatInt(id, 10), IP: a.IP,
		TargetLabel: gs[0].Name + "群空间", Summary: "开启“" + gs[0].Name + "”的群空间",
		Detail: map[string]any{"space_id": id, "conv_id": convID}})
	users, err := s.q.ActiveMemberIDs(ctx, convID)
	if err != nil {
		s.log.WarnContext(ctx, "取群成员失败，没有推送 space_updated", "space_id", id, "err", err)
	}
	s.pushUpdated(id, users)
	return s.Get(ctx, a.UserID, id)
}
