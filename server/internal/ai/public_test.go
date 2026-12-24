package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// vendor 登记一个公网提供方，再直接在库里把地址改到 m：接口只收 https 的地址。
func (e *env) vendor(t *testing.T, m *fakeModel) int64 {
	t.Helper()
	id := e.provider(t, "Vendor", "public", "chat")
	e.exec(t, "UPDATE ai_providers SET base_url = ? WHERE id = ?", m.URL, id)
	return id
}

func (e *env) words(t *testing.T, custom string) {
	t.Helper()
	e.api(t, "PUT", "/sensitive-words", `{"custom":[`+custom+`]}`, 200, nil)
}

func TestSensitiveWords(t *testing.T) {
	e := newEnv(t)
	show := func(method, body string) string {
		t.Helper()
		var v protocol.AISensitiveWords
		e.api(t, method, "/sensitive-words", body, 200, &v)
		by := ""
		if v.UpdatedAt != nil && v.UpdatedBy != nil {
			by = fmt.Sprint(v.UpdatedBy.ID)
		}
		if v.Builtin == nil || v.Custom == nil {
			t.Error("没有词时要是空数组")
		}
		return strings.Join(v.Custom, ",") + " " + by
	}
	if got := show("GET", ""); got != " " {
		t.Errorf("默认 = %q", got)
	}
	if got := show("PUT", `{"custom":[" 代号 ","代号","Project-X"]}`); got != fmt.Sprintf("代号,Project-X %d", boss) {
		t.Errorf("改后 = %q", got)
	}
	show("PUT", `{"custom":["Project-X","代号"]}`) // 只是换了顺序，不记日志
	show("PUT", `{"custom":["Project-X","新词"]}`)
	if got := show("GET", ""); got != fmt.Sprintf("Project-X,新词 %d", boss) {
		t.Errorf("再取 = %q", got)
	}
	want := []string{`ai.sensitive_words.update settings:ai_words {"added":["代号","Project-X"],"removed":[]}`, `ai.sensitive_words.update settings:ai_words {"added":["新词"],"removed":["代号"]}`}
	if got := e.logs(); !slices.Equal(got, want) {
		t.Errorf("操作日志 = %q", got)
	}
	for body, reason := range map[string]string{
		`{}`:                "required",
		`{"custom":["  "]}`: "empty",
		`{"custom":["` + strings.Repeat("长", 33) + `"]}`:           "too_long",
		`{"custom":[` + strings.Repeat(`"词",`, wordsMax) + `"词"]}`: "too_many",
	} {
		e.api(t, "PUT", "/sensitive-words", body, `invalid_request {"fields":{"custom":"`+reason+`"}}`, nil)
	}
}

// 命中敏感词的内容不发往公网：有内网模型就改用它，没有就拒绝。
func TestSensitive(t *testing.T) {
	e := newEnv(t)
	outside, inside := newModel(t, says("外")), newModel(t, says("内"))
	pub, in := e.vendor(t, outside), e.provider(t, "Platform", "intranet", "big")
	e.at(t, in, inside, `,"max_concurrency":1`)
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), ref{in, "big"}.id(), `,"public_scope":"all"`)
	e.setRoute(t, "kb", ref{pub, "chat"}.id(), "", `,"public_scope":"all"`)
	e.setRoute(t, "writing", ref{in, "big"}.id(), ref{pub, "chat"}.id(), `,"public_scope":"all"`)
	e.setPublic(t, true)
	e.words(t, `"代号","Project-X"`)

	run := func(feature, text string, later bool) string {
		t.Helper()
		var out []string
		call := Call{UserID: li, Feature: feature, Messages: []Message{{"system", "说明里的代号不算"}, {"user", text}}}
		if later {
			msgs := call.Messages
			call.Messages, call.Prompt = nil, func(context.Context, bool) ([]Message, error) { return msgs, nil }
		}
		err := e.svc.Run(t.Context(), call, Sink{Text: func(s string) { out = append(out, s) }, Queued: func(int) { out = append(out, "排队") }, Start: func(m protocol.AIModelUsed) {
			out = append(out, m.Name+map[bool]string{true: "*"}[m.Fallback]+map[bool]string{true: "!"}[m.SensitiveRerouted])
		}})
		var x *Error
		if errors.As(err, &x) {
			out = append(out, x.Body.Code)
		} else if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s 外%d内%d", strings.Join(out, " "), len(outside.got), len(inside.got))
	}
	for _, c := range []struct {
		feature, text string
		later         bool
		want          string
	}{
		{"chat", "平常的内容", false, "chat 外 外1内0"},
		{"chat", "问一下代号的事", false, "big*! 内 外1内1"},
		{"chat", "ｐｒｏｊｅｃｔ－ｘ", false, "big*! 内 外1内2"},
		{"chat", "代号", true, "big*! 内 外1内3"}, // 轮到才拼好的
		{"chat", "平常的内容", true, "chat 外 外2内3"},
		{"kb", "代号", false, "ai_sensitive_blocked 外2内3"},
		{"kb", "代号", true, "ai_sensitive_blocked 外2内3"},
		{"writing", "代号", false, "big 内 外2内4"}, // 首选就是内网的，不算改用
	} {
		if got := run(c.feature, c.text, c.later); got != c.want {
			t.Errorf("%s %s %v = %q，应为 %q", c.feature, c.text, c.later, got, c.want)
		}
	}
	e.usage(t)

	// 发起以前就看用户写的内容。
	var x *Error
	if err := e.svc.Check(t.Context(), li, "kb", "", "PROJECT-X 的进度"); !errors.As(err, &x) || x.Body.Code != protocol.CodeAISensitiveBlocked || x.Status != 400 {
		t.Errorf("发起以前 = %v", err)
	}
	if got := e.usage(t); !slices.Equal(got, []string{"21 kb 0: 0+0 blocked"}) {
		t.Errorf("调用记录 = %q", got)
	}
	if err := errors.Join(e.svc.Check(t.Context(), li, "chat", "", "代号"), e.svc.Check(t.Context(), li, "kb", "", "平常的")); err != nil {
		t.Errorf("能发起的 = %v", err)
	}
	e.setPublic(t, false)
	if got := run("chat", "代号", false); got != "big* 内 外2内5" { // 公网关着，和敏感词没有关系
		t.Errorf("公网关着 = %q", got)
	}
}

// publicLogs 取出并清空公网留存，每条写成“人 能力 结果 输入+输出：请求 → 回答”。
func (e *env) publicLogs(t *testing.T) []string {
	t.Helper()
	rows, err := e.conn.Query(`SELECT u.user_id, u.feature, u.status, u.tokens_in, u.tokens_out, u.is_public, l.request, l.response
		FROM ai_public_logs l JOIN ai_usage u ON u.id = l.usage_id ORDER BY l.usage_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var uid, in, tokensOut int64
		var feature, status, answer string
		var public bool
		var raw []byte
		if err := rows.Scan(&uid, &feature, &status, &in, &tokensOut, &public, &raw, &answer); err != nil {
			t.Fatal(err)
		}
		var req modelRequest
		if err := json.Unmarshal(raw, &req); err != nil || !public || req.Model == "" {
			t.Errorf("留存的请求 = %s，%v", raw, err)
		}
		s := fmt.Sprintf("%d %s %s %d+%d：", uid, feature, status, in, tokensOut)
		for _, m := range req.Messages {
			s += strings.TrimSuffix(m.Content, maskNote) + "|"
		}
		out = append(out, s+" → "+answer)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "DELETE FROM ai_public_logs")
	return out
}

// 发往公网的是脱敏以后的，留存的和发出的一样；用户看到的换回了原来的内容。内网模型收到原文，不留存。
func TestPublicRequest(t *testing.T) {
	e := newEnv(t)
	outside := newModel(t, says("请打[手", "机号", "1]，", "抄送[邮箱1]"), starts("半句[手机号1]"), status4(500, ""), hang)
	inside := newModel(t, says("内"))
	pub, in := e.vendor(t, outside), e.provider(t, "Platform", "intranet", "big")
	e.at(t, in, inside, "")
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), ref{in, "big"}.id(), `,"public_scope":"all"`)
	e.setPublic(t, true)
	const phone = "13812345678"
	ask := []Message{{"system", "说明"}, {"user", "打 " + phone + "，写信到 a@example.com"}, {"assistant", "好"}, {"user", "再打 " + phone}}
	run := func(ctx context.Context) string {
		var out []string
		err := e.svc.Run(ctx, Call{UserID: li, Feature: "chat", Messages: ask}, Sink{Start: func(m protocol.AIModelUsed) { out = append(out, m.Name) }, Text: func(s string) {
			out = append(out, s)
			if strings.Contains(s, "半句") {
				ctx.Value(stopKey{}).(context.CancelFunc)()
			}
		}})
		return fmt.Sprintf("%s %v", strings.Join(out, " "), err)
	}
	const masked = "说明|打 [手机号1]，写信到 [邮箱1]|好|再打 [手机号1]|"

	if got := run(t.Context()); got != "chat 请打 "+phone+"， 抄送a@example.com <nil>" {
		t.Errorf("看到的 = %q", got)
	}
	r := <-outside.got
	if got := r.Messages[0].Content + r.Messages[1].Content + r.Messages[3].Content; got != "说明"+maskNote+"打 [手机号1]，写信到 [邮箱1]再打 [手机号1]" {
		t.Errorf("发出的 = %q", got)
	}
	if got := e.publicLogs(t); !slices.Equal(got, []string{"21 chat ok 30+12：" + masked + " → 请打[手机号1]，抄送[邮箱1]"}) {
		t.Errorf("留存 = %q", got)
	}
	if got := e.usage(t); !slices.Equal(got, []string{fmt.Sprintf("21 chat %d:chat 30+12 ok", pub)}) { // 只有一行
		t.Errorf("调用记录 = %q", got)
	}

	// 用户停止的留到停止为止；没有接上的改用内网模型，内网的不脱敏也不留存。
	ctx, stop := context.WithCancel(t.Context())
	if got := run(context.WithValue(ctx, stopKey{}, stop)); got != "chat 半句"+phone+" context canceled" {
		t.Errorf("停止 = %q", got)
	}
	<-outside.got
	if got := run(t.Context()); got != "chat big 内 <nil>" {
		t.Errorf("换成内网 = %q", got)
	}
	if r := <-inside.got; r.Messages[0].Content != "说明" || r.Messages[3].Content != "再打 "+phone {
		t.Errorf("内网收到 = %q", r.Messages)
	}
	if got := e.publicLogs(t); len(got) != 2 || !strings.HasPrefix(got[0], "21 chat stopped ") || !strings.HasSuffix(got[0], masked+" → 半句[手机号1]") || got[1] != "21 chat error 0+0："+masked+" → " {
		t.Errorf("停止和没接上的留存 = %q", got)
	}

	// 发出以前就写好了。
	e.usage(t)
	<-outside.got
	ctx, stop = context.WithCancel(t.Context())
	done := make(chan string, 1)
	go func() { done <- run(ctx) }()
	<-outside.got
	if got := e.publicLogs(t); !slices.Equal(got, []string{"21 chat error 0+0：" + masked + " → "}) {
		t.Errorf("还没有结束时的留存 = %q", got)
	}
	stop()
	<-done

	// 留存不了就不发，也不改用别的模型。
	e.usage(t)
	e.exec(t, "DROP TABLE ai_public_logs")
	if got := run(t.Context()); !strings.Contains(got, "留存发往公网的内容") || len(outside.got)+len(inside.got) != 0 || len(e.usage(t)) != 0 {
		t.Errorf("留存不了 = %q", got)
	}
	e.api(t, "POST", fmt.Sprintf("/providers/%d/test", pub), "", "internal null", nil)
	if len(outside.got) != 0 {
		t.Error("留存不了还发出了测试请求")
	}
}

type stopKey struct{}

// 测试公网提供方也留存。
func TestPublicTest(t *testing.T) {
	e := newEnv(t)
	pub := e.vendor(t, newModel(t, starts("你好")))
	e.setPublic(t, true)
	var v protocol.AIProviderTestResponse
	e.api(t, "POST", fmt.Sprintf("/providers/%d/test", pub), "", 200, &v)
	if got := e.publicLogs(t); !v.OK || !slices.Equal(got, []string{"9 test ok 2+2：你好| → 你好"}) {
		t.Errorf("测试 = %+v，留存 = %q", v, got)
	}
}
