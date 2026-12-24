package sso

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 后台的统一认证页（docs/api/http/apps.md「系统管理员：统一认证」）。

// keyKeep 是轮换后旧密钥还留多久供验签。
const keyKeep = 24 * time.Hour

var (
	ttlOptions  = []int{4 * 3600, 8 * 3600, 12 * 3600}
	idleOptions = []int{1800, 3600, 2 * 3600, 4 * 3600}
)

// Actor 是操作的系统管理员。
type Actor struct {
	UserID int64
	IP     string
}

func (a Actor) entry(action, summary string, detail map[string]any) auth.AuditEntry {
	return auth.AuditEntry{Action: action, ActorID: a.UserID, Role: protocol.AuthRoleSysadmin, IP: a.IP, Target: "settings:sso", TargetLabel: "统一认证",
		Summary: summary, Detail: detail}
}

// overview 是统一认证页的全部数据，issuer 是签发方。
func (s *Service) overview(ctx context.Context, issuer string) (*protocol.SSOOverview, error) {
	st, err := s.Sessions.settings.SSOSettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	keys, err := s.keyInfo(ctx)
	if err != nil {
		return nil, err
	}
	apps, err := s.Apps.Apps(ctx)
	if err != nil {
		return nil, err
	}
	y, m, d := s.now().Local().Date()
	counts, err := s.q.CountSSOLogins(ctx, time.Date(y, m, d, 0, 0, 0, 0, time.Local).UTC())
	if err != nil {
		return nil, err
	}
	v := &protocol.SSOOverview{Issuer: issuer, DiscoveryURL: issuer + "/.well-known/openid-configuration", CASURL: issuer + "/cas", Settings: st, Keys: *keys,
		Apps: []protocol.SSOConnectedApp{}}
	today := map[string]int{}
	for _, r := range counts {
		v.Today.Logins += int(r.Total)
		v.Today.Rejected += int(r.Rejected)
		today[r.Target] = int(r.Total)
	}
	for _, a := range apps.Items {
		if !slices.Contains(a.Scopes, protocol.OpenScopeSSOLogin) {
			continue
		}
		x := protocol.SSOConnectedApp{App: protocol.OpenAppRef{ID: a.ID, Name: a.Name}, IconURL: a.IconURL, Protocol: a.SSOProtocol, VisibleScope: a.VisibleScope,
			TodayLogins: today[appTarget(a.ID)], Status: a.Status}
		if a.SSOProtocol == protocol.SSOProtocolOIDC {
			x.ClientID = a.AppID
		} else if len(a.RedirectURIs) > 0 {
			x.ServiceURL = a.RedirectURIs[0]
		}
		v.Apps = append(v.Apps, x)
	}
	return v, nil
}

// setSettings 整体替换统一认证设置，立即生效。
func (s *Service) setSettings(ctx context.Context, who Actor, v protocol.SSOSettings) error {
	bad := map[string]string{}
	if !slices.Contains(ttlOptions, v.SessionTTL) {
		bad["session_ttl"] = "invalid"
	}
	if !slices.Contains(idleOptions, v.IdleTimeout) {
		bad["idle_timeout"] = "invalid"
	} else if v.IdleTimeout > v.SessionTTL {
		bad["idle_timeout"] = "greater_than_session_ttl"
	}
	if len(bad) > 0 {
		return invalidFields(bad)
	}
	old, err := s.Sessions.settings.SetSSO(ctx, who.UserID, v)
	if err != nil {
		return err
	}
	if changes := audit.Changes(old, v); len(changes) > 0 {
		s.Auditor.Record(ctx, who.entry("sso.settings.update", "修改统一认证设置", map[string]any{"changes": changes}))
	}
	return nil
}

func (s *Service) keyInfo(ctx context.Context) (*protocol.SSOKeys, error) {
	list, err := s.keys(ctx)
	if err != nil {
		return nil, err
	}
	info := func(k *key) protocol.SSOKeyInfo {
		return protocol.SSOKeyInfo{Kid: k.kid, Alg: signAlg, CreatedAt: k.createdAt}
	}
	v := &protocol.SSOKeys{Current: info(list[0])}
	if len(list) > 1 {
		old := info(list[1])
		old.ExpiresAt, v.Previous = &list[1].expiresAt, &old
	}
	return v, nil
}

// rotate 换一把签名密钥，马上用新的；原来那把留 24 小时供验签，更早的立即删除。
func (s *Service) rotate(ctx context.Context, who Actor) (*protocol.SSOKeys, error) {
	if _, err := s.keys(ctx); err != nil { // 一把都没有时先生成
		return nil, err
	}
	der, err := newKey() // 要花一点时间，不占着锁
	if err != nil {
		return nil, err
	}
	var kid, old string
	if err := s.inTx(ctx, func(q *db.Queries) error {
		rows, err := q.LockSSOKeys(ctx)
		if err != nil {
			return err
		}
		n := 1
		for _, r := range rows {
			if !r.ExpiresAt.Valid {
				old = r.Kid
			}
			if seq, ok := strings.CutPrefix(r.Kid, s.keyDay()); ok {
				v, _ := strconv.Atoi(seq)
				n = max(n, v+1)
			}
		}
		if err := errors.Join(q.DeleteOldSSOKeys(ctx), q.ExpireSSOKey(ctx, nullTime(s.now().Add(keyKeep)))); err != nil {
			return err
		}
		kid, err = s.addKey(ctx, q, der, n)
		return err
	}); err != nil {
		return nil, err
	}
	s.Auditor.Record(ctx, who.entry("sso.key.rotate", fmt.Sprintf("轮换统一认证的签名密钥，新密钥 %s，旧密钥 %s 保留 24 小时", kid, old), map[string]any{"kid": kid, "old_kid": old}))
	return s.keyInfo(ctx)
}

// SetAdmin 接上后台的接口：sysadmin 只放行系统管理员（admin.Handler.SysadminOnly），user 从请求上下文取当前用户 ID；不接时没有这些接口。
func (h *Handler) SetAdmin(sysadmin []gin.HandlerFunc, user func(*gin.Context) int64) {
	h.sysadmin, h.user = sysadmin, user
}

func (h *Handler) registerAdmin(r *gin.Engine) {
	if h.user == nil {
		return
	}
	g := r.Group("/api/v1/admin/sso", h.sysadmin...)
	handle := func(method, path string, fn func(c *gin.Context, who Actor) (any, error)) {
		g.Handle(method, path, func(c *gin.Context) {
			v, err := fn(c, Actor{UserID: h.user(c), IP: c.ClientIP()})
			if err != nil {
				h.fail(c, err)
				return
			}
			c.JSON(http.StatusOK, v)
		})
	}
	handle(http.MethodGet, "", func(c *gin.Context, _ Actor) (any, error) {
		return h.svc.overview(c.Request.Context(), h.svc.issuer(c.Request))
	})
	handle(http.MethodPut, "/settings", func(c *gin.Context, who Actor) (any, error) {
		var v protocol.SSOSettings
		given := map[string]json.RawMessage{}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, formMax))
		if err != nil || json.Unmarshal(body, &v) != nil || json.Unmarshal(body, &given) != nil {
			return nil, invalidFields(map[string]string{"body": "invalid_json"})
		}
		for _, f := range []string{"slo_enabled", "workbench_login_enabled"} { // 漏了或者传 null 会当成关闭
			if raw := given[f]; raw == nil || string(raw) == "null" {
				return nil, invalidFields(map[string]string{f: "required"})
			}
		}
		return v, h.svc.setSettings(c.Request.Context(), who, v)
	})
	handle(http.MethodGet, "/logins", func(c *gin.Context, who Actor) (any, error) {
		var q protocol.SSOLoginsQuery
		if c.ShouldBindQuery(&q) != nil {
			return nil, invalidFields(map[string]string{"query": "invalid"})
		}
		return h.svc.logins(c.Request.Context(), who, q)
	})
	handle(http.MethodPost, "/keys/rotate", func(c *gin.Context, who Actor) (any, error) { return h.svc.rotate(c.Request.Context(), who) })
}
