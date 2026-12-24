package open

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 统一认证（sso 包）要用的应用信息。应用每次都重新读，停用、改设置立即生效；名称（部门、人员、群）不补。

// ClientApp 按 app_id（OIDC 的 client_id）返回应用；没有时为 nil。
func (s *Service) ClientApp(ctx context.Context, appID string) (*protocol.OpenApp, error) {
	r, err := s.secrets(ctx, appID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return s.RegisteredApp(ctx, r.ID)
}

// RegisteredApp 按数字 ID 返回登记的应用；没有时为 nil。
func (s *Service) RegisteredApp(ctx context.Context, id int64) (*protocol.OpenApp, error) {
	list, err := s.apps(ctx, id)
	if err != nil || id <= 0 || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// CASApp 按 CAS 的 service 返回登记了这个地址的应用，能用 CAS 登录的优先；没有时为 nil。
func (s *Service) CASApp(ctx context.Context, service string) (*protocol.OpenApp, error) {
	list, err := s.apps(ctx, 0)
	if err != nil {
		return nil, err
	}
	var found *protocol.OpenApp
	for i := range list {
		a := &list[i]
		if !slices.Contains(a.RedirectURIs, bare(service)) {
			continue
		}
		if HasSSO(a, protocol.SSOProtocolCAS) {
			return a, nil
		}
		if found == nil {
			found = a
		}
	}
	return found, nil
}

// bare 去掉地址里的查询参数和片段：CAS 客户端会在 service 里带当前页面的参数。
func bare(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		return raw[:i]
	}
	return raw
}

// Registered 报告 uri 是不是应用登记的回跳地址：OIDC 要完全相同，CAS 去掉查询参数和片段再比。
func Registered(a *protocol.OpenApp, uri string) bool {
	if a.SSOProtocol == protocol.SSOProtocolCAS {
		uri = bare(uri)
	}
	return slices.Contains(a.RedirectURIs, uri)
}

// SecretOK 核对应用的凭证，轮换后还没失效的旧凭证也算。
func (s *Service) SecretOK(ctx context.Context, appID, secret string) (bool, error) {
	r, err := s.secrets(ctx, appID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return s.secretOK(appID, secret, r)
}

// SignInScope 返回判断一个人在不在应用的可登录范围（也就是可见范围）里的函数。系统内置管理员没有部门，范围是全部人员时才在。
// 读组织数据要用一条连接，所以要在开事务以前取，事务里只用来判断。
func (s *Service) SignInScope(ctx context.Context, a *protocol.OpenApp) (func(userID int64) bool, error) {
	if a.VisibleScope.All {
		return func(int64) bool { return true }, nil
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return func(userID int64) bool { return inScope(snap, &a.VisibleScope, userID) }, nil
}

// OnWorkbench 返回这个人工作台上的接入系统，按登记先后：启用、能单点登录、登记了工作台首页，人在可登录范围内。appID 不为 0 时只看这一个。
func (s *Service) OnWorkbench(ctx context.Context, userID, appID int64) ([]protocol.OpenApp, error) {
	list, err := s.apps(ctx, appID)
	if err != nil {
		return nil, err
	}
	var out []protocol.OpenApp
	for _, a := range slices.Backward(list) { // apps 是新登记的在前
		if a.HomeURL == "" || !HasSSO(&a, a.SSOProtocol) {
			continue
		}
		in, err := s.SignInScope(ctx, &a)
		if err != nil {
			return nil, err
		}
		if in(userID) {
			out = append(out, a)
		}
	}
	return out, nil
}

// PublicOrigin 报告 origin（浏览器的 Origin 请求头）是不是某个启用中的 OIDC 公开客户端的来源，也就是它登记的回跳地址所在的网站。
func (s *Service) PublicOrigin(ctx context.Context, origin string) (bool, error) {
	list, err := s.apps(ctx, 0)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(list, func(a protocol.OpenApp) bool { return OwnsOrigin(&a, origin) }), nil
}

// OwnsOrigin 报告应用是不是启用中的 OIDC 公开客户端，并且登记的回跳地址里有 origin 这个来源的。
func OwnsOrigin(a *protocol.OpenApp, origin string) bool {
	return a.OIDCPublicClient && HasSSO(a, protocol.SSOProtocolOIDC) && slices.ContainsFunc(a.RedirectURIs, func(v string) bool {
		u, err := url.Parse(v)
		return err == nil && origin == u.Scheme+"://"+strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	})
}

// Touch 更新应用的最近调用时间；失败只写日志。
func (s *Service) Touch(ctx context.Context, a *protocol.OpenApp, at time.Time) {
	if a.LastCalledAt != nil && at.Sub(*a.LastCalledAt) < touchMinimum {
		return
	}
	if err := s.q.TouchApp(ctx, db.TouchAppParams{LastCalledAt: nullTime(at), ID: a.ID}); err != nil {
		slog.WarnContext(ctx, "没能更新应用的最近调用时间", "app_id", a.ID, "err", err)
	}
}

// HasSSO 报告应用能不能用这种协议单点登录：没有停用，有 sso:login，协议相同。
func HasSSO(a *protocol.OpenApp, proto string) bool {
	return a.Status == protocol.OpenAppStatusActive && slices.Contains(a.Scopes, protocol.OpenScopeSSOLogin) && a.SSOProtocol == proto
}
