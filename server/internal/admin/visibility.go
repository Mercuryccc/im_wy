package admin

import (
	"context"
	"net/http"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 通讯录可见性规则（docs/api/http/admin.md「通讯录可见性」）。规则的计算在 org 模块。

const (
	ruleHiddenMax  = 50
	ruleVisibleMax = 200
)

func ruleTarget(id int64) string { return "visibility_rule:" + strconv.FormatInt(id, 10) }

func ruleLabel(kind string) string {
	if kind == org.RuleDeptIsolation {
		return "部门隔离"
	}
	return "人员隐藏"
}

func ruleView(snap *org.Snapshot, r org.Rule) protocol.AdminVisibilityRule {
	depts := func(ids []int64) []protocol.DeptRef {
		out := []protocol.DeptRef{}
		for _, id := range ids {
			ref := protocol.DeptRef{ID: id}
			if d, ok := snap.Dept(id); ok {
				ref.Name = d.Name
			}
			out = append(out, ref)
		}
		return out
	}
	v := protocol.AdminVisibilityRule{ID: r.ID, Kind: r.Kind, Enabled: r.Enabled, UpdatedAt: r.UpdatedAt}
	if r.Kind == org.RuleDeptIsolation {
		v.Depts = depts(r.DeptIDs)
	} else {
		v.HiddenUsers, v.VisibleDepts, v.VisibleUsers = adminRefs(snap, r.HiddenUserIDs), depts(r.VisibleDeptIDs), adminRefs(snap, r.VisibleUserIDs)
	}
	return v
}

func userRef(snap *org.Snapshot, id int64) protocol.UserRef {
	ref := protocol.UserRef{ID: id}
	if u, ok := snap.User(id); ok {
		ref.DisplayName = u.DisplayName
	}
	return ref
}

// adminRefs 是带主部门和职务的人员引用，顺序同 ids；快照里没有的只有 id。
func adminRefs(snap *org.Snapshot, ids []int64) []protocol.AdminUserRef {
	out := []protocol.AdminUserRef{}
	for _, id := range ids {
		ref := protocol.AdminUserRef{ID: id}
		if u, ok := snap.User(id); ok {
			ref.DisplayName = u.DisplayName
			if len(u.Depts) > 0 { // 主部门在前
				ref.Title = u.Depts[0].Title
				if d, ok := snap.Dept(u.Depts[0].DeptID); ok {
					ref.DeptName = d.Name
				}
			}
		}
		out = append(out, ref)
	}
	return out
}

// uniq 去掉重复的 ID，保留顺序。
func uniq(ids []int64) []int64 {
	out := []int64{}
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// checkRule 检查规则的内容和重复。
func checkRule(snap *org.Snapshot, r org.Rule) error {
	fields := map[string]string{}
	users := func(key string, ids []int64, limit int) {
		if len(ids) > limit {
			fields[key] = "too_many"
		}
		for _, id := range ids {
			if _, ok := snap.User(id); !ok {
				fields[key] = "not_found"
			}
		}
	}
	missing := func(id int64) bool { return !snap.Live(id) }
	switch r.Kind {
	case org.RuleDeptIsolation:
		isRoot := func(id int64) bool { d, _ := snap.Dept(id); return d.ParentID == 0 }
		switch ids := r.DeptIDs; {
		case len(ids) != 2:
			fields["dept_ids"] = "need_two"
		case slices.ContainsFunc(ids, missing):
			fields["dept_ids"] = "not_found"
		case slices.ContainsFunc(ids, isRoot):
			fields["dept_ids"] = "root"
		case slices.Contains(snap.Ancestors(ids[0]), ids[1]) || slices.Contains(snap.Ancestors(ids[1]), ids[0]):
			fields["dept_ids"] = "nested" // 不能互为上下级
		}
		for key, ids := range map[string][]int64{"hidden_user_ids": r.HiddenUserIDs, "visible_dept_ids": r.VisibleDeptIDs,
			"visible_user_ids": r.VisibleUserIDs} {
			if len(ids) > 0 {
				fields[key] = "not_allowed"
			}
		}
	case org.RuleUserHidden:
		if len(r.HiddenUserIDs) == 0 {
			fields["hidden_user_ids"] = "required"
		}
		users("hidden_user_ids", r.HiddenUserIDs, ruleHiddenMax)
		users("visible_user_ids", r.VisibleUserIDs, ruleVisibleMax)
		switch {
		case len(r.VisibleDeptIDs) == 0 && len(r.VisibleUserIDs) == 0:
			fields["visible_dept_ids"] = "required" // 与 visible_user_ids 至少填一项
		case slices.ContainsFunc(r.VisibleDeptIDs, missing):
			fields["visible_dept_ids"] = "not_found"
		}
		if len(r.DeptIDs) > 0 {
			fields["dept_ids"] = "not_allowed"
		}
	default:
		fields["kind"] = "invalid"
	}
	if len(fields) > 0 {
		return invalidFields(fields)
	}
	for _, o := range snap.Rules() { // 没有启用的也算
		if r.Kind == org.RuleDeptIsolation && o.Kind == r.Kind && o.ID != r.ID &&
			slices.Contains(o.DeptIDs, r.DeptIDs[0]) && slices.Contains(o.DeptIDs, r.DeptIDs[1]) {
			return conflict("已有这两个部门的隔离规则")
		}
	}
	return nil
}

func (h *Handler) listRules(_ *gin.Context, a *Actor) (int, any, error) {
	resp := protocol.AdminVisibilityRuleListResponse{Items: []protocol.AdminVisibilityRule{}}
	for _, r := range a.snap.Rules() {
		resp.Items = append(resp.Items, ruleView(a.snap, r))
	}
	return http.StatusOK, resp, nil
}

func (h *Handler) createRule(c *gin.Context, a *Actor) (int, any, error) {
	ctx := c.Request.Context()
	var req protocol.AdminVisibilityRuleCreateRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	var v protocol.AdminVisibilityRule
	err := h.svc.change(ctx, a, sysOnly, func(x *change) error {
		r := org.Rule{Kind: req.Kind, Enabled: req.Enabled == nil || *req.Enabled, DeptIDs: uniq(req.DeptIDs), HiddenUserIDs: uniq(req.HiddenUserIDs),
			VisibleDeptIDs: uniq(req.VisibleDeptIDs), VisibleUserIDs: uniq(req.VisibleUserIDs), UpdatedAt: x.now}
		if err := checkRule(x.a.snap, r); err != nil {
			return err
		}
		if _, err := x.nextFull(ctx); err != nil {
			return err
		}
		subject, scope := r.Encode()
		id, err := x.q.InsertVisibilityRule(ctx, db.InsertVisibilityRuleParams{Kind: r.Kind, Subject: subject, Scope: scope, Enabled: r.Enabled,
			CreatedAt: x.now, UpdatedAt: x.now})
		if err != nil {
			return err
		}
		r.ID = id
		v = ruleView(x.a.snap, r)
		x.log(entry{action: "admin.visibility_rule.create", target: ruleTarget(id), label: ruleLabel(r.Kind), summary: "新建可见性规则",
			detail: map[string]any{"after": v}})
		return nil
	})
	return http.StatusCreated, v, err
}

// changeRule 找到规则后交给 fn 修改。
func (s *Service) changeRule(ctx context.Context, a *Actor, id int64, fn func(x *change, r org.Rule) error) error {
	return s.change(ctx, a, sysOnly, func(x *change) error {
		rules := x.a.snap.Rules()
		i := slices.IndexFunc(rules, func(r org.Rule) bool { return r.ID == id })
		if i < 0 {
			return notFound("规则不存在")
		}
		return fn(x, rules[i])
	})
}

func (h *Handler) updateRule(c *gin.Context, a *Actor) (int, any, error) {
	ctx := c.Request.Context()
	var req protocol.AdminVisibilityRuleUpdateRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	var v protocol.AdminVisibilityRule
	err := h.svc.changeRule(ctx, a, pathID(c, "rule_id"), func(x *change, old org.Rule) error {
		r := old
		r.UpdatedAt = x.now
		if req.Enabled != nil {
			r.Enabled = *req.Enabled
		}
		for _, f := range []struct {
			v   *[]int64
			dst *[]int64
		}{{req.DeptIDs, &r.DeptIDs}, {req.HiddenUserIDs, &r.HiddenUserIDs}, {req.VisibleDeptIDs, &r.VisibleDeptIDs}, {req.VisibleUserIDs, &r.VisibleUserIDs}} {
			if f.v != nil {
				*f.dst = uniq(*f.v)
			}
		}
		if err := checkRule(x.a.snap, r); err != nil {
			return err
		}
		if _, err := x.nextFull(ctx); err != nil {
			return err
		}
		v = ruleView(x.a.snap, r)
		x.log(entry{action: "admin.visibility_rule.update", target: ruleTarget(r.ID), label: ruleLabel(r.Kind), summary: "修改可见性规则",
			detail: map[string]any{"before": ruleView(x.a.snap, old), "after": v}})
		subject, scope := r.Encode()
		return x.q.UpdateVisibilityRule(ctx, db.UpdateVisibilityRuleParams{Subject: subject, Scope: scope, Enabled: r.Enabled, UpdatedAt: x.now, ID: r.ID})
	})
	return http.StatusOK, v, err
}

func (h *Handler) deleteRule(c *gin.Context, a *Actor) (int, any, error) {
	ctx := c.Request.Context()
	return http.StatusNoContent, nil, h.svc.changeRule(ctx, a, pathID(c, "rule_id"), func(x *change, r org.Rule) error {
		if _, err := x.nextFull(ctx); err != nil {
			return err
		}
		x.log(entry{action: "admin.visibility_rule.delete", target: ruleTarget(r.ID), label: ruleLabel(r.Kind), summary: "删除可见性规则",
			detail: map[string]any{"before": ruleView(x.a.snap, r)}})
		return x.q.DeleteVisibilityRule(ctx, r.ID)
	})
}

// previewVisibility 列出某人看不到谁。看不到的人也不能新建单聊（im 模块按同一个判断），所以两个名单相同。
// 停用的账号和系统内置管理员本来就不在通讯录里，不算。
func (h *Handler) previewVisibility(c *gin.Context, a *Actor) (int, any, error) {
	var q protocol.AdminVisibilityPreviewRequest
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	if q.UserID <= 0 {
		return 0, nil, invalid("user_id", "required")
	}
	if _, ok := a.snap.User(q.UserID); !ok {
		return 0, nil, notFound("人员不存在")
	}
	resp := protocol.AdminVisibilityPreview{User: userRef(a.snap, q.UserID), HiddenUsers: []protocol.UserRef{}, MatchedRuleIDs: []int64{}}
	for _, id := range a.snap.ActiveUsers() {
		if u, _ := a.snap.User(id); id == q.UserID || u.Builtin {
			continue
		}
		rules := a.snap.HiddenBy(q.UserID, id)
		if len(rules) == 0 {
			resp.VisibleCount++
			continue
		}
		resp.HiddenUsers = append(resp.HiddenUsers, userRef(a.snap, id))
		resp.MatchedRuleIDs = append(resp.MatchedRuleIDs, rules...)
	}
	resp.NoChatUsers = resp.HiddenUsers
	slices.Sort(resp.MatchedRuleIDs)
	resp.MatchedRuleIDs = slices.Compact(resp.MatchedRuleIDs)
	return http.StatusOK, resp, nil
}
