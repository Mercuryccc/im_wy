package open

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 应用的登记和修改（docs/api/http/apps.md「系统管理员：应用」）。

// oldSecretTTL 是轮换后旧凭证还能用多久。
const oldSecretTTL = 24 * time.Hour

// tokenTTL 是访问令牌的有效时间。
const tokenTTL = 2 * time.Hour

// Create 登记应用，返回只显示这一次的凭证。
func (s *Service) Create(ctx context.Context, who Actor, req protocol.OpenAppCreateRequest) (*protocol.OpenAppCreateResponse, error) {
	fields := map[string]string{}
	if req.AppID != "" && !appIDPattern.MatchString(req.AppID) {
		fields["app_id"] = "invalid"
	}
	if err := s.check(ctx, &req, protocol.OpenAppCreateRequest{}, fields); err != nil {
		return nil, err
	}
	if req.AppID == "" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		req.AppID = "app" + hex.EncodeToString(b)
	}
	c, err := columnsOf(req)
	if err != nil {
		return nil, err
	}
	secret := newSecret()
	resp := &protocol.OpenAppCreateResponse{AppSecret: secret}
	// 登记和读回在一个事务里：凭证只显示这一次，登记成了却没读回来就再也看不到了
	err = s.inTx(ctx, func(t *Service) error {
		id, err := t.q.InsertApp(ctx, db.InsertAppParams{AppID: req.AppID, Name: req.Name, Description: req.Desc, Contact: req.Contact, Scopes: c.scopes, VisibleScope: c.visible,
			GroupIds: c.groups, IpAllowlist: c.ips, RedirectUris: c.redirects, LogoutUrl: req.LogoutURL, HomeUrl: req.HomeURL, SsoProtocol: req.SSOProtocol,
			OidcPublicClient: req.OIDCPublicClient, SecretEnc: s.seal(req.AppID, secret), SecretLast4: last4(secret), CreatedBy: who.UserID, CreatedAt: s.now()})
		if err != nil {
			return duplicate(err)
		}
		a, err := t.App(ctx, id)
		if err == nil {
			resp.App = *a
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.record(context.WithoutCancel(ctx), who, "open.app.create", resp.App.ID, req.Name, "登记应用 "+req.Name, map[string]any{"app": req})
	return resp, nil
}

// Update 修改应用，只改请求里出现的字段；什么都没变时不写操作日志。
func (s *Service) Update(ctx context.Context, who Actor, id int64, req protocol.OpenAppUpdateRequest) (*protocol.OpenApp, error) {
	return s.change(ctx, who, id, func(t *Service, a *protocol.OpenApp) (*entry, error) {
		old := settingsOf(a)
		v := old
		set(&v.Name, req.Name)
		set(&v.Desc, req.Desc)
		set(&v.Contact, req.Contact)
		set(&v.Scopes, req.Scopes)
		set(&v.GroupIDs, req.GroupIDs)
		set(&v.IPAllowlist, req.IPAllowlist)
		set(&v.RedirectURIs, req.RedirectURIs)
		set(&v.LogoutURL, req.LogoutURL)
		set(&v.HomeURL, req.HomeURL)
		set(&v.SSOProtocol, req.SSOProtocol)
		set(&v.OIDCPublicClient, req.OIDCPublicClient)
		if req.VisibleScope != nil {
			v.VisibleScope = req.VisibleScope
		}
		if err := t.check(ctx, &v, old, map[string]string{}); err != nil {
			return nil, err
		}
		changes := audit.Changes(appFacts{old, old.OIDCPublicClient}, appFacts{v, v.OIDCPublicClient})
		if len(changes) == 0 {
			return nil, nil
		}
		c, err := columnsOf(v)
		if err != nil {
			return nil, err
		}
		err = t.q.UpdateApp(ctx, db.UpdateAppParams{Name: v.Name, Description: v.Desc, Contact: v.Contact, Scopes: c.scopes, VisibleScope: c.visible, GroupIds: c.groups,
			IpAllowlist: c.ips, RedirectUris: c.redirects, LogoutUrl: v.LogoutURL, HomeUrl: v.HomeURL, SsoProtocol: v.SSOProtocol, OidcPublicClient: v.OIDCPublicClient,
			UpdatedAt: s.now(), ID: id})
		return &entry{"open.app.update", "修改应用 " + v.Name, map[string]any{"changes": changes}}, duplicate(err)
	})
}

// settingsOf 是 a 里能改的设置。
func settingsOf(a *protocol.OpenApp) protocol.OpenAppCreateRequest {
	vs := a.VisibleScope
	return protocol.OpenAppCreateRequest{AppID: a.AppID, Name: a.Name, Desc: a.Desc, Contact: a.Contact, Scopes: a.Scopes, VisibleScope: &vs, GroupIDs: a.GroupIDs,
		IPAllowlist: a.IPAllowlist, RedirectURIs: a.RedirectURIs, LogoutURL: a.LogoutURL, HomeURL: a.HomeURL, SSOProtocol: a.SSOProtocol, OIDCPublicClient: a.OIDCPublicClient}
}

// appFacts 用来比较改动：请求的结构里 oidc_public_client 为 false 时省略，会被记成空。
type appFacts struct {
	protocol.OpenAppCreateRequest
	OIDCPublicClient bool `json:"oidc_public_client"`
}

func set[T any](dst, v *T) {
	if v != nil {
		*dst = *v
	}
}

// SetEnabled 停用或重新启用应用；已经是这个状态时什么也不做。停用后配置和凭证都保留。
func (s *Service) SetEnabled(ctx context.Context, who Actor, id int64, on bool) (*protocol.OpenApp, error) {
	return s.change(ctx, who, id, func(t *Service, a *protocol.OpenApp) (*entry, error) {
		now := s.now()
		p := db.SetAppStatusParams{Status: protocol.OpenAppStatusActive, UpdatedAt: now, ID: id}
		log := entry{"open.app.enable", "启用应用 " + a.Name, nil}
		if !on {
			p.Status, p.DisabledAt = protocol.OpenAppStatusDisabled, nullTime(now)
			log = entry{"open.app.disable", "停用应用 " + a.Name, nil}
		}
		if a.Status == p.Status {
			return nil, nil
		}
		if on { // 停用前签发的令牌不恢复。停用时留着：带着它们的请求要返回 app_disabled，不是 unauthorized
			if err := t.q.DeleteAppTokens(ctx, db.DeleteAppTokensParams{AppID: id, Before: now.Add(tokenTTL)}); err != nil {
				return nil, err
			}
		}
		return &log, t.q.SetAppStatus(ctx, p)
	})
}

// Rotate 换一个新凭证，现在的 24 小时内仍能用；更早的旧凭证立即失效，只留一个。
func (s *Service) Rotate(ctx context.Context, who Actor, id int64) (*protocol.OpenAppRotateSecretResponse, error) {
	resp := protocol.OpenAppRotateSecretResponse{AppSecret: newSecret()}
	_, err := s.change(ctx, who, id, func(t *Service, a *protocol.OpenApp) (*entry, error) {
		now := s.now()
		resp.OldSecretExpiresAt = now.Add(oldSecretTTL)
		return &entry{"open.app.secret_rotate", "轮换应用 " + a.Name + " 的凭证", map[string]any{"old_secret_expires_at": resp.OldSecretExpiresAt}},
			t.q.RotateAppSecret(ctx, db.RotateAppSecretParams{OldExpiresAt: nullTime(resp.OldSecretExpiresAt), SecretEnc: s.seal(a.AppID, resp.AppSecret),
				SecretLast4: last4(resp.AppSecret), UpdatedAt: now, ID: id})
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// entry 是改应用时要写的操作日志。
type entry struct {
	action, summary string
	detail          map[string]any
}

// change 在一个事务里锁住应用再执行 fn，fn 里用 t 读写；提交后写 fn 返回的操作日志（没有改动时返回 nil），返回改过的应用。
// 提交前就读好：轮换的新凭证只显示这一次，提交以后再读，读不到时新凭证就丢了。
func (s *Service) change(ctx context.Context, who Actor, id int64, fn func(t *Service, a *protocol.OpenApp) (*entry, error)) (*protocol.OpenApp, error) {
	var log *entry
	var name string
	var out *protocol.OpenApp
	err := s.inApp(ctx, id, func(t *Service) error {
		list, err := t.apps(ctx, id)
		if err != nil {
			return err
		}
		name = list[0].Name
		if log, err = fn(t, &list[0]); err != nil {
			return err
		}
		out, err = t.App(ctx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	if log != nil {
		s.record(context.WithoutCancel(ctx), who, log.action, id, name, log.summary, log.detail)
	}
	return out, nil
}

// inApp 在一个事务里锁住应用再执行 fn，fn 里用 t 读写。
func (s *Service) inApp(ctx context.Context, id int64, fn func(t *Service) error) error {
	return s.inTx(ctx, func(t *Service) error {
		if _, err := t.q.LockApp(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return errNoApp
		} else if err != nil {
			return err
		}
		return fn(t)
	})
}

// inTx 在一个事务里执行 fn，fn 里只用 t 读写。组织数据在开事务以前取好：
// 事务里再向连接池要一条连接，同时来的请求一多就把连接占满、互相等死。
func (s *Service) inTx(ctx context.Context, fn func(t *Service) error) error {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	t := &Service{Config: s.Config, q: s.q.WithTx(tx)}
	t.Org = fixedOrg{snap}
	if err := fn(t); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务：%w", err)
	}
	return nil
}

// fixedOrg 是已经取好的组织数据。
type fixedOrg struct{ snap *org.Snapshot }

func (f fixedOrg) Snapshot(context.Context) (*org.Snapshot, error) { return f.snap, nil }

// columns 是存成 JSON 的几列。
type columns struct{ scopes, visible, groups, ips, redirects json.RawMessage }

// columnsOf 把检查过的设置换成要存的 JSON。
func columnsOf(v protocol.OpenAppCreateRequest) (columns, error) {
	var c columns
	for _, x := range []struct {
		v   any
		out *json.RawMessage
	}{{v.Scopes, &c.scopes}, {v.VisibleScope, &c.visible}, {v.GroupIDs, &c.groups}, {v.IPAllowlist, &c.ips}, {v.RedirectURIs, &c.redirects}} {
		raw, err := json.Marshal(x.v)
		if err != nil {
			return c, err
		}
		*x.out = raw
	}
	return c, nil
}

// duplicate 把唯一键冲突换成 409。
func duplicate(err error) error {
	switch mysql.DuplicateKey(err) {
	case "uk_apps_name":
		return errNameTaken
	case "uk_apps_app_id":
		return fail(http.StatusConflict, protocol.CodeOpenAppIDTaken, "应用 ID 已被使用，请换一个", nil)
	}
	return err
}

// newSecret 生成应用凭证：sk_ 加 32 字节随机数。
func newSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "sk_" + base64.RawURLEncoding.EncodeToString(b)
}

func last4(secret string) string { return secret[len(secret)-4:] }

// seal 用主密钥加密应用的凭证；绑定应用 ID，换到别的应用下解不开。
func (s *Service) seal(appID, secret string) []byte {
	return s.Sealer.Seal("app_secret:"+appID, []byte(secret))
}

// record 写一条系统管理员操作应用的日志。
func (s *Service) record(ctx context.Context, who Actor, action string, id int64, name, summary string, detail map[string]any) {
	s.Auditor.Record(ctx, auth.AuditEntry{Action: action, ActorID: who.UserID, Role: protocol.AuthRoleSysadmin, IP: who.IP,
		Target: fmt.Sprintf("app:%d", id), TargetLabel: name, Summary: summary, Detail: detail})
}

func (s *Service) now() time.Time { return s.Now().UTC().Truncate(time.Millisecond) }
