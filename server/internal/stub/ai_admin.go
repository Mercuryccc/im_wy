package stub

// AI 后台：docs/api/http/ai.md「后台（/api/v1/admin/ai）」的接口桩。只有系统管理员能调（aiAdminOnly）。
// 配置真的改模块状态并影响用户侧接口；用量、指标是示例数据加接口桩里真实发生的调用。

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// ---- 模型提供方 ----

func (s *Server) aiProviderView(p *aiProvider) protocol.AIProvider {
	v := protocol.AIProvider{ID: p.id, Name: p.name, Kind: p.kind, BaseURL: p.baseURL, APIKeySet: p.apiKey != "",
		Models: append([]string{}, p.models...), MaxConcurrency: p.maxConc, TimeoutS: p.timeoutS, UseProxy: p.useProxy,
		Enabled: p.enabled, Status: aiSt(s).status(p), LastError: p.lastError, LastErrorAt: p.lastErrorAt,
		UpdatedAt: p.updatedAt, UpdatedBy: p.updatedBy}
	if n := len(p.apiKey); n >= 12 {
		v.APIKeyMasked = "••••" + p.apiKey[n-4:]
	} else if n > 0 {
		v.APIKeyMasked = "••••"
	}
	return v
}

// aiProviderFields 校验提供方的字段，返回 details.fields；为空表示通过。
func (s *Server) aiProviderFields(p *aiProvider) map[string]any {
	f := map[string]any{}
	switch {
	case p.name == "":
		f["name"] = "required"
	case aiRunes(p.name) > aiProviderNameMax:
		f["name"] = "too_long"
	}
	if p.kind != protocol.AIProviderIntranet && p.kind != protocol.AIProviderPublic {
		f["kind"] = "invalid"
	}
	u, err := url.Parse(p.baseURL)
	switch {
	case p.baseURL == "":
		f["base_url"] = "required"
	case err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		f["base_url"] = "invalid"
	case p.kind == protocol.AIProviderPublic && u.Scheme != "https":
		f["base_url"] = "https_required"
	case p.kind == protocol.AIProviderIntranet:
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !ip.Unmap().IsPrivate() && !ip.Unmap().IsLoopback() {
			f["base_url"] = "public_address"
		}
	}
	switch {
	case strings.ContainsFunc(p.apiKey, func(r rune) bool { return r <= ' ' || r > '~' }):
		f["api_key"] = "invalid"
	case len(p.apiKey) > 1024:
		f["api_key"] = "too_long"
	}
	switch {
	case len(p.models) == 0:
		f["models"] = "required"
	case len(p.models) > 100:
		f["models"] = "too_many"
	}
	for i, m := range p.models {
		switch {
		case m == "":
			f["models"] = "invalid"
		case aiRunes(m) > 128:
			f["models"] = "too_long"
		case slices.Contains(p.models[:i], m):
			f["models"] = "duplicate"
		}
	}
	if p.maxConc < 1 || p.maxConc > 256 {
		f["max_concurrency"] = "out_of_range"
	}
	if p.timeoutS < 5 || p.timeoutS > 120 {
		f["timeout_s"] = "out_of_range"
	}
	switch {
	case p.useProxy && p.kind != protocol.AIProviderPublic:
		f["use_proxy"] = "intranet"
	case p.useProxy && aiSt(s).settings.proxyURL == "":
		f["use_proxy"] = "proxy_not_set"
	}
	return f
}

// aiOrigin 是地址的协议、主机名和端口。
func aiOrigin(base string) string {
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

// aiBind 读请求体；required 里的字段没有出现或者是 null 时不通过。
func aiBind(c *gin.Context, v any, required string) bool {
	given := map[string]json.RawMessage{}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil || json.Unmarshal(body, v) != nil || json.Unmarshal(body, &given) != nil {
		reply(c, 0, nil, badField("body", "invalid_json"))
		return false
	}
	if raw := given[required]; raw == nil || string(raw) == "null" {
		reply(c, 0, nil, badField(required, "required"))
		return false
	}
	return true
}

func aiTrimAll(xs []string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		out = append(out, strings.TrimSpace(x))
	}
	return out
}

// inUse 返回引用了提供方 pid（models 不为 nil 时只看这些模型）的能力。
func (st *aiState) inUse(pid int64, models []string) []string {
	var fs []string
	for _, f := range aiFeatures {
		r := st.routes[f]
		refs := slices.Clone(r.selectable)
		for _, ref := range []*aiRef{r.primary, r.fallback} {
			if ref != nil {
				refs = append(refs, *ref)
			}
		}
		for _, ref := range refs {
			if ref.pid == pid && (models == nil || slices.Contains(models, ref.model)) {
				fs = append(fs, f)
				break
			}
		}
	}
	return fs
}

func aiInUse(features []string) *apiError {
	return fail(http.StatusConflict, protocol.CodeAIProviderInUse, "提供方或它的模型还被能力路由引用，请先修改路由",
		map[string]any{"features": features})
}

func (s *Server) aiNameTaken(name string, self int64) bool {
	for _, p := range aiSt(s).providers {
		if p.id != self && p.name == name {
			return true
		}
	}
	return false
}

func (s *Server) aiHandleProviderList(c *gin.Context) {
	resp := protocol.AIProviderListResponse{Items: []protocol.AIProvider{}}
	for _, p := range aiSt(s).providers {
		resp.Items = append(resp.Items, s.aiProviderView(p))
	}
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) aiHandleProviderCreate(c *gin.Context) {
	var req protocol.AIProviderCreateRequest
	if !bindJSON(c, &req) {
		return
	}
	p := &aiProvider{name: strings.TrimSpace(req.Name), kind: req.Kind, baseURL: strings.TrimSpace(req.BaseURL),
		apiKey: strings.TrimSpace(req.APIKey), models: aiTrimAll(req.Models), maxConc: req.MaxConcurrency, timeoutS: req.TimeoutS,
		useProxy: req.UseProxy, enabled: req.Enabled}
	if p.timeoutS == 0 {
		p.timeoutS = 30
	}
	if f := s.aiProviderFields(p); len(f) > 0 {
		reply(c, 0, nil, invalidRequest(f))
		return
	}
	if s.aiNameTaken(p.name, 0) {
		reply(c, 0, nil, conflictMsg("已有同名的提供方"))
		return
	}
	ref := s.userRef(s.curUser(c).id)
	p.id, p.updatedAt, p.updatedBy = s.newID(), s.aiNow(), &ref
	st := aiSt(s)
	st.providers = append(st.providers, p)
	reply(c, http.StatusCreated, s.aiProviderView(p), nil)
}

// aiProviderOf 按路径参数 id 找提供方。
func (s *Server) aiProviderOf(c *gin.Context) (*aiProvider, *apiError) {
	id, e := pathID(c, "id")
	if e != nil {
		return nil, e
	}
	if p := aiSt(s).provider(id); p != nil {
		return p, nil
	}
	return nil, notFoundMsg("提供方不存在")
}

func (s *Server) aiHandleProviderUpdate(c *gin.Context) {
	p, e := s.aiProviderOf(c)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.AIProviderUpdateRequest
	if !bindJSON(c, &req) {
		return
	}
	np := *p
	if req.Name != nil {
		np.name = strings.TrimSpace(*req.Name)
	}
	if req.BaseURL != nil {
		np.baseURL = strings.TrimSpace(*req.BaseURL)
	}
	if req.APIKey != nil {
		np.apiKey = strings.TrimSpace(*req.APIKey)
	}
	if req.Models != nil {
		np.models = aiTrimAll(req.Models)
	}
	if req.MaxConcurrency != nil {
		np.maxConc = *req.MaxConcurrency
	}
	if req.TimeoutS != nil {
		np.timeoutS = *req.TimeoutS
	}
	if req.UseProxy != nil {
		np.useProxy = *req.UseProxy
	}
	if req.Enabled != nil {
		np.enabled = *req.Enabled
	}
	if f := s.aiProviderFields(&np); len(f) > 0 {
		reply(c, 0, nil, invalidRequest(f))
		return
	}
	if req.APIKey == nil && p.apiKey != "" && aiOrigin(np.baseURL) != aiOrigin(p.baseURL) {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "地址的协议、主机名或端口变了，要重新填写密钥：原来的密钥不会发给新的地址",
			map[string]any{"fields": map[string]any{"api_key": "required"}}))
		return
	}
	if s.aiNameTaken(np.name, p.id) {
		reply(c, 0, nil, conflictMsg("已有同名的提供方"))
		return
	}
	var removed []string
	for _, m := range p.models {
		if !slices.Contains(np.models, m) {
			removed = append(removed, m)
		}
	}
	if fs := aiSt(s).inUse(p.id, removed); len(removed) > 0 && len(fs) > 0 {
		reply(c, 0, nil, aiInUse(fs))
		return
	}
	ref := s.userRef(s.curUser(c).id)
	np.updatedAt, np.updatedBy = s.aiNow(), &ref
	*p = np
	reply(c, http.StatusOK, s.aiProviderView(p), nil)
}

func (s *Server) aiHandleProviderDelete(c *gin.Context) {
	p, e := s.aiProviderOf(c)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	st := aiSt(s)
	if fs := st.inUse(p.id, nil); len(fs) > 0 {
		reply(c, 0, nil, aiInUse(fs))
		return
	}
	st.providers = slices.DeleteFunc(st.providers, func(x *aiProvider) bool { return x == p })
	c.Status(http.StatusNoContent)
}

// aiHandleProviderTest 不发出任何请求：示例状态为 down 的提供方返回失败，其余返回成功。
func (s *Server) aiHandleProviderTest(c *gin.Context) {
	p, e := s.aiProviderOf(c)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	if p.kind == protocol.AIProviderPublic && !aiSt(s).public.Enabled {
		reply(c, 0, nil, fail(http.StatusConflict, protocol.CodeAIPublicDisabled, "公网大模型总开关关闭，不能测试公网提供方", nil))
		return
	}
	resp := protocol.AIProviderTestResponse{OK: !p.down, Model: p.models[0], LatencyMS: 420}
	if p.kind == protocol.AIProviderPublic {
		resp.LatencyMS = 860
	}
	if p.down {
		resp.LatencyMS = 0
		resp.Err = &protocol.Error{Code: protocol.CodeUnavailable, Msg: p.lastError}
	}
	reply(c, http.StatusOK, resp, nil)
}

// ---- 能力路由 ----

func (s *Server) aiRefView(ref aiRef) protocol.AIModelRef {
	v := protocol.AIModelRef{ProviderID: ref.pid, Model: ref.model, ModelID: ref.id()}
	if p := aiSt(s).provider(ref.pid); p != nil {
		v.ProviderName, v.ProviderKind = p.name, p.kind
	}
	return v
}

func (s *Server) aiRouteView(r *aiRoute) protocol.AIRoute {
	v := protocol.AIRoute{Feature: r.feature, SelectableModels: []protocol.AIModelRef{}, AllowPublic: r.allowPublic,
		PublicScope: r.scope, PublicDepts: []protocol.DeptRef{}, UpdatedAt: r.updatedAt, UpdatedBy: r.updatedBy}
	if r.primary != nil {
		m := s.aiRefView(*r.primary)
		v.Primary = &m
	}
	if r.fallback != nil {
		m := s.aiRefView(*r.fallback)
		v.Fallback = &m
	}
	for _, ref := range r.selectable {
		v.SelectableModels = append(v.SelectableModels, s.aiRefView(ref))
	}
	for _, d := range r.depts {
		if s.depts[d] != nil { // 后来被删除的不列
			v.PublicDepts = append(v.PublicDepts, s.deptRef(d))
		}
	}
	return v
}

func (s *Server) aiHandleRouteList(c *gin.Context) {
	resp := protocol.AIRouteListResponse{Items: []protocol.AIRoute{}}
	for _, f := range aiFeatures {
		resp.Items = append(resp.Items, s.aiRouteView(aiSt(s).routes[f]))
	}
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) aiHandleRouteUpdate(c *gin.Context) {
	st := aiSt(s)
	r := st.routes[c.Param("feature")]
	if r == nil {
		reply(c, 0, nil, badField("feature", "invalid"))
		return
	}
	var req protocol.AIRouteUpdateRequest
	if !aiBind(c, &req, "allow_public") {
		return
	}
	valid := func(m protocol.AIModelRef) bool {
		p := st.provider(m.ProviderID)
		return p != nil && slices.Contains(p.models, m.Model)
	}
	fields := map[string]any{}
	primary := aiRef{req.Primary.ProviderID, req.Primary.Model}
	switch {
	case primary.pid == 0 && primary.model == "":
		fields["primary"] = "required"
	case !valid(req.Primary):
		fields["primary"] = "not_found"
	}
	var fallback *aiRef
	if req.Fallback != nil {
		fb := aiRef{req.Fallback.ProviderID, req.Fallback.Model}
		switch {
		case !valid(*req.Fallback):
			fields["fallback"] = "not_found"
		case fb == primary:
			fields["fallback"] = "same_as_primary"
		}
		fallback = &fb
	}
	selectable := []aiRef{}
	if len(req.SelectableModels) > aiSelectableMax {
		fields["selectable_models"] = "too_many"
	}
	for i, m := range req.SelectableModels {
		ref := aiRef{m.ProviderID, m.Model}
		switch {
		case !valid(m):
			fields["selectable_models"] = "not_found"
		case slices.ContainsFunc(req.SelectableModels[:i], func(x protocol.AIModelRef) bool {
			return x.ProviderID == m.ProviderID && x.Model == m.Model
		}):
			fields["selectable_models"] = "duplicate"
		default: // 和首选相同的也留着
			selectable = append(selectable, ref)
		}
	}
	scope := req.PublicScope
	if scope == "" {
		scope = protocol.AIPublicScopeDepts
	}
	if scope != protocol.AIPublicScopeAll && scope != protocol.AIPublicScopeDepts {
		fields["public_scope"] = "invalid"
	}
	depts := []int64{}
	for _, id := range req.PublicDeptIDs {
		switch {
		case s.depts[id] == nil:
			if !slices.Contains(r.depts, id) { // 原来就有、后来被删除的直接去掉
				fields["public_dept_ids"] = "not_found"
			}
		case !slices.Contains(depts, id):
			depts = append(depts, id)
		}
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	openAllow := !r.allowPublic && req.AllowPublic
	openAll := r.scope == protocol.AIPublicScopeDepts && scope == protocol.AIPublicScopeAll
	added := []int64{}
	for _, id := range depts {
		if !slices.Contains(r.depts, id) {
			added = append(added, id)
		}
	}
	if (openAllow || openAll || len(added) > 0) && !req.ConfirmPublic {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeAIPublicConfirmRequired, "这次修改会新开放公网模型，请确认后再保存",
			map[string]any{"allow_public": openAllow, "scope_all": openAll, "added_dept_ids": added}))
		return
	}
	now := s.aiNow()
	ref := s.userRef(s.curUser(c).id)
	r.primary, r.fallback, r.selectable = &primary, fallback, selectable
	r.allowPublic, r.scope, r.depts = req.AllowPublic, scope, depts
	r.updatedAt, r.updatedBy = &now, &ref
	reply(c, http.StatusOK, s.aiRouteView(r), nil)
}

// ---- 设置与公网总开关 ----

var aiRedactionRules = []protocol.AIRedactionRule{
	{Kind: protocol.AIRedactPhone, Name: "手机号", Placeholder: "[手机号1]"},
	{Kind: protocol.AIRedactIDCard, Name: "身份证号", Placeholder: "[身份证号1]"},
	{Kind: protocol.AIRedactBankCard, Name: "银行卡号", Placeholder: "[银行卡号1]"},
	{Kind: protocol.AIRedactEmail, Name: "邮箱", Placeholder: "[邮箱1]"},
	{Kind: protocol.AIRedactIntranetIP, Name: "内网 IP", Placeholder: "[内网IP1]"},
}

func (s *Server) aiSettingsView() protocol.AISettings {
	st := aiSt(s)
	return protocol.AISettings{DailyTokenLimit: st.settings.dailyLimit, OnOverload: st.settings.onOverload,
		ContextRounds: st.settings.contextRounds, ProxyURL: st.settings.proxyURL, Public: st.public,
		RedactionRules: slices.Clone(aiRedactionRules), UpdatedAt: st.settings.updatedAt, UpdatedBy: st.settings.updatedBy}
}

func (s *Server) aiHandleSettingsGet(c *gin.Context) {
	reply(c, http.StatusOK, s.aiSettingsView(), nil)
}

func (s *Server) aiHandleSettingsUpdate(c *gin.Context) {
	var req protocol.AISettingsUpdateRequest
	if !aiBind(c, &req, "proxy_url") {
		return
	}
	fields := map[string]any{}
	if req.DailyTokenLimit <= 0 {
		fields["daily_token_limit"] = "out_of_range"
	}
	if req.OnOverload != protocol.AIOverloadQueue && req.OnOverload != protocol.AIOverloadFallback {
		fields["on_overload"] = "invalid"
	}
	if req.ContextRounds != 10 && req.ContextRounds != 20 {
		fields["context_rounds"] = "invalid"
	}
	proxy := strings.TrimSpace(req.ProxyURL)
	if proxy != "" {
		if u, err := url.Parse(proxy); err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
			strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
			fields["proxy_url"] = "invalid"
		}
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	st := aiSt(s)
	now := s.aiNow()
	ref := s.userRef(s.curUser(c).id)
	st.settings = aiSettings{dailyLimit: req.DailyTokenLimit, onOverload: req.OnOverload, contextRounds: req.ContextRounds,
		proxyURL: proxy, updatedAt: &now, updatedBy: &ref}
	if proxy == "" { // 清空出网代理：原来经代理的公网提供方改为直连
		for _, p := range st.providers {
			p.useProxy = false
		}
	}
	reply(c, http.StatusOK, s.aiSettingsView(), nil)
}

func (s *Server) aiHandlePublicEnable(c *gin.Context) {
	var req protocol.AIPublicEnableRequest
	if !bindJSON(c, &req) {
		return
	}
	no := strings.TrimSpace(req.ApprovalNo)
	if aiRunes(no) > aiApprovalMax {
		reply(c, 0, nil, badField("approval_no", "too_long"))
		return
	}
	missing := []string{}
	if aiFold(no) == "" {
		missing = append(missing, "approval_no")
	}
	if !req.Acknowledged {
		missing = append(missing, "acknowledged")
	}
	st := aiSt(s)
	if len(st.builtin)+len(st.custom) == 0 {
		missing = append(missing, "sensitive_words")
	}
	if len(missing) > 0 {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeAIPublicConfirmRequired, "开启公网大模型须填写批准文号、设好敏感词表并确认",
			map[string]any{"missing": missing}))
		return
	}
	if !st.public.Enabled {
		now := s.aiNow()
		ref := s.userRef(s.curUser(c).id)
		st.public = protocol.AIPublicSwitch{Enabled: true, ApprovalNo: no, ChangedBy: &ref, ChangedAt: &now}
	}
	reply(c, http.StatusOK, st.public, nil)
}

// aiHandlePublicDisable 关闭总开关：进行中的公网任务立即按出错结束，已生成的部分保留；排队的重新选模型。
func (s *Server) aiHandlePublicDisable(c *gin.Context) {
	st := aiSt(s)
	if st.public.Enabled {
		now := s.aiNow()
		ref := s.userRef(s.curUser(c).id)
		st.public.Enabled, st.public.ChangedBy, st.public.ChangedAt = false, &ref, &now
		var queued []*aiTask
		for _, p := range st.providers { // 先移出来，不然进行中的一结束，排队的就开始了
			if p.kind == protocol.AIProviderPublic {
				queued = append(queued, st.queues[p.id]...)
				st.queues[p.id] = nil
			}
		}
		for _, t := range st.tasks {
			if t.running && t.pkind == protocol.AIProviderPublic {
				s.aiFinish(t, protocol.AITaskError, &protocol.Error{Code: protocol.CodeAIUnavailable,
					Msg: "公网大模型已关闭，生成中断。", Details: map[string]any{"reason": protocol.AIReasonNotAllowed}})
			}
		}
		for _, t := range queued {
			s.aiReroute(t)
		}
	}
	reply(c, http.StatusOK, st.public, nil)
}

// ---- 公网敏感词 ----

func (s *Server) aiWordsView() protocol.AISensitiveWords {
	st := aiSt(s)
	return protocol.AISensitiveWords{Builtin: slices.Clone(st.builtin), Custom: append([]string{}, st.custom...),
		UpdatedAt: st.wordsAt, UpdatedBy: st.wordsBy}
}

func (s *Server) aiHandleWordsGet(c *gin.Context) {
	reply(c, http.StatusOK, s.aiWordsView(), nil)
}

func (s *Server) aiHandleWordsUpdate(c *gin.Context) {
	var req protocol.AISensitiveWordsUpdateRequest
	if !aiBind(c, &req, "custom") {
		return
	}
	if len(req.Custom) > aiWordsMax {
		reply(c, 0, nil, badField("custom", "too_many"))
		return
	}
	words := []string{}
	for _, w := range aiTrimAll(req.Custom) {
		switch {
		case aiFold(w) == "":
			reply(c, 0, nil, badField("custom", "empty"))
			return
		case aiRunes(w) > aiWordMax:
			reply(c, 0, nil, badField("custom", "too_long"))
			return
		case !slices.Contains(words, w):
			words = append(words, w)
		}
	}
	st := aiSt(s)
	if st.public.Enabled && len(st.builtin)+len(words) == 0 {
		reply(c, 0, nil, badField("custom", "public_enabled"))
		return
	}
	now := s.aiNow()
	ref := s.userRef(s.curUser(c).id)
	st.custom, st.wordsAt, st.wordsBy = words, &now, &ref
	reply(c, http.StatusOK, s.aiWordsView(), nil)
}

// ---- 用量 ----

// aiUsageRange 读并校验 from、to（北京时间日期，含两端，相隔不超过 366 天）；needGroup 时还校验 group_by。
func aiUsageRange(c *gin.Context, needGroup bool) (protocol.AIUsageQuery, *apiError) {
	var q protocol.AIUsageQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		return q, badField("query", "invalid")
	}
	fields := map[string]any{}
	from, errFrom := time.ParseInLocation(time.DateOnly, q.From, aiCST)
	to, errTo := time.ParseInLocation(time.DateOnly, q.To, aiCST)
	switch {
	case q.From == "":
		fields["from"] = "required"
	case errFrom != nil:
		fields["from"] = "invalid"
	}
	switch {
	case q.To == "":
		fields["to"] = "required"
	case errTo != nil:
		fields["to"] = "invalid"
	case errFrom == nil && to.Before(from):
		fields["to"] = "before_from"
	case errFrom == nil && to.Sub(from) > aiUsageMaxDays*24*time.Hour:
		fields["to"] = "out_of_range"
	}
	if needGroup && !slices.Contains([]string{protocol.AIUsageByUser, protocol.AIUsageByDept, protocol.AIUsageByFeature,
		protocol.AIUsageByModel}, q.GroupBy) {
		fields["group_by"] = "invalid"
	}
	if len(fields) > 0 {
		return q, invalidRequest(fields)
	}
	return q, nil
}

func (st *aiState) usageIn(q protocol.AIUsageQuery) []aiUsage {
	var out []aiUsage
	for _, r := range st.usage {
		if r.date >= q.From && r.date <= q.To {
			out = append(out, r)
		}
	}
	return out
}

func (s *Server) aiHandleUsageOverview(c *gin.Context) {
	q, e := aiUsageRange(c, false)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	st := aiSt(s)
	now := s.aiNow()
	today := aiDay(now)
	v := protocol.AIUsageOverview{From: q.From, To: q.To, PublicEnabled: st.public.Enabled,
		DailyTokenLimit: st.settings.dailyLimit, AsOf: now}
	users := map[int64]bool{}
	for _, r := range st.usageIn(q) {
		v.Tokens += r.in + r.out
		v.Requests++
		users[r.userID] = true
		if r.pkind == protocol.AIProviderPublic {
			v.PublicRequests++
		}
	}
	for _, r := range st.usage {
		if r.date == today {
			v.TodayRequests++
		}
	}
	for k := range st.hits {
		if k.date >= q.From && k.date <= q.To {
			v.QuotaHits++
		}
	}
	for _, u := range s.users {
		if !u.disabled {
			v.UsersTotal++
		}
	}
	v.UsersUsed = len(users)
	reply(c, http.StatusOK, v, nil)
}

// aiUsageRows 按 group_by 汇总，按 tokens 从多到少。
func (s *Server) aiUsageRows(q protocol.AIUsageQuery) []protocol.AIUsageRow {
	st := aiSt(s)
	type agg struct {
		row   protocol.AIUsageRow
		users map[int64]bool
	}
	groups := map[string]*agg{}
	keyOf := func(uid int64, feature string, ref aiRef) string {
		switch q.GroupBy {
		case protocol.AIUsageByUser:
			return strconv.FormatInt(uid, 10)
		case protocol.AIUsageByDept:
			return strconv.FormatInt(primaryDept(s.users[uid]), 10)
		case protocol.AIUsageByFeature:
			return feature
		}
		return ref.id()
	}
	dept := func(uid int64) *protocol.DeptRef {
		d := s.deptRef(primaryDept(s.users[uid]))
		if d.ID == 0 {
			d.Name = "未分配部门"
		}
		return &d
	}
	get := func(r aiUsage) *agg {
		k := keyOf(r.userID, r.feature, r.ref)
		g := groups[k]
		if g == nil {
			g = &agg{users: map[int64]bool{}}
			switch q.GroupBy {
			case protocol.AIUsageByUser:
				ur := s.userRef(r.userID)
				g.row.User, g.row.Dept = &ur, dept(r.userID)
			case protocol.AIUsageByDept:
				g.row.Dept = dept(r.userID)
			case protocol.AIUsageByFeature:
				g.row.Feature = r.feature
			default:
				m := protocol.AIModelRef{ProviderID: r.ref.pid, Model: r.ref.model,
					ProviderKind: r.pkind, ModelID: r.ref.id()}
				if p := st.provider(r.ref.pid); p != nil {
					m.ProviderName = p.name
				} else {
					m.ProviderName = fmt.Sprintf("已删除的提供方（%d）", r.ref.pid)
				}
				g.row.Model = &m
			}
			groups[k] = g
		}
		return g
	}
	for _, r := range st.usageIn(q) {
		g := get(r)
		g.row.Requests++
		g.row.TokensIn += r.in
		g.row.TokensOut += r.out
		g.row.Tokens += r.in + r.out
		g.users[r.userID] = true
		if r.pkind == protocol.AIProviderPublic {
			g.row.PublicRequests++
		}
	}
	if q.GroupBy == protocol.AIUsageByUser || q.GroupBy == protocol.AIUsageByDept {
		for k := range st.hits { // 触达上限只能按人、按部门归属
			if g := groups[keyOf(k.userID, "", aiRef{})]; g != nil && k.date >= q.From && k.date <= q.To {
				g.row.QuotaHits++
			}
		}
	}
	rows := []protocol.AIUsageRow{}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		g := groups[k]
		if q.GroupBy != protocol.AIUsageByUser {
			g.row.Users = len(g.users)
		}
		rows = append(rows, g.row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Tokens > rows[j].Tokens })
	return rows
}

func (s *Server) aiHandleUsage(c *gin.Context) {
	q, e := aiUsageRange(c, true)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	items, next, e := page(c, s.aiUsageRows(q))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.AIUsageListResponse{Items: items, NextCursor: next}, nil)
}

func (s *Server) aiHandleUsageDaily(c *gin.Context) {
	q, e := aiUsageRange(c, false)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	byDate := map[string]*protocol.AIUsageDay{}
	resp := protocol.AIUsageDailyResponse{Items: []protocol.AIUsageDay{}}
	from, _ := time.ParseInLocation(time.DateOnly, q.From, aiCST)
	to, _ := time.ParseInLocation(time.DateOnly, q.To, aiCST)
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		resp.Items = append(resp.Items, protocol.AIUsageDay{Date: d.Format(time.DateOnly)})
	}
	for i := range resp.Items {
		byDate[resp.Items[i].Date] = &resp.Items[i]
	}
	for _, r := range aiSt(s).usageIn(q) {
		if d := byDate[r.date]; d != nil {
			d.Requests++
			d.Tokens += r.in + r.out
		}
	}
	reply(c, http.StatusOK, resp, nil)
}

var aiFeatureNames = map[string]string{protocol.AIFeatureChat: "对话助手", protocol.AIFeatureSummary: "会话总结",
	protocol.AIFeatureWriting: "写作辅助", protocol.AIFeatureKB: "知识库问答"}

func (s *Server) aiHandleUsageExport(c *gin.Context) {
	q, e := aiUsageRange(c, true)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	// 列和真服务的 ExportUsage 一样
	name, head := "模型", []any{"提供方", "类型", "模型"}
	switch q.GroupBy {
	case protocol.AIUsageByUser:
		name, head = "人员", []any{"姓名", "工号", "部门"}
	case protocol.AIUsageByDept:
		name, head = "部门", []any{"部门"}
	case protocol.AIUsageByFeature:
		name, head = "能力", []any{"能力"}
	}
	head = append(head, "请求次数", "输入 token", "输出 token", "token 合计", "发往公网的请求")
	if q.GroupBy != protocol.AIUsageByUser {
		head = append(head, "使用人数")
	}
	byPerson := q.GroupBy == protocol.AIUsageByUser || q.GroupBy == protocol.AIUsageByDept
	if byPerson {
		head = append(head, "触达上限人次")
	}
	rows := [][]any{head}
	for _, r := range s.aiUsageRows(q) {
		var line []any
		switch {
		case r.User != nil:
			line = []any{r.User.DisplayName, s.users[r.User.ID].username, r.Dept.Name}
		case r.Dept != nil:
			line = []any{r.Dept.Name}
		case r.Model != nil:
			kind := "内网"
			if r.Model.ProviderKind == protocol.AIProviderPublic {
				kind = "公网"
			}
			line = []any{r.Model.ProviderName, kind, r.Model.Model}
		default:
			line = []any{aiFeatureNames[r.Feature]}
		}
		line = append(line, r.Requests, r.TokensIn, r.TokensOut, r.Tokens, r.PublicRequests)
		if q.GroupBy != protocol.AIUsageByUser {
			line = append(line, int64(r.Users))
		}
		if byPerson {
			line = append(line, int64(r.QuotaHits))
		}
		rows = append(rows, line)
	}
	data, err := aiXLSX(rows)
	if err != nil {
		reply(c, 0, nil, fail(http.StatusInternalServerError, protocol.CodeInternal, "导出失败", nil))
		return
	}
	c.Header("Content-Disposition", fileDisposition(fmt.Sprintf("AI用量-按%s-%s-%s.xlsx", name, q.From, q.To)))
	c.Data(http.StatusOK, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", data)
}

// aiXLSX 生成只有一张表的最小 Excel 文件（单元格只有文字和整数）。
func aiXLSX(rows [][]any) ([]byte, error) {
	var sheet bytes.Buffer
	sheet.WriteString(xml.Header + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	const cols = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for i, row := range rows {
		fmt.Fprintf(&sheet, `<row r="%d">`, i+1)
		for j, v := range row {
			ref := cols[j:j+1] + strconv.Itoa(i+1)
			switch x := v.(type) {
			case int64:
				fmt.Fprintf(&sheet, `<c r="%s"><v>%d</v></c>`, ref, x)
			default:
				fmt.Fprintf(&sheet, `<c r="%s" t="inlineStr"><is><t>`, ref)
				if err := xml.EscapeText(&sheet, []byte(fmt.Sprint(x))); err != nil {
					return nil, err
				}
				sheet.WriteString(`</t></is></c>`)
			}
		}
		sheet.WriteString(`</row>`)
	}
	sheet.WriteString(`</sheetData></worksheet>`)
	const rels = "http://schemas.openxmlformats.org/package/2006/relationships"
	const docRel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	files := []struct{ name, body string }{
		{"[Content_Types].xml", xml.Header + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
			`</Types>`},
		{"_rels/.rels", xml.Header + `<Relationships xmlns="` + rels + `"><Relationship Id="rId1" Type="` + docRel +
			`/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", xml.Header + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` +
			docRel + `"><sheets><sheet name="AI 用量" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", xml.Header + `<Relationships xmlns="` + rels + `"><Relationship Id="rId1" Type="` + docRel +
			`/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", sheet.String()},
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ---- 知识库索引 ----

func (s *Server) aiHandleKBStats(c *gin.Context) {
	st := aiSt(s)
	v := protocol.AIKBStats{Available: true, Rebuilding: st.rebuilding, RebuildStartedAt: st.rebuildAt}
	if v.Rebuilding {
		v.RebuildStatus = protocol.MonitorRunRunning
	} else if v.RebuildStartedAt != nil {
		v.RebuildStatus = protocol.MonitorRunSucceeded
	}
	for _, d := range st.docs {
		switch d.status {
		case protocol.AIKBDone:
			v.Done++
			v.Chunks += int64(len(d.paras))
		case protocol.AIKBPending:
			v.Pending++
			if at := d.updatedAt; v.OldestPendingAt == nil || at.Before(*v.OldestPendingAt) {
				v.OldestPendingAt = &at
			}
		case protocol.AIKBFailed:
			v.Failed++
		case protocol.AIKBSkipped:
			v.Skipped++
		}
	}
	reply(c, http.StatusOK, v, nil)
}

func (s *Server) aiHandleKBJobs(c *gin.Context) {
	var q protocol.AIKBJobQuery
	if !bindQuery(c, &q) {
		return
	}
	if q.Status != "" && !slices.Contains([]string{protocol.AIKBPending, protocol.AIKBDone, protocol.AIKBFailed,
		protocol.AIKBSkipped}, q.Status) {
		reply(c, 0, nil, badField("status", "invalid"))
		return
	}
	items := []protocol.AIKBJob{}
	for _, d := range aiSt(s).docs {
		if (q.Status != "" && d.status != q.Status) || (q.SpaceID != 0 && d.spaceID != q.SpaceID) {
			continue
		}
		j := protocol.AIKBJob{FileID: d.fileID, FileName: d.name, Space: protocol.AISpaceRef{ID: d.spaceID,
			Name: s.aiSpaceName(d.spaceID)}, Status: d.status, SkipReason: d.skipReason, UpdatedAt: d.updatedAt}
		if !s.aiInDeptSpace(d.spaceID) {
			j.FileName = ""
		}
		if d.status == protocol.AIKBDone {
			j.Chunks = len(d.paras)
		}
		if d.status == protocol.AIKBFailed {
			j.Error = d.errMsg
		}
		items = append(items, j)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		}
		return items[i].FileID > items[j].FileID
	})
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.AIKBJobListResponse{Items: pg, NextCursor: next}, nil)
}

// aiHandleKBRetry 把失败的文件重新排队，kbDelay 后标为已入库。
func (s *Server) aiHandleKBRetry(c *gin.Context) {
	var req protocol.AIKBRetryRequest
	body, err := c.GetRawData()
	if err == nil && len(bytes.TrimSpace(body)) > 0 { // 没有请求体表示全部失败的文件
		err = json.Unmarshal(body, &req)
	}
	if err != nil {
		reply(c, 0, nil, invalidRequest(map[string]any{"body": "invalid_json"}))
		return
	}
	st := aiSt(s)
	now := s.aiNow()
	var queued []*aiDoc
	for _, d := range st.docs {
		if d.status == protocol.AIKBFailed && (len(req.FileIDs) == 0 || slices.Contains(req.FileIDs, d.fileID)) {
			d.status, d.errMsg, d.updatedAt = protocol.AIKBPending, "", now
			queued = append(queued, d)
		}
	}
	if len(queued) > 0 {
		time.AfterFunc(st.kbDelay, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, d := range queued {
				if d.status == protocol.AIKBPending {
					d.status, d.updatedAt = protocol.AIKBDone, s.aiNow()
				}
			}
		})
	}
	reply(c, http.StatusOK, protocol.AIKBQueuedResponse{Queued: int64(len(queued))}, nil)
}

// aiHandleKBRebuild 只标记“正在重建”，kbDelay 后结束；期间检索照常用原来的索引。
func (s *Server) aiHandleKBRebuild(c *gin.Context) {
	st := aiSt(s)
	if st.rebuilding {
		reply(c, 0, nil, conflictMsg("正在全量重建，请等它完成"))
		return
	}
	now := s.aiNow()
	st.rebuilding, st.rebuildAt = true, &now
	time.AfterFunc(st.kbDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		st.rebuilding = false
	})
	reply(c, http.StatusOK, protocol.AIKBQueuedResponse{Queued: int64(len(st.docs))}, nil)
}

// ---- 模型服务指标 ----

// aiBaseMetrics 是各提供方的示例指标：窗口内的请求数、首字延迟 P95、失败率；接口桩里新发起的任务另外计入请求数。
var aiBaseMetrics = map[int64]struct {
	requests int64
	ttft     int
	fail     float64
}{1: {126, 820, 0.008}, 2: {3, 0, 1}}

func (s *Server) aiHandleMetrics(c *gin.Context) {
	st := aiSt(s)
	now := s.aiNow()
	today := aiDay(now)
	v := protocol.AIMetrics{At: now, WindowS: aiMetricsWindow, PublicEnabled: st.public.Enabled,
		Providers: []protocol.AIProviderMetrics{}}
	var failed float64
	var total int64
	for _, p := range st.providers {
		base := aiBaseMetrics[p.id]
		m := protocol.AIProviderMetrics{ID: p.id, Name: p.name, Kind: p.kind, Status: st.status(p), Failing: st.status(p) == protocol.AIProviderStatusDown,
			InFlight: st.running[p.id], MaxConcurrency: p.maxConc, QueueLen: len(st.queues[p.id]),
			TTFTP95MS: base.ttft, FailRate: base.fail, Requests: base.requests}
		for _, t := range st.tasks {
			if t.ref.pid == p.id && now.Sub(t.createdAt) < aiMetricsWindow*time.Second {
				m.Requests++
			}
		}
		v.QueueLen += m.QueueLen
		v.InFlight += m.InFlight
		v.TTFTP95MS = max(v.TTFTP95MS, m.TTFTP95MS)
		failed += m.FailRate * float64(m.Requests)
		total += m.Requests
		v.Providers = append(v.Providers, m)
	}
	if total > 0 {
		v.FailRate = failed / float64(total)
	}
	for _, d := range st.docs {
		if d.status == protocol.AIKBPending {
			v.KBBacklog++
		}
	}
	for _, r := range st.usage {
		if r.date == today && r.pkind == protocol.AIProviderPublic {
			v.PublicRequestsToday++
		}
	}
	reply(c, http.StatusOK, v, nil)
}
