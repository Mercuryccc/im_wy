package open

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

// 应用的登记和修改（docs/api/http/apps.md「系统管理员：应用」）。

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
	id, err := s.q.InsertApp(ctx, db.InsertAppParams{AppID: req.AppID, Name: req.Name, Description: req.Desc, Contact: req.Contact, Scopes: c.scopes, VisibleScope: c.visible,
		GroupIds: c.groups, IpAllowlist: c.ips, RedirectUris: c.redirects, LogoutUrl: req.LogoutURL, HomeUrl: req.HomeURL, SsoProtocol: req.SSOProtocol,
		OidcPublicClient: req.OIDCPublicClient, SecretEnc: s.seal(req.AppID, secret), SecretLast4: secret[len(secret)-4:], CreatedBy: who.UserID, CreatedAt: s.now()})
	if err != nil {
		return nil, duplicate(err)
	}
	s.record(ctx, who, "open.app.create", id, req.Name, "登记应用 "+req.Name, map[string]any{"app": req})
	a, err := s.App(ctx, id)
	if err != nil {
		return nil, err
	}
	return &protocol.OpenAppCreateResponse{App: *a, AppSecret: secret}, nil
}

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
