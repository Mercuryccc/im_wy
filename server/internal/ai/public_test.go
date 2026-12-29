package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/search"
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
		`{}`:                           "required",
		`{"custom":["  "]}`:            "empty",
		`{"custom":["词","\u200b"]}`:    "empty",
		`{"custom":["\u200b \u200b"]}`: "empty",
		`{"custom":["` + strings.Repeat("长", 33) + `"]}`:           "too_long",
		`{"custom":[` + strings.Repeat(`"词",`, wordsMax) + `"词"]}`: "too_many",
	} {
		e.api(t, "PUT", "/sensitive-words", body, `invalid_request {"fields":{"custom":"`+reason+`"}}`, nil)
	}
}

// 词和内容按同一种写法比；以前存进去的空白词不起作用，不能什么都命中。
func TestFoldWord(t *testing.T) {
	for _, c := range []struct {
		word, text string
		want       bool
	}{
		{"\ufeff 机密", "这是机密", true},
		{"\u200b \u200b", "今天 吃什么", false},
		{"Project-X", "看 PROJECT–X 的进度", true},
		{"example。com", "example.com", true},
		{"机密", "机 密★1年", true},
		{"机密", "机\u3000密★1年", true},
		{"机密", "机\r\n密", true},
		{"机密", "机·密", true},
		{"机密", "机－密", true},
		{"机密", "**机**__密__", true},
		{"机密", "机    密", true},
		{"机密", "机     密", false},
		{"机密", "手机，密码", false},
		{"机密", "手机、密码", false},
		{"机密", "手机。密码", false},
		{"机 密", "机密★1年", true},
		{"内部 资料", "内部 资料", true},
		{"island", "is land", false},
		{"项目X", "项目 X", false},
		{"X项目", "X 项目", false},
		{"五〇一项目", "五 〇 一 项 目", true},
		{"工资", "五月⼯资表", true},
		{"长期", "⻓期合同", true},
		{"⼯资", "工资", true},
	} {
		c0 := &catalog{}
		c0.addWords([]string{c.word})
		if got := c0.hit(c.text); got != c.want {
			t.Errorf("词 %q，内容 %q = %v", c.word, c.text, got)
		}
	}
	// 提示词里换行加了竖线，词被断开也认得出。
	c := &catalog{}
	c.addWords([]string{"机密"})
	if !c.hitIn(kbPrompt("怎么报销", []search.Passage{{File: "通知.pdf", Text: "关于报销的机\n密通知"}})) {
		t.Error("片段里被换行断开的词没有认出来")
	}
	if at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.Local); !c.hit(material(im.Line{Name: "张三", At: at, Text: "这是机\r\n密文件"}, at, 200)) {
		t.Error("群消息里被换行断开的词没有认出来")
	}
	for text, want := range map[string]bool{"机\n\n密": true, "机 \n 密": true, "机\n \n密": true, "机\n\n\n\n密": true, "机\n\n\n\n\n密": false} {
		if at := time.Now(); c.hit(material(im.Line{Name: "张三", At: at, Text: text}, at, 200)) != want {
			t.Errorf("群消息 %q，应为 %v", text, want)
		}
	}
	// 词表改没改按管理员填的算。
	old := &catalog{words: []string{"机 密"}}
	now := &catalog{}
	if now.addWords([]string{"机 密"}); now.wordsKey() != old.wordsKey() {
		t.Error("多存一种写法不应该让摘要重做")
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
			call.Messages, call.Prompt = nil, func(context.Context, *pick) ([]Message, error) { return msgs, nil }
		}
		err := e.svc.Run(t.Context(), call, Sink{Text: func(s string) { out = append(out, s) }, Queued: func(int) { out = append(out, "排队") }, Start: func(m protocol.AIModelUsed, _ taint) {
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
	outside := newModel(t, says("请打[手", "机号", "1]，", "抄送[邮箱1]", "，见["), starts("半句[手机号1]"), status4(500, ""), hang)
	inside := newModel(t, says("内"))
	pub, in := e.vendor(t, outside), e.provider(t, "Platform", "intranet", "big")
	e.at(t, in, inside, "")
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), ref{in, "big"}.id(), `,"public_scope":"all"`)
	e.setPublic(t, true)
	const phone = "13812345678"
	ask := []Message{{"system", "说明"}, {"user", "打 " + phone + "，写信到 a@example.com"}, {"assistant", "好"}, {"user", "再打 " + phone}}
	run := func(ctx context.Context) string {
		var out []string
		err := e.svc.Run(ctx, Call{UserID: li, Feature: "chat", Messages: ask}, Sink{Start: func(m protocol.AIModelUsed, _ taint) { out = append(out, m.Name) }, Text: func(s string) {
			out = append(out, s)
			if strings.Contains(s, "半句") {
				ctx.Value(stopKey{}).(context.CancelFunc)()
			}
		}})
		return fmt.Sprintf("%s %v", strings.Join(out, " "), err)
	}
	const masked = "说明|打 [手机号1]，写信到 [邮箱1]|好|再打 [手机号1]|"

	if got := run(t.Context()); got != "chat 请打 "+phone+"， 抄送a@example.com ，见 [ <nil>" {
		t.Errorf("看到的 = %q", got)
	}
	r := <-outside.got
	if got := r.Messages[0].Content + r.Messages[1].Content + r.Messages[3].Content; got != "说明"+maskNote+"打 [手机号1]，写信到 [邮箱1]再打 [手机号1]" {
		t.Errorf("发出的 = %q", got)
	}
	if got := e.publicLogs(t); !slices.Equal(got, []string{"21 chat ok 30+12：" + masked + " → 请打[手机号1]，抄送[邮箱1]，见["}) {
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

// 没有找到片段时不调用模型，标的也是本来会用的：问题命中敏感词时是内网的。
func TestSensitiveNoPassages(t *testing.T) {
	e := newKBEnv(t)
	pub := e.vendor(t, newModel(t, says("外")))
	e.setRoute(t, "kb", ref{pub, "chat"}.id(), ref{e.first, "big"}.id(), `,"public_scope":"all"`)
	e.setPublic(t, true)
	e.words(t, `"代号"`)
	e.find.found = nil
	for question, want := range map[string]string{"代号是什么": "big", "油费": "chat"} {
		v := e.post(t, `{"file_id":11,"question":"`+question+`"}`, 200)
		e.frames.until(t, "done")
		e.idle(t)
		var k protocol.AITask
		if e.call(t, li, "GET", "/api/v1/ai/tasks/"+v.TaskID, "", 200, &k); k.Text != kbNone || k.AI == nil || k.AI.Model.Name != want {
			t.Errorf("%s = %q %+v", question, k.Text, k.AI)
		}
	}
}

func TestPublicSwitch(t *testing.T) {
	e := newEnv(t)
	change := func(path, body string) string {
		t.Helper()
		var v protocol.AIPublicSwitch
		if e.api(t, "POST", "/public/"+path, body, 200, &v); v.ChangedBy == nil || v.ChangedAt == nil {
			t.Fatalf("没有写是谁改的：%+v", v)
		}
		return fmt.Sprintf("%t %s %d", v.Enabled, v.ApprovalNo, v.ChangedBy.ID)
	}
	for body, want := range map[string]string{
		`{}`: `ai_public_confirm_required {"missing":["approval_no","acknowledged","sensitive_words"]}`,
		`{"approval_no":"1 号","acknowledged":true}`: `ai_public_confirm_required {"missing":["sensitive_words"]}`,
	} {
		e.api(t, "POST", "/public/enable", body, want, nil)
	}
	e.words(t, `"代号"`)
	for body, want := range map[string]string{
		`{"approval_no":"1 号","acknowledged":false}`:                            `ai_public_confirm_required {"missing":["acknowledged"]}`,
		`{"approval_no":" \u200b \u200b","acknowledged":true}`:                  `ai_public_confirm_required {"missing":["approval_no"]}`,
		`{"approval_no":"` + strings.Repeat("长", 65) + `","acknowledged":true}`: `invalid_request {"fields":{"approval_no":"too_long"}}`,
	} {
		e.api(t, "POST", "/public/enable", body, want, nil)
	}
	if got := change("enable", `{"approval_no":" 1 号 ","acknowledged":true}`); got != fmt.Sprintf("true 1 号 %d", boss) {
		t.Errorf("开启 = %q", got)
	}
	if got := change("enable", `{"approval_no":"2 号","acknowledged":true}`); got != fmt.Sprintf("true 1 号 %d", boss) {
		t.Errorf("再开一次 = %q", got)
	}
	e.api(t, "PUT", "/sensitive-words", `{"custom":[]}`, `invalid_request {"fields":{"custom":"public_enabled"}}`, nil) // 开着时不能清空
	for range 2 {
		if got := change("disable", ""); got != fmt.Sprintf("false 1 号 %d", boss) {
			t.Errorf("关闭 = %q", got)
		}
	}
	change("enable", `{"approval_no":"2 号","acknowledged":true}`)
	want := []string{`ai.sensitive_words.update settings:ai_words {"added":["代号"],"removed":[]}`, `ai.public.enable settings:ai_public {"approval_no":"1 号"}`, `ai.public.disable settings:ai_public {"approval_no":"1 号"}`, `ai.public.enable settings:ai_public {"approval_no":"2 号"}`}
	if got := e.logs(); !slices.Equal(got, want) {
		t.Errorf("操作日志 = %q", got)
	}
	var v protocol.AISettings
	if e.api(t, "GET", "/settings", "", 200, &v); !v.Public.Enabled || v.Public.ApprovalNo != "2 号" {
		t.Errorf("设置里的总开关 = %+v", v.Public)
	}
}

// 关闭以后进行中的断开、已经生成的留着；排队的、正要发出的改用内网模型，不再发往公网。
func TestPublicCut(t *testing.T) {
	e := newEnv(t)
	outside, inside := newModel(t, starts("半句"), hang), newModel(t, says("内"))
	pub, in := e.vendor(t, outside), e.provider(t, "Platform", "intranet", "big")
	e.exec(t, "UPDATE ai_providers SET max_concurrency = 1 WHERE id = ?", pub)
	e.at(t, in, inside, "")
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), ref{in, "big"}.id(), `,"public_scope":"all"`)
	e.words(t, `"代号"`)
	enable := func() {
		e.api(t, "POST", "/public/enable", `{"approval_no":"1 号","acknowledged":true}`, 200, nil)
	}
	enable()
	disable := func() { e.api(t, "POST", "/public/disable", "", 200, nil) }

	written, waiting, results := make(chan bool), make(chan bool), make(chan string, 2)
	go func() {
		results <- e.run(t.Context(), "", func(event string) {
			if event == "半句" {
				written <- true
			}
		})
	}()
	<-written
	go func() {
		results <- e.run(t.Context(), "", func(event string) {
			if event == "排1" {
				waiting <- true
			}
		})
	}()
	<-waiting
	disable()
	got := []string{<-results, <-results}
	slices.Sort(got)
	if want := []string{"排1 用big(备) 内 完", "用chat 半句 ai_unavailable 公网大模型已关闭，生成中断。"}; !slices.Equal(got, want) || len(outside.got) != 1 {
		t.Errorf("进行中和排队的 = %q，发往公网 %d 次", got, len(outside.got))
	}
	if got := e.publicLogs(t); len(got) != 1 || !strings.HasPrefix(got[0], "21 chat error ") || !strings.HasSuffix(got[0], " → 半句") {
		t.Errorf("留存 = %q", got)
	}

	// 自己选了公网模型、正在排队的，不替他换。
	enable()
	e.svc.pool.take(pub, 1)
	got[0] = e.run(t.Context(), ref{pub, "chat"}.id(), func(event string) {
		if event == "排1" {
			go func() {
				disable()
				e.svc.pool.release(pub) // 正在生成的断开了
			}()
		}
	})
	if got[0] != "排1 ai_model_not_allowed 所选模型现在不能用，请重新选择模型" {
		t.Errorf("自己选的 = %q", got[0])
	}

	// 选好了模型以后、内容发出以前关闭，都改用内网模型。at 是什么时候关闭。
	<-outside.got
	<-inside.got
	before := func(what string, at func(), kept int) {
		t.Helper()
		enable()
		text, once := "", sync.OnceFunc(at) // 重新选模型以后会再拼一次
		err := e.svc.Run(t.Context(), Call{UserID: li, Feature: "chat", Prompt: func(context.Context, *pick) ([]Message, error) {
			once()
			return []Message{{"user", "问题"}}, nil
		}}, Sink{Start: func(m protocol.AIModelUsed, _ taint) { text += m.Name + " " }, Text: func(s string) { text += s }})
		if err != nil || text != "chat big 内" || len(outside.got) != 0 || len(e.publicLogs(t)) != kept {
			t.Errorf("%s = %q，%v，发往公网 %d 次", what, text, err, len(outside.got))
		}
	}
	before("正在拼内容", disable, 0)
	before("正在看开关", func() {
		lock, err := e.conn.Conn(t.Context())
		if err == nil {
			_, err = lock.ExecContext(t.Context(), "LOCK TABLES settings WRITE")
		}
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer func() { _ = lock.Close() }()
			for joined := false; !joined; time.Sleep(time.Millisecond) {
				e.svc.outside.mu.Lock()
				joined = len(e.svc.outside.live) == 1
				e.svc.outside.mu.Unlock()
			}
			_, _ = lock.ExecContext(t.Context(), `UPDATE settings SET value = '{"enabled":false}' WHERE name = 'ai_public'`)
			e.svc.outside.cut()
			_, _ = lock.ExecContext(t.Context(), "UNLOCK TABLES")
		}()
	}, 0)
	tr := e.svc.models.public.Transport.(*http.Transport)
	tr.CloseIdleConnections()
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) { // 一直连不上
		go disable()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	before("正在连接", func() {}, 1)
	enable()
	e.api(t, "POST", fmt.Sprintf("/providers/%d/test", pub), "", "ai_public_disabled null", nil)
	tr.DialContext = dial

	// 模型一个字都没有回就关闭了：不计用量，不扣额度。
	e.usage(t)
	enable()
	done := make(chan bool)
	cut := func() {
		<-outside.got
		disable()
		done <- true
	}
	go cut()
	if got := e.run(t.Context(), "", nil); got != "用chat ai_unavailable 公网大模型已关闭，生成中断。" {
		t.Errorf("没有回话 = %q", got)
	}
	<-done
	if got := e.usage(t); !slices.Equal(got, []string{fmt.Sprintf("21 chat %d:chat 0+0 error", pub)}) {
		t.Errorf("没有回话的用量 = %q", got)
	}

	// 正在测试连接的也断开。
	enable()
	go cut()
	var v protocol.AIProviderTestResponse
	if e.api(t, "POST", fmt.Sprintf("/providers/%d/test", pub), "", 200, &v); v.OK || v.Err == nil || v.Err.Msg != "公网大模型已关闭，生成中断。" {
		t.Errorf("测试连接 = %+v %+v", v, v.Err)
	}
	<-done
}
