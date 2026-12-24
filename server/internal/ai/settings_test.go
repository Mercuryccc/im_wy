package ai

import (
	"testing"

	"im/server/internal/protocol"
)

func TestSettings(t *testing.T) {
	e := newEnv(t)
	var v protocol.AISettings
	e.api(t, "GET", "/settings", "", 200, &v)
	if v.DailyTokenLimit != 200000 || v.OnOverload != "queue" || v.ContextRounds != 20 || v.ProxyURL != "" || v.Public.Enabled || v.Public.ChangedAt != nil || len(v.RedactionRules) != 5 || v.UpdatedAt != nil {
		t.Errorf("默认设置 = %+v", v)
	}
	e.api(t, "PUT", "/settings", `{"daily_token_limit":50000,"on_overload":"fallback","context_rounds":10,"proxy_url":" http://proxy.example.local:3128 "}`, 200, &v)
	if v.DailyTokenLimit != 50000 || v.ProxyURL != "http://proxy.example.local:3128" || v.UpdatedBy == nil || v.UpdatedBy.ID != boss {
		t.Errorf("改后的设置 = %+v", v)
	}
	var p protocol.AIProvider
	e.api(t, "POST", "/providers", `{"name":"Vendor","kind":"public","base_url":"https://api.example.com","models":["m"],"max_concurrency":1,"use_proxy":true}`, 201, &p)
	e.api(t, "PUT", "/settings", `{"daily_token_limit":50000,"on_overload":"fallback","context_rounds":10,"proxy_url":""}`, 200, nil)
	var list protocol.AIProviderListResponse
	if e.api(t, "GET", "/providers", "", 200, &list); !p.UseProxy || list.Items[0].UseProxy {
		t.Error("清空出网代理后，经代理的提供方要改为直连")
	}
	e.api(t, "PUT", "/settings", `{"daily_token_limit":50000,"on_overload":"fallback","context_rounds":10,"proxy_url":""}`, 200, nil)
	got := e.logs()
	if len(got) != 3 || got[2] != `ai.settings.update settings:ai {"changes":{"proxy_url":["http://proxy.example.local:3128",""]}}` {
		t.Errorf("操作日志 = %q", got)
	}
	for body, fields := range map[string]string{ //nolint:gosec // 测试数据，daily_token_limit 不是凭据
		`{"proxy_url":""}`: `{"context_rounds":"invalid","daily_token_limit":"out_of_range","on_overload":"invalid"}`,
		`{"daily_token_limit":1,"on_overload":"queue","context_rounds":20,"proxy_url":"http://user:pw@proxy.example.local"}`: `{"proxy_url":"invalid"}`,
		`{"daily_token_limit":1,"on_overload":"queue","context_rounds":20,"proxy_url":"socks5://proxy.example.local"}`:       `{"proxy_url":"invalid"}`,
		`{"daily_token_limit":1,"on_overload":"queue","context_rounds":20}`:                                                  `{"proxy_url":"required"}`,
	} {
		e.api(t, "PUT", "/settings", body, `invalid_request {"fields":`+fields+`}`, nil)
	}
}
