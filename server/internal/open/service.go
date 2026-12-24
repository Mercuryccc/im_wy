// Package open 是开放平台（docs/api/http/apps.md、docs/api/open.md）。
// 现在有应用表、本系统自带的应用和应用信息查询；登记应用、凭证和开放接口随后实现。
package open

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// Service 是开放平台的业务。
type Service struct {
	db *sql.DB
}

// New 返回 Service。
func New(conn *sql.DB) *Service { return &Service{db: conn} }

// canDo 是登记的应用按权限范围生成的“能做什么”，按这个顺序显示。
var canDo = []struct{ scope, text string }{
	{protocol.OpenScopeMsgSend, "给你发通知和卡片消息"},
	{protocol.OpenScopeContactRead, "读取通讯录里的姓名、部门和工号"},
	{protocol.OpenScopeFileUpload, "在消息里发送文件"},
	{protocol.OpenScopeSSOLogin, "用你的账号登录该系统"},
}

// Names 返回应用的名称；没有的不返回。
func (s *Service) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	list, err := s.Profiles(ctx, ids)
	out := make(map[int64]string, len(list))
	for _, p := range list {
		out[p.ID] = p.Name
	}
	return out, err
}

// Profiles 返回应用的显示信息，按 ids 的顺序；没有的不返回，停用的也返回（旧消息仍要显示名称）。
func (s *Service) Profiles(ctx context.Context, ids []int64) ([]protocol.OpenAppProfile, error) {
	found := map[int64]protocol.OpenAppProfile{}
	var registered []int64
	for _, id := range ids {
		if p, ok := Builtin(id); ok {
			found[id] = p
		} else {
			registered = append(registered, id)
		}
	}
	if len(registered) > 0 {
		rows, err := db.New(s.db).AppProfiles(ctx, registered)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			var scopes []string
			if err := json.Unmarshal(r.Scopes, &scopes); err != nil {
				return nil, fmt.Errorf("应用 %d 的权限范围：%w", r.ID, err)
			}
			p := protocol.OpenAppProfile{ID: r.ID, Name: r.Name, Desc: r.Description, CanDo: []string{}, CannotDo: noReply, Status: r.Status}
			if r.IconVersion > 0 {
				p.IconURL = fmt.Sprintf("/api/v1/apps/%d/icon?v=%d", r.ID, r.IconVersion)
			}
			for _, c := range canDo {
				if slices.Contains(scopes, c.scope) {
					p.CanDo = append(p.CanDo, c.text)
				}
			}
			found[r.ID] = p
		}
	}
	list := make([]protocol.OpenAppProfile, 0, len(found))
	for _, id := range ids {
		if p, ok := found[id]; ok {
			list = append(list, p)
			delete(found, id) // 重复的 ID 只返回一次
		}
	}
	return list, nil
}
