package open

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"im/server/internal/iprange"
	"im/server/internal/protocol"
)

const (
	nameMax     = 32
	labelMax    = 64 // 说明、对接方
	ipMax       = 50
	redirectMax = 10
	urlMax      = 2048
)

var appIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{2,31}$`)

var errNameTaken = fail(http.StatusConflict, protocol.CodeConflict, "已有同名的应用", nil)

// check 按 apps.md「校验」检查应用的设置并整理成保存用的写法（去掉重复的、补成空列表），不对的字段连同 fields 里已有的一起返回 invalid_request。
// 部门、人员和群只检查 old 里没有的：已经选了的后来被删除、解散，不妨碍改别的设置。
func (s *Service) check(ctx context.Context, v *protocol.OpenAppCreateRequest, old protocol.OpenAppCreateRequest, fields map[string]string) error {
	v.Name, v.Desc, v.Contact = strings.TrimSpace(v.Name), strings.TrimSpace(v.Desc), strings.TrimSpace(v.Contact)
	if v.Name == "" {
		fields["name"] = "required"
	}
	for _, t := range []struct {
		key, val string
		limit    int
	}{{"name", v.Name, nameMax}, {"desc", v.Desc, labelMax}, {"contact", v.Contact, labelMax}} {
		if utf8.RuneCountInString(t.val) > t.limit {
			fields[t.key] = "too_long"
		}
	}
	v.Scopes, v.GroupIDs, v.RedirectURIs = unique(v.Scopes), unique(v.GroupIDs), unique(v.RedirectURIs)
	if len(v.Scopes) == 0 {
		fields["scopes"] = "required"
	}
	sso := slices.Contains(v.Scopes, protocol.OpenScopeSSOLogin)
	for _, sc := range v.Scopes {
		if sc != protocol.OpenScopeSSOLogin && !slices.Contains(serverScopes, sc) {
			fields["scopes"] = "invalid"
		}
	}
	if err := s.checkScope(ctx, v, old, fields); err != nil {
		return err
	}
	ips, ok := iprange.Clean(v.IPAllowlist)
	switch {
	case !ok:
		fields["ip_allowlist"] = "invalid"
	case len(v.IPAllowlist) > ipMax: // 按填的条数，和文档一致
		fields["ip_allowlist"] = "too_many"
	case len(ips) == 0 && hasServer(v.Scopes):
		fields["ip_allowlist"] = "required"
	}
	v.IPAllowlist = ips
	switch {
	case v.SSOProtocol == "" && sso:
		fields["sso_protocol"] = "required"
	case v.SSOProtocol == "":
	case v.SSOProtocol != protocol.SSOProtocolOIDC && v.SSOProtocol != protocol.SSOProtocolCAS:
		fields["sso_protocol"] = "invalid"
	case !sso:
		fields["sso_protocol"] = "not_allowed"
	}
	if v.OIDCPublicClient && v.SSOProtocol != protocol.SSOProtocolOIDC {
		fields["oidc_public_client"] = "not_allowed"
	}
	switch {
	case len(v.RedirectURIs) == 0 && sso:
		fields["redirect_uris"] = "required"
	case len(v.RedirectURIs) > redirectMax:
		fields["redirect_uris"] = "too_many"
	case slices.ContainsFunc(v.RedirectURIs, func(u string) bool {
		return !httpsURL(u) || v.SSOProtocol == protocol.SSOProtocolCAS && strings.Contains(u, "?")
	}):
		fields["redirect_uris"] = "invalid"
	}
	for key, u := range map[string]string{"logout_url": v.LogoutURL, "home_url": v.HomeURL} {
		if u != "" && !httpsURL(u) {
			fields[key] = "invalid"
		}
	}
	if len(fields) > 0 {
		return invalidFields(fields)
	}
	for _, b := range builtins { // 不能冒充自带的应用
		if strings.EqualFold(b.Name, v.Name) {
			return errNameTaken
		}
	}
	return nil
}

// checkScope 检查可见范围和可发消息的群。
func (s *Service) checkScope(ctx context.Context, v *protocol.OpenAppCreateRequest, old protocol.OpenAppCreateRequest, fields map[string]string) error {
	vs := protocol.OpenVisibleScope{DeptIDs: []int64{}, UserIDs: []int64{}}
	if v.VisibleScope != nil {
		if vs.All = v.VisibleScope.All; !vs.All {
			vs.DeptIDs, vs.UserIDs = unique(v.VisibleScope.DeptIDs), unique(v.VisibleScope.UserIDs)
		}
	}
	v.VisibleScope = &vs
	if needsScope := slices.ContainsFunc(v.Scopes, func(sc string) bool { return sc != protocol.OpenScopeFileUpload }); needsScope &&
		!vs.All && len(vs.DeptIDs)+len(vs.UserIDs) == 0 {
		fields["visible_scope"] = "required"
	}
	var was protocol.OpenVisibleScope
	if old.VisibleScope != nil {
		was = *old.VisibleScope
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(added(vs.DeptIDs, was.DeptIDs), func(id int64) bool { return !snap.Live(id) }) {
		fields["visible_scope.dept_ids"] = "not_found"
	}
	if slices.ContainsFunc(added(vs.UserIDs, was.UserIDs), func(id int64) bool { _, ok := snap.User(id); return !ok }) {
		fields["visible_scope.user_ids"] = "not_found"
	}
	if len(v.GroupIDs) > 0 && !slices.Contains(v.Scopes, protocol.OpenScopeMsgSend) {
		fields["group_ids"] = "not_allowed"
		return nil
	}
	ids := added(v.GroupIDs, old.GroupIDs)
	groups, err := s.groups(ctx, ids)
	if slices.ContainsFunc(ids, func(id int64) bool { return !groups[id].live }) {
		fields["group_ids"] = "not_found"
	}
	return err
}

// added 返回 now 里有、was 里没有的。
func added(now, was []int64) (out []int64) {
	for _, id := range now {
		if !slices.Contains(was, id) {
			out = append(out, id)
		}
	}
	return out
}

// unique 去掉重复的，保持原来的顺序；结果不会是 nil。
func unique[T comparable](in []T) []T {
	out := make([]T, 0, len(in))
	for _, v := range in {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// httpsURL 报告地址能不能用：https://，有主机，不带片段。
func httpsURL(raw string) bool {
	return strings.HasPrefix(raw, "https:") && linkURL(raw) && !strings.Contains(raw, "#")
}

// linkURL 报告地址能不能放在消息里让人点开：http 或 https，有主机。
func linkURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= urlMax && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && !strings.ContainsAny(raw, " \\")
}
