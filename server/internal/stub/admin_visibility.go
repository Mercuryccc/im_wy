package stub

// 管理后台 · 通讯录可见性：docs/api/http/admin.md「通讯录可见性」的接口桩。
// 规则存在本模块里，只影响本模块的预览；资料字段的可见范围同步到 Server.user.hidden，通讯录接口据此隐藏字段。

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"im/server/internal/protocol"
)

const (
	adminRuleHiddenMax  = 50
	adminRuleVisibleMax = 200
	adminOverridesMax   = 200
)

// adminFieldOrder 是可单独设可见范围的资料字段，也是响应里的顺序。
var adminFieldOrder = []string{protocol.OrgFieldPhone, protocol.OrgFieldExtension, protocol.OrgFieldOffice}

// adminRule 是一条可见性规则。
type adminRule struct {
	id             int64
	kind           string
	enabled        bool
	deptIDs        []int64
	hiddenUserIDs  []int64
	visibleDeptIDs []int64
	visibleUserIDs []int64
	updatedAt      time.Time
}

// adminSeedVisibility 装入示例规则和字段可见范围：赵磊只对信息技术部和周敏可见；
// 赵磊、李娜的手机号单独设为不公开（与公共示例数据的 hidden 一致），其余字段全员可见。
func adminSeedVisibility(s *Server, now time.Time) {
	st := s.adminDB()
	st.rules = []*adminRule{{id: 501, kind: protocol.AdminRuleUserHidden, enabled: true, hiddenUserIDs: []int64{12},
		visibleDeptIDs: []int64{3}, visibleUserIDs: []int64{41}, updatedAt: now.Add(-20 * 24 * time.Hour)}}
	st.fieldScopes = map[string]string{}
	for _, f := range adminFieldOrder {
		st.fieldScopes[f] = protocol.AdminFieldScopeAll
	}
	st.overrides = []protocol.AdminFieldOverride{
		{UserID: 12, Field: protocol.OrgFieldPhone, Scope: protocol.AdminFieldScopeNobody},
		{UserID: 21, Field: protocol.OrgFieldPhone, Scope: protocol.AdminFieldScopeNobody},
	}
}

func (s *Server) adminRuleView(rl *adminRule) protocol.AdminVisibilityRule {
	depts := func(ids []int64) []protocol.DeptRef {
		out := []protocol.DeptRef{}
		for _, id := range ids {
			out = append(out, s.deptRef(id))
		}
		return out
	}
	users := func(ids []int64) []protocol.AdminUserRef {
		out := []protocol.AdminUserRef{}
		for _, id := range ids {
			out = append(out, s.adminUserRef(id))
		}
		return out
	}
	v := protocol.AdminVisibilityRule{ID: rl.id, Kind: rl.kind, Enabled: rl.enabled, UpdatedAt: rl.updatedAt.UTC().Truncate(time.Millisecond)}
	if rl.kind == protocol.AdminRuleDeptIsolation {
		v.Depts = depts(rl.deptIDs)
	} else {
		v.HiddenUsers, v.VisibleDepts, v.VisibleUsers = users(rl.hiddenUserIDs), depts(rl.visibleDeptIDs), users(rl.visibleUserIDs)
	}
	return v
}

// adminUniq 去掉重复的 ID，保持原顺序。
func adminUniq(ids []int64) []int64 {
	out := []int64{}
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// adminCheckRule 校验规则内容，返回 details.fields（为空表示合格）。
func (s *Server) adminCheckRule(rl *adminRule) map[string]any {
	fields := map[string]any{}
	usersExist := func(key string, ids []int64, limit int) {
		if len(ids) > limit {
			fields[key] = "too_many"
		}
		for _, id := range ids {
			if s.users[id] == nil {
				fields[key] = "not_found"
			}
		}
	}
	switch rl.kind {
	case protocol.AdminRuleDeptIsolation:
		ids := rl.deptIDs
		switch {
		case len(ids) != 2:
			fields["dept_ids"] = "need_two"
		case s.depts[ids[0]] == nil || s.depts[ids[1]] == nil:
			fields["dept_ids"] = "not_found"
		case s.depts[ids[0]].parentID == 0 || s.depts[ids[1]].parentID == 0:
			fields["dept_ids"] = "root"
		case slices.Contains(s.subDepts(ids[0]), ids[1]) || slices.Contains(s.subDepts(ids[1]), ids[0]):
			fields["dept_ids"] = "nested" // 不能互为上下级
		}
		for key, ids := range map[string][]int64{"hidden_user_ids": rl.hiddenUserIDs, "visible_dept_ids": rl.visibleDeptIDs,
			"visible_user_ids": rl.visibleUserIDs} {
			if len(ids) > 0 {
				fields[key] = "not_allowed"
			}
		}
	case protocol.AdminRuleUserHidden:
		if len(rl.hiddenUserIDs) == 0 {
			fields["hidden_user_ids"] = "required"
		}
		usersExist("hidden_user_ids", rl.hiddenUserIDs, adminRuleHiddenMax)
		usersExist("visible_user_ids", rl.visibleUserIDs, adminRuleVisibleMax)
		if len(rl.visibleDeptIDs) == 0 && len(rl.visibleUserIDs) == 0 {
			fields["visible_dept_ids"] = "required" // 与 visible_user_ids 至少填一项
		}
		for _, id := range rl.visibleDeptIDs {
			if s.depts[id] == nil {
				fields["visible_dept_ids"] = "not_found"
			}
		}
		if len(rl.deptIDs) > 0 {
			fields["dept_ids"] = "not_allowed"
		}
	default:
		fields["kind"] = "invalid"
	}
	return fields
}

// adminRuleDup 判断是否已有同样两个部门的隔离规则（except 除外）。
func (s *Server) adminRuleDup(rl *adminRule) bool {
	if rl.kind != protocol.AdminRuleDeptIsolation {
		return false
	}
	for _, o := range s.adminDB().rules {
		if o.id != rl.id && o.kind == rl.kind && len(o.deptIDs) == 2 &&
			slices.Contains(o.deptIDs, rl.deptIDs[0]) && slices.Contains(o.deptIDs, rl.deptIDs[1]) {
			return true
		}
	}
	return false
}

func (s *Server) adminFindRule(r *adminReq) (int, *adminRule, *apiError) {
	id, e := pathID(r.c, "rule_id")
	if e != nil {
		return 0, nil, e
	}
	for i, rl := range s.adminDB().rules {
		if rl.id == id {
			return i, rl, nil
		}
	}
	return 0, nil, notFoundMsg("规则不存在")
}

func (s *Server) adminListRules(_ *adminReq) (int, any, *apiError) {
	items := []protocol.AdminVisibilityRule{}
	for _, rl := range s.adminDB().rules {
		items = append(items, s.adminRuleView(rl))
	}
	return http.StatusOK, protocol.AdminVisibilityRuleListResponse{Items: items}, nil
}

func (s *Server) adminCreateRule(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminVisibilityRuleCreateRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	rl := &adminRule{kind: req.Kind, enabled: req.Enabled == nil || *req.Enabled, deptIDs: adminUniq(req.DeptIDs),
		hiddenUserIDs: adminUniq(req.HiddenUserIDs), visibleDeptIDs: adminUniq(req.VisibleDeptIDs),
		visibleUserIDs: adminUniq(req.VisibleUserIDs), updatedAt: s.now()}
	if fields := s.adminCheckRule(rl); len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	if s.adminRuleDup(rl) {
		return 0, nil, conflictMsg("已有这两个部门的隔离规则")
	}
	rl.id = s.newID()
	st := s.adminDB()
	st.rules = append(st.rules, rl)
	s.orgPushChanged()
	v := s.adminRuleView(rl)
	s.adminLog(r, "admin.visibility_rule.create", fmt.Sprintf("visibility_rule:%d", rl.id), adminRuleLabel(rl), "新建可见性规则",
		map[string]any{"after": v})
	return http.StatusCreated, v, nil
}

func adminRuleLabel(rl *adminRule) string {
	if rl.kind == protocol.AdminRuleDeptIsolation {
		return "部门隔离"
	}
	return "人员隐藏"
}

func (s *Server) adminUpdateRule(r *adminReq) (int, any, *apiError) {
	_, rl, e := s.adminFindRule(r)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.AdminVisibilityRuleUpdateRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	next := *rl
	if req.Enabled != nil {
		next.enabled = *req.Enabled
	}
	for _, f := range []struct {
		v   *[]int64
		dst *[]int64
	}{{req.DeptIDs, &next.deptIDs}, {req.HiddenUserIDs, &next.hiddenUserIDs}, {req.VisibleDeptIDs, &next.visibleDeptIDs},
		{req.VisibleUserIDs, &next.visibleUserIDs}} {
		if f.v != nil {
			*f.dst = adminUniq(*f.v)
		}
	}
	if fields := s.adminCheckRule(&next); len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	if s.adminRuleDup(&next) {
		return 0, nil, conflictMsg("已有这两个部门的隔离规则")
	}
	before := s.adminRuleView(rl)
	next.updatedAt = s.now()
	*rl = next
	s.orgPushChanged()
	v := s.adminRuleView(rl)
	s.adminLog(r, "admin.visibility_rule.update", fmt.Sprintf("visibility_rule:%d", rl.id), adminRuleLabel(rl), "修改可见性规则",
		map[string]any{"before": before, "after": v})
	return http.StatusOK, v, nil
}

func (s *Server) adminDeleteRule(r *adminReq) (int, any, *apiError) {
	i, rl, e := s.adminFindRule(r)
	if e != nil {
		return 0, nil, e
	}
	st := s.adminDB()
	before := s.adminRuleView(rl)
	st.rules = slices.Delete(st.rules, i, i+1)
	s.orgPushChanged()
	s.adminLog(r, "admin.visibility_rule.delete", fmt.Sprintf("visibility_rule:%d", rl.id), adminRuleLabel(rl), "删除可见性规则",
		map[string]any{"before": before})
	return http.StatusNoContent, nil, nil
}

// adminHides 判断启用中的规则 rl 是否让 viewer 看不到 target（docs/api/http/org.md「可见性规则」）。
func (s *Server) adminHides(rl *adminRule, viewer, target *user) bool {
	if !rl.enabled || viewer.id == target.id {
		return false
	}
	switch rl.kind {
	case protocol.AdminRuleDeptIsolation:
		a, b := s.subDepts(rl.deptIDs[0]), s.subDepts(rl.deptIDs[1])
		return (inDepts(viewer, a) && inDepts(target, b)) || (inDepts(viewer, b) && inDepts(target, a))
	case protocol.AdminRuleUserHidden:
		// 被隐藏的人自己仍能看到任何人。
		if !slices.Contains(rl.hiddenUserIDs, target.id) || slices.Contains(rl.hiddenUserIDs, viewer.id) ||
			slices.Contains(rl.visibleUserIDs, viewer.id) {
			return false
		}
		for _, d := range rl.visibleDeptIDs {
			if inDepts(viewer, s.subDepts(d)) {
				return false
			}
		}
		return true
	}
	return false
}

func (s *Server) adminPreviewVisibility(r *adminReq) (int, any, *apiError) {
	var q protocol.AdminVisibilityPreviewRequest
	if e := adminQuery(r.c, &q); e != nil {
		return 0, nil, e
	}
	if q.UserID <= 0 {
		return 0, nil, badField("user_id", "required")
	}
	viewer := s.users[q.UserID]
	if viewer == nil {
		return 0, nil, notFoundMsg("人员不存在")
	}
	resp := protocol.AdminVisibilityPreview{User: s.userRef(viewer.id), HiddenUsers: []protocol.UserRef{},
		NoChatUsers: []protocol.UserRef{}, MatchedRuleIDs: []int64{}}
	matched := map[int64]bool{}
	for _, t := range s.sortedUsers() {
		if t.id == viewer.id || t.disabled {
			continue
		}
		hidden := false
		for _, rl := range s.adminDB().rules {
			if s.adminHides(rl, viewer, t) {
				hidden, matched[rl.id] = true, true
			}
		}
		if !hidden {
			resp.VisibleCount++
			continue
		}
		// 部门隔离和人员隐藏都同时禁止主动发起单聊，所以两个名单相同。
		resp.HiddenUsers = append(resp.HiddenUsers, s.userRef(t.id))
		resp.NoChatUsers = append(resp.NoChatUsers, s.userRef(t.id))
	}
	for _, rl := range s.adminDB().rules {
		if matched[rl.id] {
			resp.MatchedRuleIDs = append(resp.MatchedRuleIDs, rl.id)
		}
	}
	return http.StatusOK, resp, nil
}

// ---- 资料字段的可见范围 ----

func (s *Server) adminFieldsView() protocol.AdminFieldVisibilityList {
	st := s.adminDB()
	v := protocol.AdminFieldVisibilityList{Items: []protocol.AdminFieldVisibility{}, Overrides: []protocol.AdminFieldOverride{}}
	for _, f := range adminFieldOrder {
		v.Items = append(v.Items, protocol.AdminFieldVisibility{Field: f, Scope: st.fieldScopes[f]})
	}
	for _, o := range st.overrides {
		o.DisplayName = s.userRef(o.UserID).DisplayName
		v.Overrides = append(v.Overrides, o)
	}
	sort.SliceStable(v.Overrides, func(i, j int) bool {
		a, b := v.Overrides[i], v.Overrides[j]
		if a.UserID != b.UserID {
			return a.UserID < b.UserID
		}
		return slices.Index(adminFieldOrder, a.Field) < slices.Index(adminFieldOrder, b.Field)
	})
	return v
}

// adminApplyFieldScopes 把字段可见范围算进此人的 hidden：范围不是“全员”的字段都算不公开
// （Server.user.hidden 不分查看者，“仅本部门”在通讯录里也按不公开处理）。
func (s *Server) adminApplyFieldScopes(u *user) {
	st := s.adminDB()
	var hidden []string
	for _, f := range adminFieldOrder {
		scope := st.fieldScopes[f]
		for _, o := range st.overrides {
			if o.UserID == u.id && o.Field == f {
				scope = o.Scope
			}
		}
		if scope != protocol.AdminFieldScopeAll {
			hidden = append(hidden, f)
		}
	}
	u.hidden = hidden
}

func (s *Server) adminGetFields(_ *adminReq) (int, any, *apiError) {
	return http.StatusOK, s.adminFieldsView(), nil
}

func (s *Server) adminPutFields(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminFieldVisibilityList
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	scopes := []string{protocol.AdminFieldScopeAll, protocol.AdminFieldScopeSameDept, protocol.AdminFieldScopeNobody}
	fields := map[string]any{}
	items := map[string]string{}
	for _, it := range req.Items {
		if !slices.Contains(adminFieldOrder, it.Field) || !slices.Contains(scopes, it.Scope) || items[it.Field] != "" {
			fields["items"] = "invalid"
		}
		items[it.Field] = it.Scope
	}
	if len(items) != len(adminFieldOrder) {
		fields["items"] = "incomplete" // 必须列出全部 3 个字段
	}
	overrides := []protocol.AdminFieldOverride{}
	if len(req.Overrides) > adminOverridesMax {
		fields["overrides"] = "too_many"
	}
	for _, o := range req.Overrides {
		switch {
		case s.users[o.UserID] == nil:
			fields["overrides"] = "user_not_found"
		case !slices.Contains(adminFieldOrder, o.Field) || !slices.Contains(scopes, o.Scope):
			fields["overrides"] = "invalid"
		case slices.ContainsFunc(overrides, func(x protocol.AdminFieldOverride) bool { return x.UserID == o.UserID && x.Field == o.Field }):
			fields["overrides"] = "duplicate"
		}
		overrides = append(overrides, protocol.AdminFieldOverride{UserID: o.UserID, Field: o.Field, Scope: o.Scope})
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	st := s.adminDB()
	before := s.adminFieldsView()
	st.fieldScopes, st.overrides = items, overrides
	for _, u := range s.users {
		s.adminApplyFieldScopes(u)
	}
	s.orgPushChanged()
	after := s.adminFieldsView()
	s.adminLog(r, "admin.field_visibility.update", "", "", "设置资料字段可见范围", map[string]any{"before": before, "after": after})
	return http.StatusOK, after, nil
}
