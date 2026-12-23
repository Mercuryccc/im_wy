package space

import (
	"context"
	"slices"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// space 是一个空间；群空间另带所属的群。
type space struct {
	db.Space
	group db.SpaceGroupsRow // 只有群空间有
}

// viewer 是判断一个人的权限要用的数据：组织快照、他管理的部门、把他设为只读的空间。
type viewer struct {
	id       int64
	snap     *org.Snapshot
	admin    []int64
	readonly []int64
}

func newViewer(ctx context.Context, q *db.Queries, snap *org.Snapshot, userID int64) (*viewer, error) {
	v := &viewer{id: userID, snap: snap}
	var err error
	if v.admin, err = q.AdminDepts(ctx, userID); err != nil {
		return nil, err
	}
	v.readonly, err = q.ReadonlySpaces(ctx, userID)
	return v, err
}

// viewer 取最新的组织快照和 userID 的权限数据。
func (s *Service) viewer(ctx context.Context, userID int64) (*viewer, error) {
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return newViewer(ctx, s.q, snap, userID)
}

// manages 报告这个人是不是部门 deptID 的部门管理员：管理范围含被任命部门的下级部门。
func (v *viewer) manages(deptID int64) bool {
	return slices.ContainsFunc(v.snap.Ancestors(deptID), func(id int64) bool { return slices.Contains(v.admin, id) })
}

// state 是空间状态（spaces.md「空间状态」），按部门、群、账号的当前数据算。
func (sp *space) state(snap *org.Snapshot) string {
	switch sp.Kind {
	case protocol.SpaceKindDept:
		if !snap.Live(sp.OwnerRef) {
			return protocol.SpaceStateDeptDeleted
		}
	case protocol.SpaceKindGroup: // 解散时全部成员（含群主）的状态改为 dissolved；群不存在时也没有人能访问
		if sp.group.OwnerStatus.String != protocol.ConvStatusActive {
			return protocol.SpaceStateGroupDissolved
		}
	case protocol.SpaceKindPersonal:
		if !snap.Active(sp.OwnerRef) {
			return protocol.SpaceStateOwnerDisabled
		}
	}
	return protocol.SpaceStateActive
}

// perm 是这个人对整个空间的权限（不含共享）：admin、readwrite、readonly，没有权限时为空。sp.group 要按这个人取。
// 系统管理员在这里没有额外权限。
func (v *viewer) perm(sp *space) string {
	if !v.snap.Active(v.id) {
		return ""
	}
	switch sp.state(v.snap) {
	case protocol.SpaceStateActive:
	case protocol.SpaceStateGroupDissolved: // 解散时的群主保留只读
		if sp.group.OwnerID.Valid && sp.group.OwnerID.Int64 == v.id {
			return protocol.SpacePermReadOnly
		}
		return ""
	default:
		return ""
	}
	admin, member := false, false
	switch sp.Kind {
	case protocol.SpaceKindDept:
		admin = v.manages(sp.OwnerRef)
		member = slices.Contains(v.snap.DeptsOf(v.id), sp.OwnerRef)
	case protocol.SpaceKindGroup:
		member = sp.group.MyStatus.String == protocol.ConvStatusActive
		admin = member && sp.group.OwnerID.Int64 == v.id
	case protocol.SpaceKindPersonal:
		admin = sp.OwnerRef == v.id
	}
	switch {
	case admin:
		return protocol.SpacePermAdmin
	case !member:
		return ""
	case slices.Contains(v.readonly, sp.ID):
		return protocol.SpacePermReadOnly
	}
	return protocol.SpacePermReadWrite
}

// withGroups 给群空间补上所属的群和 userID 在群里的状态。
func withGroups(ctx context.Context, q *db.Queries, rows []db.Space, userID int64) ([]space, error) {
	var ids []int64
	for _, r := range rows {
		if r.Kind == protocol.SpaceKindGroup {
			ids = append(ids, r.OwnerRef)
		}
	}
	groups := map[int64]db.SpaceGroupsRow{}
	if len(ids) > 0 {
		gs, err := q.SpaceGroups(ctx, db.SpaceGroupsParams{UserID: userID, Ids: ids})
		if err != nil {
			return nil, err
		}
		for _, g := range gs {
			groups[g.ID] = g
		}
	}
	out := make([]space, len(rows))
	for i, r := range rows {
		out[i].Space = r
		if r.Kind == protocol.SpaceKindGroup {
			out[i].group = groups[r.OwnerRef]
		}
	}
	return out, nil
}

// accessors 返回能访问整个空间的人：成员、空间管理员、个人空间的主人、群解散后的原群主。推送用。
func (s *Service) accessors(ctx context.Context, snap *org.Snapshot, sp *space) ([]int64, error) {
	switch sp.state(snap) {
	case protocol.SpaceStateActive:
	case protocol.SpaceStateGroupDissolved:
		if sp.group.OwnerID.Valid {
			return []int64{sp.group.OwnerID.Int64}, nil
		}
		return nil, nil
	default:
		return nil, nil
	}
	switch sp.Kind {
	case protocol.SpaceKindDept:
		users := snap.ActiveIn(sp.OwnerRef)
		admins, err := s.q.DeptAdmins(ctx, snap.Ancestors(sp.OwnerRef))
		if err != nil {
			return nil, err
		}
		for _, id := range admins {
			if snap.Active(id) && !slices.Contains(users, id) {
				users = append(users, id)
			}
		}
		return users, nil
	case protocol.SpaceKindGroup:
		return s.q.ActiveMemberIDs(ctx, sp.OwnerRef)
	}
	return []int64{sp.OwnerRef}, nil
}
