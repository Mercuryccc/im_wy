package ai

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// used 写一条调用记录，输入 in、输出 1；at 是北京时间。
func (e *env) used(t *testing.T, at string, uid int64, feature string, provider int64, model string, in int64, status string) {
	t.Helper()
	when, err := time.ParseInLocation("01-02 15:04:05.000", at, zone)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO ai_usage (user_id, feature, provider_id, model, tokens_in, tokens_out, is_public, status, quota_hit, ttft_ms, latency_ms, created_at) VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, 0, 1, ?)",
		uid, feature, provider, model, in, model == "chat", strings.TrimSuffix(status, "+"), strings.HasSuffix(status, "+"), when.AddDate(2027, 0, 0).UTC())
}

func TestUsage(t *testing.T) {
	e := newEnv(t) // 现在是 1 月 11 日 9:20
	const out = int64(77)
	const gone = "已删除的提供方（99）"
	e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, source, status, created_at, updated_at) VALUES (?, 'IT0077', '赵一', '', 'manual', 'disabled', ?, ?)", out, t0, t0)
	pub, in := e.provider(t, "Vendor", "public", "chat"), e.provider(t, "Platform", "intranet", "big")
	e.used(t, "01-07 23:59:59.999", li, "chat", in, "big", 1000, "ok") // 不在范围里
	e.used(t, "01-08 00:00:00.000", li, "chat", in, "big", 10, "ok")
	e.used(t, "01-08 12:00:00.000", li, "kb", pub, "chat", 20, "error")
	e.used(t, "01-10 23:59:59.999", wang, "chat", in, "big", 30, "stopped")
	e.used(t, "01-11 09:20:00.000", out, "summary", 99, "old", 5, "ok") // 提供方已经删了
	e.used(t, "01-11 09:20:00.000", out, "summary", 99, "Old", 4, "ok") // 模型名分大小写
	e.used(t, "01-08 08:00:00.000", li, "test", in, "big", 500, "ok")
	e.used(t, "01-08 08:00:00.000", boss, "chat", 0, "", 0, "blocked")
	for _, at := range []string{"01-08 13:00:00.000", "01-08 23:59:59.000", "01-09 00:00:00.000"} { // 第一天记了两行
		e.used(t, at, li, "chat", 0, "", 0, "blocked+")
	}

	list := func(q string) (out []string) {
		t.Helper()
		var v protocol.AIUsageListResponse
		for next := ""; ; next = "&cursor=" + v.NextCursor {
			v = protocol.AIUsageListResponse{}
			e.api(t, "GET", "/usage?from=2027-01-08&to=2027-01-11&"+q+next, "", 200, &v)
			for _, r := range v.Items {
				raw, _ := json.Marshal([]any{r.User, r.Dept, r.Feature, r.Model})
				s := strings.NewReplacer("null,", "", `"",`, "", ",null]", "]", "null]", "]", `,""`, "").Replace(string(raw))
				out = append(out, fmt.Sprintf("%s %d次 %d+%d=%d %d人 公网%d 上限%d", s, r.Requests, r.TokensIn, r.TokensOut, r.Tokens, r.Users, r.PublicRequests, r.QuotaHits))
			}
			if out = append(out, "|"); v.NextCursor == "" {
				return out[:len(out)-1]
			}
			e.used(t, "01-11 09:20:01.000", boss, "chat", in, "big", 9000, "ok") // 翻页时有了新的请求
		}
	}
	model := func(id int64, name, provider, kind string) string {
		return fmt.Sprintf(`[{"provider_id":%d,"model":%q,"provider_name":%q,"provider_kind":%q,"model_id":"%d:%s"}]`, id, name, provider, kind, id, name)
	}
	for q, want := range map[string][]string{
		"group_by=user&limit=2": {`[{"id":21,"display_name":"李想"},{"id":32,"name":"开发组"}] 2次 30+2=32 0人 公网1 上限2`, `[{"id":35,"display_name":"王强"},{"id":4,"name":"综合办公室"}] 1次 30+1=31 0人 公网0 上限0`, "|",
			`[{"id":77,"display_name":"赵一"},{"id":0,"name":"未分配部门"}] 2次 9+2=11 0人 公网0 上限0`},
		"group_by=dept":    {`[{"id":32,"name":"开发组"}] 2次 30+2=32 1人 公网1 上限2`, `[{"id":4,"name":"综合办公室"}] 1次 30+1=31 1人 公网0 上限0`, `[{"id":0,"name":"未分配部门"}] 2次 9+2=11 1人 公网0 上限0`},
		"group_by=feature": {`["chat"] 2次 40+2=42 2人 公网0 上限0`, `["kb"] 1次 20+1=21 1人 公网1 上限0`, `["summary"] 2次 9+2=11 1人 公网0 上限0`},
		"group_by=model&limit=3": {model(in, "big", "Platform", "intranet") + " 2次 40+2=42 2人 公网0 上限0", model(pub, "chat", "Vendor", "public") + " 1次 20+1=21 1人 公网1 上限0",
			model(99, "old", gone, "intranet") + " 1次 5+1=6 1人 公网0 上限0", "|", model(99, "Old", gone, "intranet") + " 1次 4+1=5 1人 公网0 上限0"},
	} {
		if got := list(q); !slices.Equal(got, want) {
			t.Errorf("%s =\n%s\n应为\n%s", q, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}

	e.now = t0.Add(500 * time.Millisecond)
	var v protocol.AIUsageOverview
	e.api(t, "GET", "/usage/overview?from=2027-01-08&to=2027-01-31", "", 200, &v)
	want := protocol.AIUsageOverview{From: "2027-01-08", To: "2027-01-31", Tokens: 74, Requests: 5, UsersUsed: 3, UsersTotal: 3, PublicRequests: 1, QuotaHits: 2, DailyTokenLimit: 200000, TodayRequests: 2, AsOf: e.now}
	if v != want {
		t.Errorf("总数 = %+v", v)
	}
	var d protocol.AIUsageDailyResponse
	e.api(t, "GET", "/usage/daily?from=2027-01-07&to=2027-01-12", "", 200, &d)
	if got, want := fmt.Sprint(d.Items), "[{2027-01-07 1 1001} {2027-01-08 2 32} {2027-01-09 0 0} {2027-01-10 1 31} {2027-01-11 2 11} {2027-01-12 0 0}]"; got != want {
		t.Errorf("每天 = %s", got)
	}
}

func TestUsageErrors(t *testing.T) {
	e := newEnv(t)
	for q, want := range map[string]string{
		"usage":          `{"fields":{"from":"required","group_by":"invalid","to":"required"}}`,
		"usage/overview": `{"fields":{"from":"required","to":"required"}}`,
		"usage/daily?from=2027-1-1&to=2027-02-30":                                 `{"fields":{"from":"invalid","to":"invalid"}}`,
		"usage/daily?from=2027-01-02&to=2027-01-01":                               `{"fields":{"to":"before_from"}}`,
		"usage/export?from=2026-01-01&to=2027-01-03&group_by=day":                 `{"fields":{"group_by":"invalid","to":"out_of_range"}}`,
		"usage?from=2026-01-01&to=2027-01-02&group_by=user&limit=201&cursor=eyJ9": `{"fields":{"cursor":"invalid","limit":"out_of_range"}}`,
		"usage?from=2026-01-01&to=2027-01-02&group_by=user&limit=x":               `{"fields":{"limit":"invalid"}}`,
	} {
		e.api(t, "GET", "/"+q, "", "invalid_request "+want, nil)
	}
	for _, path := range []string{"usage?from=2026-01-01&to=2027-01-02&group_by=user", "usage/overview?from=2026-01-01&to=2027-01-02", "usage/daily?from=2026-01-01&to=2027-01-02", "usage/export?from=2026-01-01&to=2027-01-02&group_by=user"} {
		e.api(t, "GET", "/"+path, "", 200, nil)
		e.call(t, li, "GET", "/api/v1/admin/ai/"+path, "", 403, nil)
	}
}

func TestUsageExport(t *testing.T) {
	e := newEnv(t)
	snap, err := e.svc.Org.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{32: "信息技术部/开发组", 3: "信息技术部", 1: "本单位", 0: "未分配部门"} {
		if got := deptPath(snap, deptRef(snap, id)); got != want {
			t.Errorf("部门 %d = %q，应为 %q", id, got, want)
		}
	}
	pub := e.provider(t, "Vendor", "public", "chat")
	e.used(t, "01-08 12:00:00.000", li, "kb", pub, "chat", 20, "ok")
	e.used(t, "01-08 12:00:00.000", li, "kb", 0, "", 0, "blocked+")
	e.logs()
	for by, want := range map[string]string{
		"user":    "人员 [姓名 工号 部门 请求次数 输入 token 输出 token token 合计 发往公网的请求 触达上限人次] [李想 IT0021 信息技术部/开发组 1 20 1 21 1 1]",
		"dept":    "部门 [部门 请求次数 输入 token 输出 token token 合计 发往公网的请求 使用人数 触达上限人次] [信息技术部/开发组 1 20 1 21 1 1 1]",
		"feature": "能力 [能力 请求次数 输入 token 输出 token token 合计 发往公网的请求 使用人数] [知识库问答 1 20 1 21 1 1]",
		"model":   "模型 [提供方 类型 模型 请求次数 输入 token 输出 token token 合计 发往公网的请求 使用人数] [Vendor 公网 chat 1 20 1 21 1 1]",
	} {
		r := httptest.NewRequest("GET", "/api/v1/admin/ai/usage/export?from=2027-01-01&to=2027-01-31&group_by="+by, nil)
		r.Header.Set("X-Test-User", strconv.FormatInt(boss, 10))
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		b, err := xlsx.Open(w.Body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		rows, err := b.Rows("AI 用量", 10)
		if err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
		name, _, _ := strings.Cut(want, " ")
		if got := fmt.Sprint(name, " ", rows[0].Cells, " ", rows[1].Cells); got != want {
			t.Errorf("%s = %s", by, got)
		}
		if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, "-2027-01-01-2027-01-31.xlsx") || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("响应头 = %v", w.Header())
		}
		if got := e.logs(); !slices.Equal(got, []string{`ai.usage.export  {"from":"2027-01-01","group_by":"` + by + `","to":"2027-01-31"}`}) {
			t.Errorf("操作日志 = %q", got)
		}
	}
}
