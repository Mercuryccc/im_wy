package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"im/server/internal/audit"
	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 能力路由（docs/api/http/ai.md「能力路由」）。

// selectableMax 是一项能力最多几个用户可选的模型。
const selectableMax = 10

// route 是一项能力的路由；没有配置过的是零值。
type route struct {
	primary, fallback ref // 没有备选时为零值
	selectable        []ref
	allowPublic       bool
	scope             string
	depts             []int64
	updatedAt         time.Time
	updatedBy         int64
}

// refs 是引用到的全部模型。
func (r route) refs() []ref { return append([]ref{r.primary, r.fallback}, r.selectable...) }

// loadRoutes 读出四项能力的路由。
func loadRoutes(ctx context.Context, q *db.Queries) (map[string]route, error) {
	rows, err := q.AIRoutes(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]route{}
	for _, x := range rows {
		r := route{primary: parseRef(x.PrimaryModel), fallback: parseRef(x.FallbackModel), allowPublic: x.AllowPublic, scope: x.PublicScope, updatedAt: x.UpdatedAt, updatedBy: x.UpdatedBy}
		var ids []string
		if err := json.Unmarshal(x.SelectableModels, &ids); err != nil {
			return nil, fmt.Errorf("能力 %s 的可选模型：%w", x.Feature, err)
		}
		for _, id := range ids {
			r.selectable = append(r.selectable, parseRef(id))
		}
		if err := json.Unmarshal(x.PublicDeptIds, &r.depts); err != nil {
			return nil, fmt.Errorf("能力 %s 的开放部门：%w", x.Feature, err)
		}
		out[x.Feature] = r
	}
	return out, nil
}

// routeFacts 是操作日志里比较的内容。
type routeFacts struct {
	Primary       string   `json:"primary"`
	Fallback      string   `json:"fallback"`
	Selectable    []string `json:"selectable_models"`
	AllowPublic   bool     `json:"allow_public"`
	PublicScope   string   `json:"public_scope"`
	PublicDeptIDs []int64  `json:"public_dept_ids"`
}

func (r route) facts() routeFacts {
	v := routeFacts{r.primary.id(), r.fallback.id(), []string{}, r.allowPublic, r.scope, r.depts}
	for _, x := range r.selectable {
		v.Selectable = append(v.Selectable, x.id())
	}
	return v
}

func modelRef(x ref, list []db.AiProvider) *protocol.AIModelRef {
	m := &protocol.AIModelRef{ProviderID: x.provider, Model: x.model, ModelID: x.id()}
	if p, err := find(list, x.provider); err == nil {
		m.ProviderName, m.ProviderKind = p.Name, p.Kind
	}
	return m
}

func routeView(feature string, r route, list []db.AiProvider, snap *org.Snapshot) protocol.AIRoute {
	v := protocol.AIRoute{Feature: feature, SelectableModels: []protocol.AIModelRef{}, AllowPublic: r.allowPublic, PublicScope: r.scope, PublicDepts: []protocol.DeptRef{}}
	model := func(x ref) *protocol.AIModelRef {
		if x == (ref{}) {
			return nil
		}
		return modelRef(x, list)
	}
	v.Primary, v.Fallback = model(r.primary), model(r.fallback)
	for _, x := range r.selectable {
		v.SelectableModels = append(v.SelectableModels, *model(x))
	}
	for _, id := range r.depts {
		if d, ok := snap.Dept(id); ok && snap.Live(id) { // 部门已经删掉的不列
			v.PublicDepts = append(v.PublicDepts, protocol.DeptRef{ID: id, Name: d.Name})
		}
	}
	if r.updatedAt.IsZero() {
		v.PublicScope = protocol.AIPublicScopeDepts
	} else {
		v.UpdatedAt, v.UpdatedBy = &r.updatedAt, userRef(snap, r.updatedBy)
	}
	return v
}

// Routes 列出四项能力的路由；没有配置过的首选为空。
func (s *Service) Routes(ctx context.Context) (*protocol.AIRouteListResponse, error) {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	routes, err := loadRoutes(ctx, s.q)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AIRouteListResponse{}
	for _, f := range features {
		resp.Items = append(resp.Items, routeView(f, routes[f], list, snap))
	}
	return resp, nil
}

// SetRoute 整体替换一项能力的路由。新开放了公网的要带 confirm_public，否则不改，返回会新开放什么。
func (s *Service) SetRoute(ctx context.Context, who Actor, feature string, req protocol.AIRouteUpdateRequest) (*protocol.AIRoute, error) {
	if !slices.Contains(features, feature) {
		return nil, invalidFields(map[string]string{"feature": "invalid"})
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	var out protocol.AIRoute
	var changes map[string]any
	if err := s.locked(ctx, func(q *db.Queries, list []db.AiProvider) error {
		routes, err := loadRoutes(ctx, q)
		if err != nil {
			return err
		}
		old := routes[feature]
		v, err := newRoute(req, old, list, snap)
		if err != nil {
			return err
		}
		if err := confirmPublic(old, v, req.ConfirmPublic); err != nil {
			return err
		}
		f := v.facts()
		if changes = audit.Changes(old.facts(), f); len(changes) == 0 {
			out = routeView(feature, old, list, snap)
			return nil
		}
		selectable, _ := json.Marshal(f.Selectable) // 字符串和数字的数组，不会出错
		depts, _ := json.Marshal(f.PublicDeptIDs)
		v.updatedAt, v.updatedBy = s.now(), who.UserID
		out = routeView(feature, v, list, snap)
		return q.PutAIRoute(ctx, db.PutAIRouteParams{Feature: feature, PrimaryModel: f.Primary, FallbackModel: f.Fallback, SelectableModels: selectable, AllowPublic: f.AllowPublic,
			PublicScope: f.PublicScope, PublicDeptIds: depts, UpdatedAt: v.updatedAt, UpdatedBy: who.UserID})
	}); err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		name := map[string]string{protocol.AIFeatureChat: "对话助手", protocol.AIFeatureSummary: "会话总结", protocol.AIFeatureWriting: "写作辅助", protocol.AIFeatureKB: "知识库问答"}[feature]
		s.Auditor.Record(context.WithoutCancel(ctx), who.entry("ai.route.update", "ai_route:"+feature, name, "修改"+name+"用的模型", map[string]any{"changes": changes, "confirm_public": req.ConfirmPublic}))
	}
	return &out, nil
}

// newRoute 检查请求，换成要保存的路由。old 是现在的：里面的部门后来删掉了的，直接去掉，不妨碍改别的设置。
func newRoute(req protocol.AIRouteUpdateRequest, old route, list []db.AiProvider, snap *org.Snapshot) (route, error) {
	bad := map[string]string{}
	model := func(field string, m protocol.AIModelRef) ref {
		if p, err := find(list, m.ProviderID); err == nil {
			if f, err := factsOf(p); err == nil && slices.Contains(f.Models, m.Model) {
				return ref{m.ProviderID, m.Model}
			}
		}
		bad[field] = "not_found"
		return ref{}
	}
	v := route{allowPublic: req.AllowPublic, scope: req.PublicScope, selectable: []ref{}, depts: []int64{}}
	if req.Primary == (protocol.AIModelRef{}) {
		bad["primary"] = "required"
	} else {
		v.primary = model("primary", req.Primary)
	}
	if req.Fallback != nil {
		if v.fallback = model("fallback", *req.Fallback); v.fallback == v.primary && bad["fallback"] == "" {
			bad["fallback"] = "same_as_primary"
		}
	}
	if len(req.SelectableModels) > selectableMax {
		bad["selectable_models"] = "too_many"
	} else {
		var seen []ref
		for _, m := range req.SelectableModels {
			x := model("selectable_models", m)
			if x != (ref{}) && slices.Contains(seen, x) {
				bad["selectable_models"] = "duplicate"
			}
			if seen = append(seen, x); x != v.primary { // 首选总是可选
				v.selectable = append(v.selectable, x)
			}
		}
	}
	switch v.scope {
	case "":
		v.scope = protocol.AIPublicScopeDepts
	case protocol.AIPublicScopeAll, protocol.AIPublicScopeDepts:
	default:
		bad["public_scope"] = "invalid"
	}
	for _, id := range req.PublicDeptIDs {
		switch {
		case snap.Live(id):
			if !slices.Contains(v.depts, id) {
				v.depts = append(v.depts, id)
			}
		case !slices.Contains(old.depts, id):
			bad["public_dept_ids"] = "not_found"
		}
	}
	if len(bad) > 0 {
		return v, invalidFields(bad)
	}
	return v, nil
}

// confirmPublic 检查这次有没有新开放公网：总的由关变开、改成全员、增加了部门，任一项都要二次确认。
func confirmPublic(old, v route, confirmed bool) error {
	allow, all, added := !old.allowPublic && v.allowPublic, old.scope != protocol.AIPublicScopeAll && v.scope == protocol.AIPublicScopeAll, []int64{}
	for _, id := range v.depts {
		if !slices.Contains(old.depts, id) {
			added = append(added, id)
		}
	}
	if confirmed || !allow && !all && len(added) == 0 {
		return nil
	}
	return fail(http.StatusBadRequest, protocol.CodeAIPublicConfirmRequired, "这次修改会新开放公网模型，请确认后再保存",
		map[string]any{"allow_public": allow, "scope_all": all, "added_dept_ids": added})
}
