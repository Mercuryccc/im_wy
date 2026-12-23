package admin

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 资料字段的可见范围（docs/api/http/admin.md「GET /api/v1/admin/visibility/fields」）。

const overridesMax = 200

// fieldsView 补上姓名，按人和字段的固定顺序排列。
func fieldsView(snap *org.Snapshot, v protocol.AdminFieldVisibilityList) protocol.AdminFieldVisibilityList {
	order := func(field string) int { return slices.Index(settings.Fields, field) }
	out := protocol.AdminFieldVisibilityList{Items: slices.Clone(v.Items), Overrides: []protocol.AdminFieldOverride{}}
	slices.SortFunc(out.Items, func(x, y protocol.AdminFieldVisibility) int { return cmp.Compare(order(x.Field), order(y.Field)) })
	for _, o := range v.Overrides {
		o.DisplayName = userRef(snap, o.UserID).DisplayName
		out.Overrides = append(out.Overrides, o)
	}
	slices.SortFunc(out.Overrides, func(x, y protocol.AdminFieldOverride) int {
		return cmp.Or(cmp.Compare(x.UserID, y.UserID), cmp.Compare(order(x.Field), order(y.Field)))
	})
	return out
}

func (h *Handler) fields(c *gin.Context, a *Actor) (int, any, error) {
	v, err := h.svc.settings.FieldSettings(c.Request.Context())
	return http.StatusOK, fieldsView(a.snap, v), err
}

// checkFields 检查请求，返回要保存的内容（不含姓名）。
func checkFields(snap *org.Snapshot, req protocol.AdminFieldVisibilityList) (v protocol.AdminFieldVisibilityList, fields map[string]string) {
	valid := func(field, scope string) bool {
		return slices.Contains(settings.Fields, field) &&
			slices.Contains([]string{protocol.AdminFieldScopeAll, protocol.AdminFieldScopeSameDept, protocol.AdminFieldScopeNobody}, scope)
	}
	fields = map[string]string{}
	seen := map[string]bool{}
	for _, it := range req.Items {
		if !valid(it.Field, it.Scope) || seen[it.Field] {
			fields["items"] = "invalid"
		}
		seen[it.Field] = true
	}
	if len(seen) != len(settings.Fields) {
		fields["items"] = "incomplete" // 必须列出全部字段
	}
	v = protocol.AdminFieldVisibilityList{Items: req.Items, Overrides: []protocol.AdminFieldOverride{}}
	if len(req.Overrides) > overridesMax {
		fields["overrides"] = "too_many"
		return v, fields
	}
	for _, o := range req.Overrides {
		_, ok := snap.User(o.UserID)
		switch {
		case !ok:
			fields["overrides"] = "user_not_found"
		case !valid(o.Field, o.Scope):
			fields["overrides"] = "invalid"
		case slices.ContainsFunc(v.Overrides, func(x protocol.AdminFieldOverride) bool { return x.UserID == o.UserID && x.Field == o.Field }):
			fields["overrides"] = "duplicate"
		}
		v.Overrides = append(v.Overrides, protocol.AdminFieldOverride{UserID: o.UserID, Field: o.Field, Scope: o.Scope})
	}
	return v, fields
}

func (h *Handler) setFields(c *gin.Context, a *Actor) (int, any, error) {
	ctx := c.Request.Context()
	var req protocol.AdminFieldVisibilityList
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	v, bad := checkFields(a.snap, req)
	if len(bad) > 0 {
		return 0, nil, invalidFields(bad)
	}
	old, err := h.svc.settings.SetFields(ctx, a.UserID, v)
	if err != nil {
		return 0, nil, err
	}
	after := fieldsView(a.snap, v)
	h.svc.record(ctx, a, entry{action: "admin.field_visibility.update", summary: "设置资料字段可见范围",
		detail: map[string]any{"before": fieldsView(a.snap, old), "after": after}})
	h.svc.notifier.OrgChanged(ctx) // 不取变更序号：同步版本里带设置的摘要
	return http.StatusOK, after, nil
}
