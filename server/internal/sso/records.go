package sso

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/protocol"
)

// recordEvents 是算作“最近登录”的动作和对应的事件。
var recordEvents = map[string]string{"sso.login": protocol.SSOEventLogin, "sso.logout": protocol.SSOEventLogout, "sso.logout_notify": protocol.SSOEventLogoutNotify}

// logins 查单点登录、单点退出和退出通知的记录，从新到旧。写一条 sso.login_record.query（翻页见 audit.NewView）。
func (s *Service) logins(ctx context.Context, who Actor, q protocol.SSOLoginsQuery) (*protocol.SSOLoginsResponse, error) {
	page, bad, err := audit.AppRecords(ctx, s.q, s.now(), audit.AppQuery{Actions: []string{"sso.login", "sso.logout", "sso.logout_notify"},
		From: q.From, To: q.To, AppID: q.AppID, Result: q.Result, Limit: q.Limit, Cursor: q.Cursor})
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	} else if err != nil {
		return nil, err
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	apps, err := s.Apps.Names(ctx, page.AppIDs)
	if err != nil {
		return nil, err
	}
	resp := &protocol.SSOLoginsResponse{Items: []protocol.SSOLoginRecord{}, NextCursor: page.Next, Total: page.Total, Rejected: page.Failed}
	for _, r := range page.Records {
		d := r.Detail
		v := protocol.SSOLoginRecord{ID: r.ID, At: r.At, Username: d.Username, Protocol: d.Protocol, Event: recordEvents[r.Action], Method: d.Method, Result: d.Result, IP: r.Ip}
		id := cmp.Or(r.ActorID, d.UserID)
		if user, ok := strings.CutPrefix(r.Target, "user:"); ok { // 单点退出：操作人可能是系统
			id, _ = strconv.ParseInt(user, 10, 64)
		}
		if u, ok := snap.User(id); ok {
			v.User = &protocol.UserRef{ID: id, DisplayName: u.DisplayName}
		}
		if r.AppID != 0 {
			v.App = &protocol.OpenAppRef{ID: r.AppID, Name: cmp.Or(apps[r.AppID], d.AppName)}
		}
		resp.Items = append(resp.Items, v)
	}
	filter := q
	filter.Cursor, filter.Limit = "", 0
	if audit.NewView(ctx, s.KV, q.Cursor == "", who.UserID, "sso.login_record.query", filter) {
		s.Auditor.Record(ctx, auth.AuditEntry{Action: "sso.login_record.query", ActorID: who.UserID, Role: protocol.AuthRoleSysadmin, IP: who.IP,
			Summary: fmt.Sprintf("查看统一认证的最近登录，本页 %d 条", len(page.Records)), Detail: audit.Details(q)})
	}
	return resp, nil
}
