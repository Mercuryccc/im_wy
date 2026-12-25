package ai

import (
	"context"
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
