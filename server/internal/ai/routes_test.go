package ai

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

func TestRoutes(t *testing.T) {
	e := newEnv(t)
	in, pub := e.provider(t, "Platform", "intranet", "big", "small"), e.provider(t, "Vendor", "public", "chat")
	e.audits = nil
	var list protocol.AIRouteListResponse
	e.api(t, "GET", "/routes", "", 200, &list)
	if len(list.Items) != 4 || list.Items[0].Feature != "chat" || list.Items[3].Feature != "kb" || list.Items[0].Primary != nil || list.Items[0].SelectableModels == nil ||
		list.Items[0].PublicScope != "depts" || list.Items[0].PublicDepts == nil || list.Items[0].UpdatedAt != nil {
		t.Fatalf("没有配置时 = %+v", list.Items)
	}

	m := func(id int64, name string) string { return fmt.Sprintf(`{"provider_id":%d,"model":%q}`, id, name) }
	body := func(more string) string {
		return `{"primary":` + m(in, "big") + `,"fallback":` + m(pub, "chat") + `,"selectable_models":[` + m(in, "big") + `,` + m(in, "small") + `,` + m(pub, "chat") + `],"allow_public":true` + more + `}`
	}
	// 新开放了公网的要二次确认，没确认时不改。
	e.api(t, "PUT", "/routes/chat", body(`,"public_dept_ids":[3,3]`), `ai_public_confirm_required {"added_dept_ids":[3],"allow_public":true,"scope_all":false}`, nil)
	var r protocol.AIRoute
	e.api(t, "PUT", "/routes/chat", body(`,"public_dept_ids":[3,3],"confirm_public":true`), 200, &r)
	if r.Primary == nil || r.Primary.ModelID != fmt.Sprintf("%d:big", in) || r.Primary.ProviderName != "Platform" || r.Fallback == nil || r.Fallback.ProviderKind != "public" ||
		len(r.SelectableModels) != 3 || r.SelectableModels[0].Model != "big" || !r.AllowPublic || r.PublicScope != "depts" || !slices.Equal(r.PublicDepts, []protocol.DeptRef{{ID: 3, Name: "信息技术部"}}) ||
		r.UpdatedBy == nil || r.UpdatedBy.DisplayName != "周敏" {
		t.Errorf("保存的路由 = %+v", r)
	}
	e.api(t, "PUT", "/routes/chat", body(`,"public_dept_ids":[3]`), 200, nil) // 没有变化，不用确认
	e.api(t, "PUT", "/routes/chat", body(`,"public_dept_ids":[4,3]`), `ai_public_confirm_required {"added_dept_ids":[4],"allow_public":false,"scope_all":false}`, nil)
	e.api(t, "PUT", "/routes/chat", body(`,"public_scope":"all"`), `ai_public_confirm_required {"added_dept_ids":[],"allow_public":false,"scope_all":true}`, nil)
	e.api(t, "PUT", "/routes/chat", body(`,"public_dept_ids":[]`), 200, nil) // 缩小范围不用确认
	got := e.logs()
	if len(got) != 2 || !strings.HasPrefix(got[0], "ai.route.update ai_route:chat ") || !strings.Contains(got[0], `"confirm_public":true`) ||
		got[1] != `ai.route.update ai_route:chat {"changes":{"public_dept_ids":[[3],[]]},"confirm_public":false}` {
		t.Errorf("操作日志 = %q", got)
	}

	// 被引用的提供方和模型不能去掉；停用是允许的。
	e.api(t, "PUT", "/routes/kb", `{"primary":`+m(in, "small")+`,"allow_public":false}`, 200, nil)
	path := fmt.Sprintf("/providers/%d", in)
	e.api(t, "DELETE", path, "", `ai_provider_in_use {"features":["chat","kb"]}`, nil)
	e.api(t, "PATCH", path, `{"models":["small","new"]}`, `ai_provider_in_use {"features":["chat"]}`, nil)
	e.api(t, "PATCH", path, `{"models":["small","big"],"enabled":false}`, 200, nil)
	e.api(t, "DELETE", fmt.Sprintf("/providers/%d", pub), "", `ai_provider_in_use {"features":["chat"]}`, nil)

	for body, fields := range map[string]string{
		`{"primary":{},"allow_public":false}`:                                                                                                         `{"primary":"required"}`,
		`{"primary":` + m(in, "none") + `,"fallback":` + m(99, "big") + `,"allow_public":false}`:                                                      `{"fallback":"not_found","primary":"not_found"}`,
		`{"primary":` + m(in, "big") + `,"fallback":` + m(in, "big") + `,"allow_public":false}`:                                                       `{"fallback":"same_as_primary"}`,
		`{"primary":` + m(in, "big") + `,"selectable_models":[` + m(in, "small") + `,` + m(in, "small") + `],"allow_public":false}`:                   `{"selectable_models":"duplicate"}`,
		`{"primary":` + m(in, "big") + `,"selectable_models":[` + strings.Repeat(m(in, "small")+",", 10) + m(in, "small") + `],"allow_public":false}`: `{"selectable_models":"too_many"}`,
		`{"primary":` + m(in, "big") + `,"public_scope":"x","public_dept_ids":[77],"allow_public":false}`:                                             `{"public_dept_ids":"not_found","public_scope":"invalid"}`,
		`{"primary":` + m(in, "big") + `}`: `{"allow_public":"required"}`,
	} {
		e.api(t, "PUT", "/routes/chat", body, `invalid_request {"fields":`+fields+`}`, nil)
	}
	// 选了的部门后来被删除：不再列出，不妨碍改别的设置；没选过的照样拒绝。
	e.api(t, "PUT", "/routes/chat", body(`,"public_dept_ids":[3,4],"confirm_public":true`), 200, nil)
	e.exec(t, "UPDATE departments SET deleted_at = ? WHERE id = 4", t0)
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1) ON DUPLICATE KEY UPDATE seq = seq + 1")
	if e.api(t, "GET", "/routes", "", 200, &list); len(list.Items[0].PublicDepts) != 1 || list.Items[0].PublicDepts[0].ID != 3 {
		t.Errorf("部门删除以后 = %+v", list.Items[0].PublicDepts)
	}
	e.api(t, "PUT", "/routes/chat", `{"primary":`+m(in, "small")+`,"allow_public":false,"public_dept_ids":[3,4]}`, 200, &r)
	if r.Primary.Model != "small" || len(r.PublicDepts) != 1 {
		t.Errorf("只换首选 = %+v", r)
	}
	// 首选临时换成用户可选的，再换回来，勾选的还在。
	for _, primary := range []string{"big", "small", "big"} {
		e.api(t, "PUT", "/routes/writing", `{"primary":`+m(in, primary)+`,"selectable_models":[`+m(in, "small")+`],"allow_public":false}`, 200, nil)
		if e.api(t, "GET", "/routes", "", 200, &list); len(list.Items[2].SelectableModels) != 1 || list.Items[2].SelectableModels[0].Model != "small" {
			t.Errorf("首选是 %s 时可选的 = %+v", primary, list.Items[2].SelectableModels)
		}
	}
	e.api(t, "PUT", "/routes/chat", `{"primary":`+m(in, "small")+`,"allow_public":false,"public_dept_ids":[3,4]}`, `invalid_request {"fields":{"public_dept_ids":"not_found"}}`, nil)
	e.api(t, "PUT", "/routes/embedding", `{"allow_public":false}`, `invalid_request {"fields":{"feature":"invalid"}}`, nil)
}
