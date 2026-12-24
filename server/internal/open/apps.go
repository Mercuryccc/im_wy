package open

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 应用的查看（docs/api/http/apps.md「系统管理员：应用」）。应用和凭证存在 apps 表；本系统自带的应用不在表里，所以查不到也改不了。

// Actor 是发起请求的人。
type Actor struct {
	UserID int64
	IP     string
}

// serverScopes 是服务端权限：有任一项就是服务端应用，能换访问令牌，IP 白名单必填。
var serverScopes = []string{protocol.OpenScopeMsgSend, protocol.OpenScopeContactRead, protocol.OpenScopeFileUpload}

func hasServer(scopes []string) bool {
	return slices.ContainsFunc(serverScopes, func(s string) bool { return slices.Contains(scopes, s) })
}

var errNoApp = fail(http.StatusNotFound, protocol.CodeNotFound, "应用不存在", nil)

// Apps 返回全部登记过的应用，新的在前。
func (s *Service) Apps(ctx context.Context) (*protocol.OpenAppListResponse, error) {
	list, err := s.apps(ctx, 0)
	if err != nil {
		return nil, err
	}
	if err := s.addNames(ctx, list); err != nil {
		return nil, err
	}
	return &protocol.OpenAppListResponse{Items: list}, nil
}

// App 返回一个应用。
func (s *Service) App(ctx context.Context, id int64) (*protocol.OpenApp, error) {
	list, err := s.apps(ctx, id)
	if err != nil {
		return nil, err
	}
	if id <= 0 || len(list) == 0 {
		return nil, errNoApp
	}
	return &list[0], s.addNames(ctx, list)
}

// apps 从库里读应用，id 为 0 时读全部；部门、人员和群的名称由 addNames 补。
func (s *Service) apps(ctx context.Context, id int64) ([]protocol.OpenApp, error) {
	rows, err := s.q.ListApps(ctx, db.ListAppsParams{ID: id})
	if err != nil {
		return nil, err
	}
	list := make([]protocol.OpenApp, len(rows))
	for i, r := range rows {
		a := protocol.OpenApp{ID: r.ID, AppID: r.AppID, Name: r.Name, IconURL: iconURL(r.ID, r.HasIcon, r.IconVersion), Desc: r.Description, Contact: r.Contact,
			LogoutURL: r.LogoutUrl, HomeURL: r.HomeUrl, SSOProtocol: r.SsoProtocol, OIDCPublicClient: r.OidcPublicClient, Status: r.Status, SecretLast4: r.SecretLast4,
			CreatedBy: protocol.UserRef{ID: r.CreatedBy}, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, DisabledAt: timePtr(r.DisabledAt), LastCalledAt: timePtr(r.LastCalledAt)}
		if r.OldSecretExpiresAt.Valid && s.Now().Before(r.OldSecretExpiresAt.Time) {
			a.OldSecretExpiresAt = &r.OldSecretExpiresAt.Time
		}
		for _, c := range []struct {
			raw json.RawMessage
			out any
		}{{r.Scopes, &a.Scopes}, {r.VisibleScope, &a.VisibleScope}, {r.GroupIds, &a.GroupIDs}, {r.IpAllowlist, &a.IPAllowlist}, {r.RedirectUris, &a.RedirectURIs}} {
			if err := json.Unmarshal(c.raw, c.out); err != nil {
				return nil, fmt.Errorf("应用 %d 的设置：%w", r.ID, err)
			}
		}
		a.Kinds = []string{}
		if hasServer(a.Scopes) {
			a.Kinds = append(a.Kinds, protocol.OpenAppKindServer)
		}
		if slices.Contains(a.Scopes, protocol.OpenScopeSSOLogin) {
			a.Kinds = append(a.Kinds, protocol.OpenAppKindSSO)
		}
		list[i] = a
	}
	return list, nil
}

// addNames 补上登记人、可见范围里的部门和人员、可发消息的群的名称；删除了的部门、停用了的人和解散了的群仍有名称。
func (s *Service) addNames(ctx context.Context, list []protocol.OpenApp) error {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return err
	}
	var ids []int64
	for _, a := range list {
		ids = append(ids, a.GroupIDs...)
	}
	groups, err := s.groups(ctx, ids)
	if err != nil {
		return err
	}
	for i := range list {
		a := &list[i]
		a.CreatedBy = userRef(snap, a.CreatedBy.ID)
		depts, users := []protocol.DeptRef{}, []protocol.UserRef{}
		for _, id := range a.VisibleScope.DeptIDs {
			ref := protocol.DeptRef{ID: id}
			if d, ok := snap.Dept(id); ok {
				ref.Name = d.Name
			}
			depts = append(depts, ref)
		}
		for _, id := range a.VisibleScope.UserIDs {
			users = append(users, userRef(snap, id))
		}
		a.VisibleScope.Depts, a.VisibleScope.Users = &depts, &users
		a.Groups = []protocol.OpenGroupRef{}
		for _, id := range a.GroupIDs {
			a.Groups = append(a.Groups, protocol.OpenGroupRef{ID: id, Name: groups[id].name})
		}
	}
	return nil
}

func userRef(snap *org.Snapshot, id int64) protocol.UserRef {
	ref := protocol.UserRef{ID: id}
	if u, ok := snap.User(id); ok {
		ref.DisplayName = u.DisplayName
	}
	return ref
}

// group 是一个群。
type group struct {
	name  string
	live  bool  // 没有解散；部门群对应的部门也还在
	dept  int64 // 部门群对应的部门
	owner int64
}

// groups 按会话 ID 查群；不是群聊的不返回。
func (s *Service) groups(ctx context.Context, ids []int64) (map[int64]group, error) {
	out := map[int64]group{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.OpenGroups(ctx, ids)
	if err != nil {
		return nil, err
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = group{name: r.Name, dept: r.DeptID.Int64, owner: r.OwnerID.Int64, live: r.Live && (!r.DeptID.Valid || snap.Live(r.DeptID.Int64))}
	}
	return out, nil
}
