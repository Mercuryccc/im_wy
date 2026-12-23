package space

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

var permRank = map[string]int{protocol.SpacePermAdmin: 1, protocol.SpacePermReadOnly: 2, protocol.SpacePermReadWrite: 3}

// memberAdmin 检查 v 能不能设置空间的成员权限：个人空间没有成员设置，其他空间要是空间管理员。
func memberAdmin(v *viewer, sp *space) error {
	switch perm := v.perm(sp); {
	case perm == "":
		return errNotFound()
	case sp.Kind == protocol.SpaceKindPersonal:
		return invalid("space_id", "personal")
	case perm != protocol.SpacePermAdmin:
		return errForbidden("只有空间管理员可以设置成员权限")
	}
	return nil
}

// memberPerms 是能访问空间的全部人和各自的权限，和逐人用 viewer.perm 判断的结果一致。
func memberPerms(ctx context.Context, q *db.Queries, v *viewer, sp *space) (map[int64]string, error) {
	users, err := accessors(ctx, q, v.snap, sp)
	if err != nil {
		return nil, err
	}
	readonly, err := q.SpaceReadonlyUsers(ctx, sp.ID)
	if err != nil {
		return nil, err
	}
	admins := []int64{sp.group.OwnerID.Int64}
	if sp.Kind == protocol.SpaceKindDept {
		if admins, err = q.DeptAdmins(ctx, v.snap.Ancestors(sp.OwnerRef)); err != nil {
			return nil, err
		}
	}
	out := make(map[int64]string, len(users))
	for _, id := range users {
		out[id] = protocol.SpacePermReadWrite
	}
	for _, id := range readonly {
		if out[id] != "" {
			out[id] = protocol.SpacePermReadOnly
		}
	}
	for _, id := range admins {
		if out[id] != "" {
			out[id] = protocol.SpacePermAdmin
		}
	}
	return out, nil
}

// memberKey 是成员列表的排序键，也是游标：先按权限，再按姓名的拼音，最后按 ID。
type memberKey struct {
	Rank int    `json:"r"`
	Name string `json:"n"`
	ID   int64  `json:"i"`
}

func (k memberKey) compare(o memberKey) int {
	return cmp.Or(k.Rank-o.Rank, strings.Compare(k.Name, o.Name), cmp.Compare(k.ID, o.ID))
}

// Members 是部门空间、群空间的成员和权限（spaces.md「GET /api/v1/spaces/{space_id}/members」）。
func (s *Service) Members(ctx context.Context, userID, spaceID int64, req protocol.SpaceMembersQuery) (*protocol.SpaceMembersResponse, error) {
	v, sp, err := s.open(ctx, userID, spaceID)
	if err != nil {
		return nil, err
	}
	if err := memberAdmin(v, sp); err != nil {
		return nil, err
	}
	if req.Perm != "" && permRank[req.Perm] == 0 {
		return nil, invalid("perm", "invalid")
	}
	n, err := pageSize(req.Limit, pageDefault, pageMax)
	if err != nil {
		return nil, err
	}
	var after memberKey // 零值排在所有人前面
	if req.Cursor != "" {
		if err := decodeCursor(req.Cursor, &after); err != nil {
			return nil, err
		}
	}
	perms, err := memberPerms(ctx, s.q, v, sp)
	if err != nil {
		return nil, err
	}
	kw := strings.ToLower(strings.TrimSpace(req.Keyword))
	var keys []memberKey
	for id, perm := range perms {
		u, ok := v.snap.User(id)
		if !ok || req.Perm != "" && perm != req.Perm {
			continue
		}
		full, initials := v.snap.PinyinOf(id)
		if !strings.Contains(strings.ToLower(u.DisplayName), kw) && !strings.Contains(full, kw) && !strings.Contains(initials, kw) &&
			!strings.Contains(strings.ToLower(u.Username), kw) {
			continue
		}
		if k := (memberKey{Rank: permRank[perm], Name: full, ID: id}); k.compare(after) > 0 {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, memberKey.compare)
	resp := &protocol.SpaceMembersResponse{Items: []protocol.SpaceMember{}}
	if len(keys) > n {
		keys = keys[:n]
		resp.NextCursor = encodeCursor(keys[n-1])
	}
	for _, k := range keys {
		resp.Items = append(resp.Items, protocol.SpaceMember{User: userRef(v.snap, k.ID), Perm: perms[k.ID]})
	}
	return resp, nil
}

// SetMember 把成员设为只读或恢复读写（spaces.md「PATCH /api/v1/spaces/{space_id}/members/{user_id}」）。
func (s *Service) SetMember(ctx context.Context, a Actor, spaceID, userID int64, perm string) (out *protocol.SpaceMember, err error) {
	err = s.write(ctx, a, spaceID, func(c *change) error {
		if err := memberAdmin(c.v, c.sp); err != nil {
			return err
		}
		if perm != protocol.SpacePermReadOnly && perm != protocol.SpacePermReadWrite {
			return invalid("perm", "invalid")
		}
		perms, err := memberPerms(ctx, c.q, c.v, c.sp)
		if err != nil {
			return err
		}
		switch perms[userID] {
		case protocol.SpacePermAdmin:
			return errForbidden("不能修改空间管理员的权限")
		case "":
			return fail(http.StatusNotFound, protocol.CodeNotFound, "这个人不是空间成员", nil)
		}
		if perm == protocol.SpacePermReadOnly {
			err = c.q.SetSpaceReadonly(ctx, db.SetSpaceReadonlyParams{SpaceID: spaceID, UserID: userID, CreatedAt: c.now})
		} else {
			err = c.q.ClearSpaceReadonly(ctx, db.ClearSpaceReadonlyParams{SpaceID: spaceID, UserID: userID})
		}
		if err != nil {
			return err
		}
		if perms[userID] != perm {
			who := userRef(c.v.snap, userID).DisplayName
			c.record("space.set_perm", 0, "修改 "+who+" 的权限", map[string]any{"user_id": userID, "perm": perm})
			c.updated = []int64{userID}
		}
		out = &protocol.SpaceMember{User: userRef(c.v.snap, userID), Perm: perm}
		return nil
	})
	return out, err
}
