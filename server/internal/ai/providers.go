package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"im/server/internal/audit"
	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 模型提供方的登记（docs/api/http/ai.md「模型提供方」）。

const (
	nameMax        = 32
	urlMax         = 2048
	keyMax         = 1024
	modelMax       = 128 // 一个模型名的长度
	modelsMax      = 100 // 一个提供方的模型数
	timeoutDefault = 30
	maskMinLen     = 12 // 比这短的密钥不显示末 4 位，免得几乎全露出来
)

var (
	errNoProvider = fail(http.StatusNotFound, protocol.CodeNotFound, "提供方不存在", nil)
	errNameTaken  = fail(http.StatusConflict, protocol.CodeConflict, "已有同名的提供方", nil)
)

// facts 是提供方里能改的设置（不含密钥），也是操作日志里比较的内容。
type facts struct {
	Name           string   `json:"name"`
	Kind           string   `json:"kind"`
	BaseURL        string   `json:"base_url"`
	Models         []string `json:"models"`
	MaxConcurrency int      `json:"max_concurrency"`
	TimeoutS       int      `json:"timeout_s"`
	UseProxy       bool     `json:"use_proxy"`
	Enabled        bool     `json:"enabled"`
}

func factsOf(p *db.AiProvider) (facts, error) {
	v := facts{p.Name, p.Kind, p.BaseUrl, nil, int(p.MaxConcurrency), int(p.TimeoutS), p.UseProxy, p.Enabled}
	if err := json.Unmarshal(p.Models, &v.Models); err != nil {
		return v, fmt.Errorf("提供方 %d 的模型：%w", p.ID, err)
	}
	return v, nil
}

// check 检查设置并去掉首尾空白，proxy 是出网代理的地址。
func (v *facts) check(proxy string, bad map[string]string) {
	v.Name, v.BaseURL = strings.TrimSpace(v.Name), strings.TrimSpace(v.BaseURL)
	switch n := utf8.RuneCountInString(v.Name); {
	case n == 0:
		bad["name"] = "required"
	case n > nameMax:
		bad["name"] = "too_long"
	}
	if v.Kind != protocol.AIProviderIntranet && v.Kind != protocol.AIProviderPublic {
		bad["kind"] = "invalid"
	}
	u, err := url.Parse(v.BaseURL)
	switch {
	case v.BaseURL == "":
		bad["base_url"] = "required"
	case len(v.BaseURL) > urlMax:
		bad["base_url"] = "too_long"
	case err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		bad["base_url"] = "invalid" // 接口路径接在后面，不能带参数；口令填在密钥里，地址会显示出来
	case v.Kind == protocol.AIProviderPublic && u.Scheme != "https":
		bad["base_url"] = "https_required"
	case v.Kind == protocol.AIProviderIntranet:
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !intranetIP(ip) { // 写成主机名的连接时再查，见 newClient
			bad["base_url"] = "public_address"
		}
	}
	models := make([]string, len(v.Models))
	for i, m := range v.Models {
		m = strings.TrimSpace(m)
		switch {
		case m == "" || strings.ContainsFunc(m, unicode.IsControl):
			bad["models"] = "invalid"
		case utf8.RuneCountInString(m) > modelMax:
			bad["models"] = "too_long"
		case slices.Contains(models[:i], m):
			bad["models"] = "duplicate"
		}
		models[i] = m
	}
	switch v.Models = models; {
	case len(models) == 0:
		bad["models"] = "required"
	case len(models) > modelsMax:
		bad["models"] = "too_many"
	}
	if v.MaxConcurrency < 1 || v.MaxConcurrency > 256 {
		bad["max_concurrency"] = "out_of_range"
	}
	if v.TimeoutS < 5 || v.TimeoutS > 120 {
		bad["timeout_s"] = "out_of_range"
	}
	switch {
	case v.UseProxy && v.Kind != protocol.AIProviderPublic:
		bad["use_proxy"] = "intranet"
	case v.UseProxy && proxy == "":
		bad["use_proxy"] = "proxy_not_set"
	}
}

// intranetIP 判断 ip 是不是内网地址：私有地址和本机。单位内网用了公网网段的也不算，先按最保守的来。
func intranetIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback()
}

// origin 是地址的协议、主机名和端口：密钥只发给填它的时候登记的这一个。
func origin(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// checkKey 检查密钥：要放进请求头，只能是没有空格的 ASCII 字符。
func checkKey(key string, bad map[string]string) {
	switch {
	case strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }):
		bad["api_key"] = "invalid"
	case len(key) > keyMax:
		bad["api_key"] = "too_long"
	}
}

// setKey 加密保存密钥，为空时清除；绑定提供方，换到别的提供方下解不开。
func (s *Service) setKey(ctx context.Context, q *db.Queries, id int64, key string) error {
	p := db.SetAIProviderKeyParams{ID: id, ApiKeyEnc: []byte{}}
	if key != "" {
		p.ApiKeyEnc = s.Sealer.Seal(keyAD(id), []byte(key))
	}
	if len(key) >= maskMinLen {
		p.ApiKeyLast4 = key[len(key)-4:]
	}
	return q.SetAIProviderKey(ctx, p)
}

func keyAD(id int64) string { return fmt.Sprintf("ai_api_key:%d", id) }

// status 是提供方现在的状态，public 是公网总开关，down 是最近连续失败。
func status(p *db.AiProvider, public, down bool) string {
	switch {
	case !p.Enabled:
		return protocol.AIProviderStatusDisabled
	case p.Kind == protocol.AIProviderPublic && !public:
		return protocol.AIProviderStatusPublicOff
	case down:
		return protocol.AIProviderStatusDown
	}
	return protocol.AIProviderStatusOK
}

func (s *Service) providerView(p *db.AiProvider, pub settings.AIPublic, snap *org.Snapshot) (*protocol.AIProvider, error) {
	f, err := factsOf(p)
	if err != nil {
		return nil, err
	}
	h, down := s.pool.health(p.ID)
	v := &protocol.AIProvider{ID: p.ID, Name: f.Name, Kind: f.Kind, BaseURL: f.BaseURL, APIKeySet: len(p.ApiKeyEnc) > 0, Models: f.Models, MaxConcurrency: f.MaxConcurrency,
		TimeoutS: f.TimeoutS, UseProxy: f.UseProxy, Enabled: f.Enabled, Status: status(p, pub.Enabled, down), UpdatedAt: p.UpdatedAt, UpdatedBy: userRef(snap, p.UpdatedBy), LastError: h.lastErr}
	if h.lastErr != "" {
		v.LastErrorAt = &h.lastErrAt
	}
	if v.APIKeySet {
		v.APIKeyMasked = "••••" + p.ApiKeyLast4
	}
	return v, nil
}

// Providers 列出全部提供方，按建立的先后。
func (s *Service) Providers(ctx context.Context) (*protocol.AIProviderListResponse, error) {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.Settings.AIPublic(ctx, s.q)
	if err != nil {
		return nil, err
	}
	list, err := s.q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AIProviderListResponse{Items: make([]protocol.AIProvider, len(list))}
	for i := range list {
		v, err := s.providerView(&list[i], pub, snap)
		if err != nil {
			return nil, err
		}
		resp.Items[i] = *v
	}
	return resp, nil
}

// CreateProvider 登记提供方；不会发出任何请求。
func (s *Service) CreateProvider(ctx context.Context, who Actor, req protocol.AIProviderCreateRequest) (*protocol.AIProvider, error) {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	v, key := facts{req.Name, req.Kind, req.BaseURL, req.Models, req.MaxConcurrency, req.TimeoutS, req.UseProxy, req.Enabled}, strings.TrimSpace(req.APIKey)
	if v.TimeoutS == 0 {
		v.TimeoutS = timeoutDefault
	}
	var out *protocol.AIProvider
	if err := s.locked(ctx, func(q *db.Queries, _ []db.AiProvider) error {
		models, err := s.checked(ctx, q, &v, &key)
		if err != nil {
			return err
		}
		id, err := q.InsertAIProvider(ctx, db.InsertAIProviderParams{Name: v.Name, Kind: v.Kind, BaseUrl: v.BaseURL, Models: models, MaxConcurrency: int32(v.MaxConcurrency), //nolint:gosec // 已限制在 1–256
			TimeoutS: int32(v.TimeoutS), UseProxy: v.UseProxy, Enabled: v.Enabled, At: s.now(), UpdatedBy: who.UserID}) //nolint:gosec // 已限制在 5–120
		if err != nil {
			return duplicate(err)
		}
		if err := s.setKey(ctx, q, id, key); err != nil {
			return err
		}
		out, err = s.providerIn(ctx, q, id, snap)
		return err
	}); err != nil {
		return nil, err
	}
	s.recordProvider(ctx, who, "ai.provider.create", "添加", out.ID, out.Name, map[string]any{"provider": v, "api_key_set": out.APIKeySet})
	return out, nil
}

// UpdateProvider 修改提供方，只改请求里出现的字段；什么都没变时不写操作日志。
func (s *Service) UpdateProvider(ctx context.Context, who Actor, id int64, req protocol.AIProviderUpdateRequest) (*protocol.AIProvider, error) {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	var out *protocol.AIProvider
	var changes map[string]any
	if err := s.locked(ctx, func(q *db.Queries, list []db.AiProvider) error {
		p, err := find(list, id)
		if err != nil {
			return err
		}
		old, err := factsOf(p)
		if err != nil {
			return err
		}
		v, key := old, req.APIKey
		set(&v.Name, req.Name)
		set(&v.BaseURL, req.BaseURL)
		set(&v.MaxConcurrency, req.MaxConcurrency)
		set(&v.TimeoutS, req.TimeoutS)
		set(&v.UseProxy, req.UseProxy)
		set(&v.Enabled, req.Enabled)
		if req.Models != nil {
			v.Models = req.Models
		}
		if key != nil {
			k := strings.TrimSpace(*key)
			key = &k
		}
		models, err := s.checked(ctx, q, &v, key)
		if err != nil {
			return err
		}
		if key == nil && len(p.ApiKeyEnc) > 0 && origin(old.BaseURL) != origin(v.BaseURL) {
			return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "地址的协议、主机名或端口变了，要重新填写密钥：原来的密钥不会发给新的地址", map[string]any{"fields": map[string]string{"api_key": "required"}})
		}
		if err := unused(ctx, q, id, func(m string) bool { return !slices.Contains(v.Models, m) }); err != nil {
			return err
		}
		if changes = audit.Changes(old, v); key != nil && (*key != "" || len(p.ApiKeyEnc) > 0) {
			changes["api_key"] = map[bool]string{true: "已更换", false: "已清除"}[*key != ""]
			if err := s.setKey(ctx, q, id, *key); err != nil {
				return err
			}
		}
		if len(changes) > 0 {
			if err := q.UpdateAIProvider(ctx, db.UpdateAIProviderParams{Name: v.Name, BaseUrl: v.BaseURL, Models: models, MaxConcurrency: int32(v.MaxConcurrency), //nolint:gosec // 已限制在 1–256
				TimeoutS: int32(v.TimeoutS), UseProxy: v.UseProxy, Enabled: v.Enabled, UpdatedAt: s.now(), UpdatedBy: who.UserID, ID: id}); err != nil { //nolint:gosec // 已限制在 5–120
				return duplicate(err)
			}
		}
		out, err = s.providerIn(ctx, q, id, snap)
		return err
	}); err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		s.pool.changed(id, out.MaxConcurrency, !out.Enabled)
		if out.LastError, out.LastErrorAt = "", nil; out.Status == protocol.AIProviderStatusDown { // 失败从头计，out 是这以前读的
			out.Status = protocol.AIProviderStatusOK
		}
		s.recordProvider(ctx, who, "ai.provider.update", "修改", id, out.Name, map[string]any{"changes": changes})
	}
	return out, nil
}

// DeleteProvider 删除提供方；还被能力路由引用的不能删。
func (s *Service) DeleteProvider(ctx context.Context, who Actor, id int64) error {
	var name string
	if err := s.locked(ctx, func(q *db.Queries, list []db.AiProvider) error {
		p, err := find(list, id)
		if err != nil {
			return err
		}
		name = p.Name
		if err := unused(ctx, q, id, func(string) bool { return true }); err != nil {
			return err
		}
		return q.DeleteAIProvider(ctx, id)
	}); err != nil {
		return err
	}
	s.pool.changed(id, 0, true)
	s.recordProvider(ctx, who, "ai.provider.delete", "删除", id, name, nil)
	return nil
}

func (s *Service) recordProvider(ctx context.Context, who Actor, action, did string, id int64, name string, detail map[string]any) {
	s.Auditor.Record(context.WithoutCancel(ctx), who.entry(action, fmt.Sprintf("ai_provider:%d", id), name, did+"模型提供方 "+name, detail))
}

func find(list []db.AiProvider, id int64) (*db.AiProvider, error) {
	i := slices.IndexFunc(list, func(p db.AiProvider) bool { return p.ID == id })
	if i < 0 {
		return nil, errNoProvider
	}
	return &list[i], nil
}

func set[T any](dst, v *T) {
	if v != nil {
		*dst = *v
	}
}

func duplicate(err error) error {
	if mysql.DuplicateKey(err) != "" {
		return errNameTaken
	}
	return err
}

// checked 检查并整理 v 和新的密钥（不换时为 nil），返回要存的模型。
func (s *Service) checked(ctx context.Context, q *db.Queries, v *facts, key *string) (json.RawMessage, error) {
	st, err := s.Settings.AISettings(ctx, q)
	if err != nil {
		return nil, err
	}
	bad := map[string]string{}
	if v.check(st.ProxyURL, bad); key != nil {
		checkKey(*key, bad)
	}
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	return json.Marshal(v.Models)
}

// providerIn 在事务里读回一个提供方。
func (s *Service) providerIn(ctx context.Context, q *db.Queries, id int64, snap *org.Snapshot) (*protocol.AIProvider, error) {
	pub, err := s.Settings.AIPublic(ctx, q)
	if err != nil {
		return nil, err
	}
	list, err := q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	p, err := find(list, id)
	if err != nil {
		return nil, err
	}
	return s.providerView(p, pub, snap)
}

// endpoint 是调提供方 p 的模型 model 时请求发往哪里，proxy 是出网代理的地址。密钥解不开（换了主密钥、密文损坏）算提供方的失败。
func (s *Service) endpoint(ctx context.Context, p *db.AiProvider, model, proxy string) (endpoint, error) {
	to := endpoint{baseURL: p.BaseUrl, model: model, public: p.Kind == protocol.AIProviderPublic, timeout: time.Duration(p.TimeoutS) * time.Second}
	if p.UseProxy {
		to.proxy = proxy
	}
	if len(p.ApiKeyEnc) > 0 {
		key, err := s.Sealer.Open(keyAD(p.ID), p.ApiKeyEnc)
		if err != nil {
			s.Log.ErrorContext(ctx, "模型提供方的密钥解不开", "provider_id", p.ID, "err", err)
			return to, faulty("密钥解不开，请重新填写")
		}
		to.key = string(key)
	}
	return to, nil
}

// TestProvider 用第一个模型发一次最小的请求，收到首个片段就算成功。停用的也能测；公网总开关关闭时不能测公网提供方，不发出任何请求。
// 管理员等不及关掉了页面时，请求已经发出去了，照样写操作日志和调用记录。
func (s *Service) TestProvider(ctx context.Context, who Actor, id int64) (*protocol.AIProviderTestResponse, error) {
	list, err := s.q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	p, err := find(list, id)
	if err != nil {
		return nil, err
	}
	pub, err := s.Settings.AIPublic(ctx, s.q)
	if err != nil {
		return nil, err
	}
	off := fail(http.StatusConflict, protocol.CodeAIPublicDisabled, "公网大模型总开关关闭，不能测试公网提供方", nil)
	if p.Kind == protocol.AIProviderPublic && !pub.Enabled {
		return nil, off
	}
	st, err := s.Settings.AISettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	f, err := factsOf(p)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AIProviderTestResponse{Model: f.Models[0]}
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	row := usage{uid: who.UserID, feature: featureTest, model: ref{id, resp.Model}, public: p.Kind == protocol.AIProviderPublic, status: usageError}
	to, err := s.endpoint(ctx, p, resp.Model, st.ProxyURL)
	if err == nil {
		err = s.ask(call, to, []Message{{Role: "user", Content: "你好"}}, &row, func(string) {
			resp.OK = true
			cancel()
		})
		if errors.Is(err, errPublicOff) {
			return nil, off
		} else if to.public && row.id == 0 { // 没有发出去
			return nil, err
		}
	}
	if resp.OK {
		err = nil // 收到片段后是自己断开的
	}
	s.pool.report(id, err)
	detail := map[string]any{"model": resp.Model, "ok": resp.OK}
	switch {
	case resp.OK:
		row.status, resp.LatencyMS = usageOK, int(row.ttft.Milliseconds())
		detail["latency_ms"] = resp.LatencyMS
	case ctx.Err() != nil:
		row.status, detail["error"] = usageStopped, "测试中断"
	default:
		msg := err.Error()
		if e := asError(err); e != nil { // 测试的时候关闭了公网
			msg = e.Body.Msg
		}
		resp.Err = &protocol.Error{Code: protocol.CodeUnavailable, Msg: msg}
		detail["error"] = msg
	}
	s.record(ctx, row)
	s.recordProvider(ctx, who, "ai.provider.test", "测试", id, p.Name, detail)
	return resp, ctx.Err()
}

// unused 检查提供方 id 里符合 gone 的模型没有被能力路由（首选、备选、用户可选）引用。
func unused(ctx context.Context, q *db.Queries, id int64, gone func(model string) bool) error {
	routes, err := loadRoutes(ctx, q)
	if err != nil {
		return err
	}
	var by []string
	for _, f := range features {
		if slices.ContainsFunc(routes[f].refs(), func(r ref) bool { return r.provider == id && gone(r.model) }) {
			by = append(by, f)
		}
	}
	if len(by) > 0 {
		return fail(http.StatusConflict, protocol.CodeAIProviderInUse, "提供方或它的模型还被能力路由引用，请先修改路由", map[string]any{"features": by})
	}
	return nil
}
