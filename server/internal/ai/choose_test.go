package ai

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// setPublic 直接改库里的公网总开关。
func (e *env) setPublic(t *testing.T, on bool) {
	t.Helper()
	e.exec(t, "REPLACE INTO settings (name, value, updated_by, updated_at) VALUES ('ai_public', ?, 9, ?)", fmt.Sprintf(`{"enabled":%t,"approval_no":"保密〔2027〕1 号"}`, on), t0)
}

func (e *env) setRoute(t *testing.T, feature, primary, fallback, more string, selectable ...string) {
	t.Helper()
	m := func(id string) string {
		r := parseRef(id)
		return fmt.Sprintf(`{"provider_id":%d,"model":%q}`, r.provider, r.model)
	}
	body := `{"primary":` + m(primary)
	if fallback != "" {
		body += `,"fallback":` + m(fallback)
	}
	for i, s := range selectable {
		selectable[i] = m(s)
	}
	e.api(t, "PUT", "/routes/"+feature, body+`,"selectable_models":[`+strings.Join(selectable, ",")+`],"allow_public":true,"confirm_public":true`+more+`}`, 200, nil)
}

// 选出来的候选写成“模型名”，没用上第一个的加“*”；一个也没有时是错误码和原因。
func (e *env) pick(t *testing.T, uid int64, feature, modelID string) string {
	t.Helper()
	c, err := e.svc.catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.candidates(uid, feature, modelID, false)
	var x *Error
	if errors.As(err, &x) {
		return fmt.Sprintf("%s %v", x.Body.Code, x.Body.Details["reason"])
	}
	var out []string
	for _, v := range list {
		out = append(out, v.model+map[bool]string{true: "*"}[v.used().Fallback])
	}
	return strings.Join(out, " ")
}

func (e *env) options(t *testing.T, uid int64, feature string) string {
	t.Helper()
	var v protocol.AIModelsResponse
	e.call(t, uid, "GET", "/api/v1/ai/models?feature="+feature, "", 200, &v)
	var out []string
	for i, o := range v.Items[0].Models {
		if o.Default != (i == 0) {
			t.Errorf("默认模型不在第一个：%+v", v.Items[0].Models)
		}
		out = append(out, o.Name+map[bool]string{true: "!"}[!o.Available])
	}
	return strings.Join(out, " ")
}

func TestCandidates(t *testing.T) {
	e := newEnv(t)
	check := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %q，应为 %q", what, got, want)
		}
	}
	check("没有配置", e.pick(t, li, "chat", ""), "ai_unavailable not_configured")
	in, pub, spare := e.provider(t, "Platform", "intranet", "big", "small"), e.provider(t, "Vendor", "public", "chat"), e.provider(t, "Spare", "intranet", "old")
	id := func(p int64, m string) string { return ref{p, m}.id() }
	e.setRoute(t, "chat", id(in, "big"), id(spare, "old"), `,"public_dept_ids":[3]`, id(pub, "chat"), id(in, "big"), id(in, "small")) // 可选里有首选的，只列一次
	e.setRoute(t, "kb", id(pub, "chat"), "", `,"public_dept_ids":[3]`)
	e.setRoute(t, "summary", id(pub, "chat"), id(in, "small"), `,"public_scope":"all"`)

	check("首选和备选", e.pick(t, li, "chat", ""), "big old*")
	check("所选在最前", e.pick(t, li, "chat", id(in, "small")), "small big* old*")
	check("选的就是首选", e.pick(t, li, "chat", id(in, "big")), "big old*")
	check("公网没有开启时选公网模型", e.pick(t, li, "chat", id(pub, "chat")), "ai_model_not_allowed <nil>")
	check("公网没有开启", e.pick(t, li, "kb", ""), "ai_unavailable not_allowed")
	check("公网没有开启时用内网备选", e.pick(t, li, "summary", ""), "small*")
	check("可选的", e.options(t, li, "chat"), "big small")
	check("首选用不了时备选是默认", e.options(t, li, "summary"), "small")

	e.setPublic(t, true)
	check("公网开启，在下级部门的人", e.pick(t, li, "kb", ""), "chat")
	check("公网开启，不在范围内的人", e.pick(t, wang, "kb", ""), "ai_unavailable not_allowed")
	check("公网开启，全员", e.pick(t, wang, "summary", ""), "chat small*")
	check("在范围内的人可选的", e.options(t, li, "chat"), "big chat small")
	check("不在范围内的人可选的", e.options(t, wang, "chat"), "big small")
	check("用不了时没有可选的", e.options(t, wang, "kb"), "")

	// 连续失败 3 次暂时不用，60 秒后再试；再失败一次又不用，成功一次就恢复。
	bad := faulty("返回 500")
	e.svc.pool.report(in, bad)
	e.svc.pool.report(in, bad)
	e.svc.pool.report(in, &callError{reason: "返回 400"}) // 不算提供方的失败
	check("失败两次", e.pick(t, li, "chat", ""), "big old*")
	e.svc.pool.report(in, bad)
	check("失败三次", e.pick(t, li, "chat", id(in, "small")), "old*")
	check("暂时不用的照样列出", e.options(t, li, "chat"), "big! chat small!")
	var list protocol.AIProviderListResponse
	e.api(t, "GET", "/providers", "", 200, &list)
	if p := list.Items[0]; p.Status != "down" || p.LastError != "返回 500" || p.LastErrorAt == nil || !p.LastErrorAt.Equal(t0) || list.Items[1].LastErrorAt != nil {
		t.Errorf("提供方 = %+v", p)
	}
	e.now = t0.Add(downFor)
	check("60 秒后再试", e.pick(t, li, "chat", ""), "big old*")
	e.svc.pool.report(in, bad)
	check("再失败一次", e.pick(t, li, "chat", ""), "old*")
	e.svc.pool.report(in, nil)
	check("成功一次", e.pick(t, li, "chat", ""), "big old*")

	for _, p := range []int64{in, spare} {
		e.api(t, "PATCH", fmt.Sprintf("/providers/%d", p), `{"enabled":false}`, 200, nil)
	}
	check("都停用了", e.pick(t, li, "chat", ""), "ai_unavailable provider_down")
	e.call(t, li, "GET", "/api/v1/ai/models?feature=x", "", `invalid_request {"fields":{"feature":"invalid"}}`, nil)
}

func TestStatus(t *testing.T) {
	e := newEnv(t)
	status := func() (v protocol.AIStatusResponse) {
		t.Helper()
		e.call(t, li, "GET", "/api/v1/ai/status", "", 200, &v)
		return v
	}
	v := status()
	if v.Available || v.Reason != "not_configured" || v.Msg == "" || v.AppID != protocol.AppIDAIAssistant || v.KBSpaceCount != 4 || v.ContextRounds != 20 || len(v.Features) != 4 || v.Features[3].Feature != "kb" ||
		v.Quota.DailyLimit != 200000 || !v.Quota.ResetsAt.Equal(time.Date(2027, 1, 11, 16, 0, 0, 0, time.UTC)) {
		t.Errorf("没有配置 = %+v", v)
	}
	in, pub := e.provider(t, "Platform", "intranet", "big"), e.provider(t, "Vendor", "public", "chat")
	e.setPublic(t, true)
	e.setRoute(t, "writing", ref{in, "big"}.id(), "", `,"public_dept_ids":[3]`, ref{pub, "chat"}.id())
	v = status()
	if w := v.Features[2]; !v.Available || v.Reason != "" || !w.Available || *w.Model != (protocol.AIModelUsed{Name: "big", Provider: "Platform"}) || !w.MayUsePublic || w.Msg != "" || v.Features[0].Available || v.Features[0].Reason != "not_configured" {
		t.Errorf("只配了写作 = %+v", v)
	}
	e.svc.record(t.Context(), usage{uid: li, feature: "chat", model: ref{in, "big"}, tokens: tokens{199999, 1}, status: usageOK})
	e.kv.m = map[string]int64{}
	v = status()
	if w := v.Features[2]; v.Available || v.Reason != "quota_exceeded" || v.Msg != w.Msg || v.Features[0].Reason != "not_configured" || v.Quota.UsedPct != 100 || w.Reason != "quota_exceeded" || w.Model != nil || !strings.Contains(w.Msg, "额度已用完") {
		t.Errorf("额度用完 = %+v", v)
	}
	if got := e.usage(t); !slices.Equal(got, []string{fmt.Sprintf("21 chat %d:big 199999+1 ok", in)}) { // 只是看状态，不算触达上限
		t.Errorf("调用记录 = %q", got)
	}
}
