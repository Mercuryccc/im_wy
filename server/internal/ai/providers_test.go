package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const secretKey = "sk-0123456789abcdef3f9a"

// provider 登记一个启用的提供方，返回它的 ID。
func (e *env) provider(t *testing.T, name, kind string, models ...string) int64 {
	t.Helper()
	var p protocol.AIProvider
	e.api(t, "POST", "/providers", fmt.Sprintf(`{"name":%q,"kind":%q,"base_url":"https://%s.example.local/v1","api_key":%q,"models":["%s"],"max_concurrency":2,"enabled":true}`,
		name, kind, strings.ToLower(name), secretKey, strings.Join(models, `","`)), 201, &p)
	return p.ID
}

func TestProviders(t *testing.T) {
	e := newEnv(t)
	var p, q protocol.AIProvider
	e.api(t, "POST", "/providers", `{"name":" 单位大模型平台 ","kind":"intranet","base_url":" http://llm.example.local:8000/v1 ","api_key":" `+secretKey+` ","models":[" qwen2.5:72b ","qwen2.5-7b"],"max_concurrency":8}`, 201, &p)
	if p.ID == 0 || p.Name != "单位大模型平台" || p.BaseURL != "http://llm.example.local:8000/v1" || p.TimeoutS != 30 || p.Enabled || p.Status != "disabled" || !p.APIKeySet || p.APIKeyMasked != "••••3f9a" ||
		!slices.Equal(p.Models, []string{"qwen2.5:72b", "qwen2.5-7b"}) || !p.UpdatedAt.Equal(t0) || *p.UpdatedBy != (protocol.UserRef{ID: boss, DisplayName: "周敏"}) {
		t.Errorf("添加的提供方 = %+v", p)
	}
	e.api(t, "POST", "/providers", `{"name":"DeepSeek","kind":"public","base_url":"https://api.example.com/v1","api_key":"short-key","models":["deepseek-chat"],"max_concurrency":256,"timeout_s":120,"enabled":true}`, 201, &q)
	if q.Status != "public_off" || q.APIKeyMasked != "••••" { // 公网总开关没有开；太短的密钥不显示末 4 位
		t.Errorf("公网提供方 = %+v", q)
	}
	var stored []byte
	if err := e.conn.QueryRow("SELECT api_key_enc FROM ai_providers WHERE id = ?", p.ID).Scan(&stored); err != nil || strings.Contains(string(stored), "0123456789") {
		t.Fatalf("库里的密钥 = %q %v", stored, err)
	}
	if key, err := e.svc.Sealer.Open(keyAD(p.ID), stored); err != nil || string(key) != secretKey {
		t.Errorf("解开的密钥 = %q %v", key, err)
	}

	if got := e.logs(); len(got) != 2 || !strings.HasPrefix(got[0], fmt.Sprintf("ai.provider.create ai_provider:%d ", p.ID)) || strings.Contains(strings.Join(got, ""), "0123456789") || strings.Contains(strings.Join(got, ""), "short-key") {
		t.Errorf("操作日志 = %q", got)
	}

	// 只改出现的字段；不带密钥表示不换，空字符串表示清除。
	e.now = t0.Add(time.Minute)
	path := fmt.Sprintf("/providers/%d", p.ID)
	e.api(t, "PATCH", path, `{"enabled":true,"timeout_s":60}`, 200, &p)
	if !p.Enabled || p.TimeoutS != 60 || p.MaxConcurrency != 8 || p.Status != "ok" || !p.APIKeySet || !p.UpdatedAt.Equal(e.now) {
		t.Errorf("修改后 = %+v", p)
	}
	e.api(t, "PATCH", path, `{"enabled":true,"name":"单位大模型平台"}`, 200, nil) // 没有变化
	e.api(t, "PATCH", path, `{"api_key":"sk-another-key-77aa"}`, 200, &p)
	if p.APIKeyMasked != "••••77aa" {
		t.Errorf("换密钥后 = %+v", p)
	}
	e.api(t, "PATCH", path, `{"api_key":""}`, 200, nil)
	var list protocol.AIProviderListResponse
	e.api(t, "GET", "/providers", "", 200, &list)
	if len(list.Items) != 2 || list.Items[0].APIKeySet || list.Items[0].APIKeyMasked != "" || list.Items[1].ID != q.ID {
		t.Errorf("列表 = %+v", list.Items)
	}
	at := fmt.Sprintf("ai.provider.update ai_provider:%d ", p.ID)
	if got, want := e.logs(), []string{at + `{"changes":{"enabled":[false,true],"timeout_s":[30,60]}}`, at + `{"changes":{"api_key":"已更换"}}`, at + `{"changes":{"api_key":"已清除"}}`}; !slices.Equal(got, want) {
		t.Errorf("操作日志 = %q", got)
	}

	e.api(t, "DELETE", path, "", 204, nil)
	e.api(t, "DELETE", path, "", "not_found null", nil)
	e.api(t, "PATCH", "/providers/x", `{}`, "not_found null", nil)
	if got := e.logs(); len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf("ai.provider.delete ai_provider:%d ", p.ID)) {
		t.Errorf("操作日志 = %q", got)
	}
	w := httptest.NewRecorder()
	if e.h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/ai/providers", nil)); w.Code != 403 {
		t.Errorf("不是系统管理员 = %d", w.Code)
	}
}

func TestProviderCheck(t *testing.T) {
	e := newEnv(t)
	id := e.provider(t, "Platform", "intranet", "m1")
	const good = `"name":"n","kind":"public","base_url":"https://a.example.com/v1","models":["m"],"max_concurrency":1`
	for body, fields := range map[string]string{
		`{}`: `{"base_url":"required","kind":"invalid","max_concurrency":"out_of_range","models":"required","name":"required"}`,
		`{"name":"` + strings.Repeat("长", 33) + `","kind":"public","base_url":"http://a.example.com","models":["m","m "],"max_concurrency":257,"timeout_s":4}`: `{"base_url":"https_required","max_concurrency":"out_of_range","models":"duplicate","name":"too_long","timeout_s":"out_of_range"}`,
		`{` + good + `,"base_url":"https://user:pw@a.example.com"}`:                            `{"base_url":"invalid"}`,
		`{` + good + `,"base_url":"https://a.example.com/v1?key=1"}`:                           `{"base_url":"invalid"}`,
		`{` + good + `,"base_url":"ftp://a.example.com"}`:                                      `{"base_url":"invalid"}`,
		`{` + good + `,"models":["a\nb"]}`:                                                     `{"models":"invalid"}`,
		`{` + good + `,"api_key":"sk\r\nX-Evil: 1"}`:                                           `{"api_key":"invalid"}`,
		`{` + good + `,"use_proxy":true}`:                                                      `{"use_proxy":"proxy_not_set"}`,
		`{` + good + `,"kind":"intranet","use_proxy":true}`:                                    `{"use_proxy":"intranet"}`,
		`{` + good + `,"kind":"intranet","base_url":"http://8.8.8.8/v1"}`:                      `{"base_url":"public_address"}`,
		`{` + good + `,"kind":"intranet","base_url":"https://[2001:4860:4860::8888]:8443/v1"}`: `{"base_url":"public_address"}`,
		`{"name":`: `{"body":"invalid_json"}`,
	} {
		e.api(t, "POST", "/providers", body, `invalid_request {"fields":`+fields+`}`, nil)
	}
	e.api(t, "POST", "/providers", `{`+good+`,"name":"PLATFORM"}`, "conflict null", nil) // 不分大小写
	e.api(t, "PATCH", fmt.Sprintf("/providers/%d", id), `{"models":[]}`, `invalid_request {"fields":{"models":"required"}}`, nil)
	other := e.provider(t, "Other", "intranet", "m1")
	e.api(t, "PATCH", fmt.Sprintf("/providers/%d", other), `{"name":"platform"}`, "conflict null", nil)
}

func TestTestProvider(t *testing.T) {
	e := newEnv(t)
	m := newModel(t, starts("你好"), status4(401, `{"error":{"message":"bad key `+secretKey+`","code":"invalid_api_key"}}`))
	id := e.provider(t, "Platform", "intranet", "big", "small")
	path := fmt.Sprintf("/providers/%d", id)
	e.api(t, "PATCH", path, fmt.Sprintf(`{"base_url":%q,"api_key":%q,"enabled":false}`, m.URL+"/v1", secretKey), 200, nil)
	e.audits = nil
	var v protocol.AIProviderTestResponse
	e.api(t, "POST", path+"/test", "", 200, &v)
	if r := <-m.got; !v.OK || v.Model != "big" || v.Err != nil || r.Model != "big" || r.Auth != "Bearer "+secretKey || len(r.Messages) != 1 {
		t.Errorf("成功 = %+v，请求 = %+v", v, r)
	}
	v = protocol.AIProviderTestResponse{}
	e.api(t, "POST", path+"/test", "", 200, &v)
	if v.OK || v.Err == nil || v.Err.Code != "unavailable" || v.Err.Msg != "返回 401（invalid_api_key）" {
		t.Errorf("失败 = %+v %+v", v, v.Err)
	}
	if got, want := e.usage(t), []string{fmt.Sprintf("9 test %d:big 2+2 ok", id), fmt.Sprintf("9 test %d:big 0+0 error", id)}; !slices.Equal(got, want) {
		t.Errorf("调用记录 = %q", got)
	}
	if got := e.logs(); len(got) != 2 || !strings.HasPrefix(got[0], fmt.Sprintf(`ai.provider.test ai_provider:%d {"latency_ms":`, id)) ||
		got[1] != fmt.Sprintf(`ai.provider.test ai_provider:%d {"error":"返回 401（invalid_api_key）","model":"big","ok":false}`, id) {
		t.Errorf("操作日志 = %q", got)
	}
	// 连续失败标为 down 以后换了密钥：响应里已经是从头计的状态。
	for range 2 {
		e.api(t, "POST", path+"/test", "", 200, nil)
	}
	e.api(t, "PATCH", path, `{"enabled":true}`, 200, nil)
	for range 3 {
		e.api(t, "POST", path+"/test", "", 200, nil)
	}
	var p protocol.AIProvider
	if e.api(t, "PATCH", path, `{"name":"platform"}`, 200, &p); p.Status != "ok" || p.LastError != "" || p.LastErrorAt != nil {
		t.Errorf("修改后的状态 = %+v", p)
	}

	// 密钥解不开：说得出原因，照样有记录。
	e.usage(t)
	e.exec(t, "UPDATE ai_providers SET api_key_enc = X'00' WHERE id = ?", id)
	e.audits, v = nil, protocol.AIProviderTestResponse{}
	if e.api(t, "POST", path+"/test", "", 200, &v); v.OK || v.Err == nil || v.Err.Msg != "密钥解不开，请重新填写" || len(e.logs()) != 1 || len(e.usage(t)) != 1 {
		t.Errorf("密钥解不开 = %+v %+v", v, v.Err)
	}

	// 等不及关掉了页面：请求已经发出，照样有记录。
	slow := newModel(t, hang)
	e.at(t, id, slow, "")
	e.audits = nil
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-slow.got; cancel() }()
	if _, err := e.svc.TestProvider(ctx, Actor{UserID: boss}, id); !errors.Is(err, context.Canceled) {
		t.Errorf("测试中断 = %v", err)
	}
	if got, logs := e.usage(t), e.logs(); !slices.Equal(got, []string{fmt.Sprintf("9 test %d:big 0+0 stopped", id)}) || len(logs) != 1 || !strings.Contains(logs[0], `"error":"测试中断"`) {
		t.Errorf("测试中断，调用记录 = %q，操作日志 = %q", got, logs)
	}
	pub := e.provider(t, "Vendor", "public", "chat")
	e.api(t, "POST", fmt.Sprintf("/providers/%d/test", pub), "", "ai_public_disabled null", nil)
	e.api(t, "POST", "/providers/99/test", "", "not_found null", nil)
}

// 换了服务器要重新填密钥，免得原来的密钥发到别处；只改路径的沿用。
func TestProviderOrigin(t *testing.T) {
	e := newEnv(t)
	path := fmt.Sprintf("/providers/%d", e.provider(t, "Platform", "intranet", "m1")) // https://platform.example.local/v1
	for _, u := range []string{"https://platform.example.local/v2", "https://PLATFORM.example.local:443/v2/"} {
		e.api(t, "PATCH", path, fmt.Sprintf(`{"base_url":%q}`, u), 200, nil)
	}
	for _, u := range []string{"http://platform.example.local/v2", "https://other.example.local/v2", "https://platform.example.local:8443/v2"} {
		e.api(t, "PATCH", path, fmt.Sprintf(`{"base_url":%q}`, u), `invalid_request {"fields":{"api_key":"required"}}`, nil)
	}
	e.api(t, "PATCH", path, `{"base_url":"http://8.8.8.8/v1","api_key":"sk-new"}`, `invalid_request {"fields":{"base_url":"public_address"}}`, nil)
	e.api(t, "PATCH", path, `{"base_url":"https://other.example.local/v1","api_key":"sk-new"}`, 200, nil)
	e.api(t, "PATCH", path, `{"base_url":"http://10.1.2.3:8000/v1","api_key":""}`, 200, nil) // 新的地址不用密钥
	e.api(t, "PATCH", path, `{"base_url":"http://localhost:8000/v1"}`, 200, nil)             // 没有密钥，随便换
}
