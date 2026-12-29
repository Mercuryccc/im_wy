package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// at 把提供方的地址换成假的模型服务。
func (e *env) at(t *testing.T, id int64, m *fakeModel, more string) {
	t.Helper()
	e.api(t, "PATCH", fmt.Sprintf("/providers/%d", id), fmt.Sprintf(`{"base_url":%q,"api_key":%q%s}`, m.URL, secretKey, more), 200, nil)
}

// run 生成一次，返回收到的进展，写成“排1 用big(备) 文字… 结果”。
func (e *env) run(ctx context.Context, modelID string, on func(event string)) string {
	var out []string
	add := func(s string) {
		out = append(out, s)
		if on != nil {
			on(s)
		}
	}
	err := e.svc.Run(ctx, Call{UserID: li, Feature: "chat", ModelID: modelID, Messages: []Message{{"user", "问题"}}}, Sink{
		Queued: func(pos int) { add(fmt.Sprintf("排%d", pos)) },
		Start: func(m protocol.AIModelUsed, _ taint) {
			add("用" + m.Name + map[bool]string{true: "(备)"}[m.Fallback])
		},
		Text: add,
	})
	var x *Error
	switch {
	case err == nil:
		add("完")
	case errors.As(err, &x):
		add(strings.TrimSpace(x.Body.Code + " " + x.Body.Msg))
	default:
		add(err.Error())
	}
	return strings.Join(out, " ")
}

func TestRun(t *testing.T) {
	e := newEnv(t)
	first, second := e.provider(t, "First", "intranet", "big"), e.provider(t, "Second", "intranet", "old")
	e.setRoute(t, "chat", ref{first, "big"}.id(), ref{second, "old"}.id(), "")
	check := func(what string, a, b http.HandlerFunc, want string, rows ...string) {
		t.Helper()
		e.at(t, first, newModel(t, a), "")
		e.at(t, second, newModel(t, b), "")
		if got := e.run(t.Context(), "", nil); got != want {
			t.Errorf("%s = %q，应为 %q", what, got, want)
		}
		for i, r := range rows {
			rows[i] = fmt.Sprintf("21 chat %s", strings.NewReplacer("首:", fmt.Sprintf("%d:", first), "备:", fmt.Sprintf("%d:", second)).Replace(r))
		}
		if got := e.usage(t); !slices.Equal(got, rows) {
			t.Errorf("%s，调用记录 = %q，应为 %q", what, got, rows)
		}
	}
	const down = "ai_unavailable AI 服务暂时不可用，请稍后再试；聊天不受影响。"
	check("首选正常", says("你", "好"), says("不该用到"), "用big 你 好 完", "首:big 30+12 ok")
	check("首选出错，换备选", status4(500, ""), says("好"), "用big 用old(备) 好 完", "首:big 0+0 error", "备:old 30+12 ok")
	check("都出错", status4(500, ""), status4(429, ""), "用big 用old(备) "+down, "首:big 0+0 error", "备:old 0+0 error")
	check("已经输出文字，不换", func(w http.ResponseWriter, _ *http.Request) { send(w, `{"choices":[{"delta":{"content":"你"}}]}`) }, says("不该用到"),
		"用big 你 ai_unavailable 生成中断，请重试", "首:big 2+1 error")
	check("内容不合适，不换", status4(400, ""), says("好"), "用big ai_unavailable 模型没有接受这次请求，内容可能太长了", "首:big 0+0 error")

	// 首选的密钥解不开（换了主密钥、密文损坏）：不发请求，换备选。
	e.at(t, first, newModel(t, says("不该用到")), "")
	e.exec(t, "UPDATE ai_providers SET api_key_enc = X'00' WHERE id = ?", first)
	if got := e.run(t.Context(), "", nil); got != "用old(备) 好 完" {
		t.Errorf("密钥解不开 = %q", got)
	}
	if got := e.usage(t); !slices.Equal(got, []string{fmt.Sprintf("21 chat %d:big 0+0 error", first), fmt.Sprintf("21 chat %d:old 30+12 ok", second)}) {
		t.Errorf("密钥解不开，调用记录 = %q", got)
	}
	// 首选是公网的：什么都没有发往公网，只留备选那一条，提供方照样算失败。
	pub := e.provider(t, "Vendor", "public", "chat")
	e.exec(t, "UPDATE ai_providers SET api_key_enc = X'00' WHERE id = ?", pub)
	e.setPublic(t, true)
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), ref{second, "old"}.id(), `,"public_scope":"all"`)
	if got := e.run(t.Context(), "", nil); got != "用old(备) 好 完" {
		t.Errorf("公网的密钥解不开 = %q", got)
	}
	if got := e.usage(t); !slices.Equal(got, []string{fmt.Sprintf("21 chat %d:old 30+12 ok", second)}) || e.svc.pool.lane(pub).fails != 1 {
		t.Errorf("公网的密钥解不开，调用记录 = %q", got)
	}
	e.setRoute(t, "chat", ref{first, "big"}.id(), ref{second, "old"}.id(), "")

	// 用户停止：已经输出的留着，用量按输出的估算。
	ctx, cancel := context.WithCancel(t.Context())
	e.at(t, first, newModel(t, starts("一二三")), "")
	if got := e.run(ctx, "", func(s string) {
		if s == "一二三" {
			cancel()
		}
	}); got != "用big 一二三 context canceled" {
		t.Errorf("停止 = %q", got)
	}
	if got := e.usage(t); !slices.Equal(got, []string{fmt.Sprintf("21 chat %d:big 2+3 stopped", first)}) {
		t.Errorf("停止，调用记录 = %q", got)
	}
	if l := e.svc.pool.lane(first); l.busy != 0 || l.fails != 0 {
		t.Errorf("停止不算失败，位置要让出来：%+v", l)
	}

	if err := e.svc.Check(t.Context(), li, "chat", "", ""); err != nil {
		t.Errorf("可以发起 = %v", err)
	}
	var x *Error
	if err := e.svc.Check(t.Context(), li, "kb", "", ""); !errors.As(err, &x) || x.Body.Code != protocol.CodeAIUnavailable {
		t.Errorf("没有配置的能力 = %v", err)
	}
}

func TestRunOverload(t *testing.T) {
	e := newEnv(t)
	first, second := e.provider(t, "First", "intranet", "big", "small"), e.provider(t, "Second", "intranet", "old")
	e.setRoute(t, "chat", ref{first, "big"}.id(), ref{second, "old"}.id(), "", ref{first, "small"}.id())
	a, b := newModel(t, says("甲")), newModel(t, says("乙"))
	e.at(t, first, a, `,"max_concurrency":1`)
	e.at(t, second, b, `,"max_concurrency":1`)
	busy := func(id int64) {
		t.Helper()
		if !e.svc.pool.take(id, 1) {
			t.Fatal("应该有空位")
		}
	}
	busy(first)
	free := func(s string) {
		if s == "排1" {
			e.svc.pool.release(first)
		}
	}
	if got := e.run(t.Context(), "", free); got != "排1 用big 甲 完" {
		t.Errorf("在首选排队 = %q", got)
	}
	// 排队时管理员停用了提供方：转到下一个候选。
	busy(first)
	if got := e.run(t.Context(), "", func(s string) {
		if s == "排1" {
			e.at(t, first, a, `,"enabled":false`)
		}
	}); got != "排1 用old(备) 乙 完" {
		t.Errorf("排队时停用 = %q", got)
	}
	// 自己选了模型的也一样，不报错。
	e.at(t, first, a, `,"enabled":true`)
	if got := e.run(t.Context(), ref{first, "small"}.id(), func(s string) {
		if s == "排1" {
			e.at(t, first, a, `,"enabled":false`)
		}
	}); got != "排1 用old(备) 乙 完" {
		t.Errorf("自选的模型，排队时停用 = %q", got)
	}
	if got := e.run(t.Context(), ref{first, "small"}.id(), nil); got != "ai_model_not_allowed 所选模型现在不能用，请重新选择模型" { // 重新提问时要重选
		t.Errorf("自选的模型已经停用 = %q", got)
	}
	e.at(t, first, a, `,"enabled":true`)
	// 排队时管理员把所选的模型去掉了：轮到时不再用它。
	if got := e.run(t.Context(), ref{first, "small"}.id(), func(s string) {
		if s == "排1" {
			e.setRoute(t, "chat", ref{first, "big"}.id(), ref{second, "old"}.id(), "")
			e.svc.pool.release(first)
		}
	}); got != "排1 ai_model_not_allowed 所选模型现在不能用，请重新选择模型" {
		t.Errorf("排队时去掉模型 = %q", got)
	}

	e.api(t, "PUT", "/settings", `{"daily_token_limit":50000,"on_overload":"fallback","context_rounds":10,"proxy_url":""}`, 200, nil)
	busy(first)
	if got := e.run(t.Context(), "", nil); got != "用old(备) 乙 完" {
		t.Errorf("先切到有空位的 = %q", got)
	}
	busy(second)
	if got := e.run(t.Context(), "", free); got != "排1 用big 甲 完" {
		t.Errorf("都满时在首选排队 = %q", got)
	}
	busy(first)
	for _, id := range []int64{first, second} {
		l := e.svc.pool.lane(id)
		l.queue = make([]waiter, queueMax)
	}
	if got := e.run(t.Context(), "", nil); got != "ai_queue_full 现在用 AI 的人太多，请稍后再试" {
		t.Errorf("都排满了 = %q", got)
	}
}

// 首选马上出错，备选要排队：轮到备选时已经没有别的可换，等满时限，不是只等一半。
func TestHalfAfterQueue(t *testing.T) {
	e := newEnv(t)
	first, second := e.provider(t, "First", "intranet", "big"), e.provider(t, "Second", "intranet", "old")
	e.setRoute(t, "chat", ref{first, "big"}.id(), ref{second, "old"}.id(), "")
	e.at(t, first, newModel(t, status4(http.StatusInternalServerError, "")), "")
	e.at(t, second, newModel(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(1600 * time.Millisecond)
		says("乙")(w, r)
	}), `,"max_concurrency":1`)
	e.svc.pool.take(second, 1)
	var got string
	err := e.svc.Run(t.Context(), Call{UserID: li, Feature: "chat", Messages: []Message{{"user", "问题"}}, Limit: 2500 * time.Millisecond, half: true}, Sink{
		Queued: func(pos int) {
			if pos == 1 {
				e.svc.pool.release(second)
			}
		},
		Start: func(protocol.AIModelUsed, taint) {},
		Text:  func(s string) { got += s },
	})
	if err != nil || got != "乙" {
		t.Errorf("备选慢一些 = %q %v", got, err)
	}
}

// 生成太久时按出错结束，不算提供方的失败。
func TestTooLong(t *testing.T) {
	e := newEnv(t)
	id := e.provider(t, "First", "intranet", "big")
	e.setRoute(t, "chat", ref{id, "big"}.id(), "", "")
	e.at(t, id, newModel(t, starts("一")), "")
	e.svc.longest = 300 * time.Millisecond
	if got := e.run(t.Context(), "", nil); got != "用big 一 ai_unavailable 生成时间太长，已经中断，请重试" {
		t.Errorf("太久 = %q", got)
	}
	e.at(t, id, newModel(t, func(w http.ResponseWriter, r *http.Request) {
		send(w, `{"choices":[{"delta":{"reasoning_content":"想一想"}}]}`)
		hang(w, r)
	}), "")
	if got := e.run(t.Context(), "", nil); got != "用big ai_unavailable 生成时间太长，已经中断，请重试" {
		t.Errorf("一直在想 = %q", got)
	}
	// 写得太长的也一样，多出来的不要；写成消息以后不超过一条的大小上限。
	e.svc.longest = time.Minute
	for name, piece := range map[string]string{"一片一片": strings.Repeat("<", 999), "一片就超过": strings.Repeat("<", answerMax+9)} {
		e.at(t, id, newModel(t, func(w http.ResponseWriter, r *http.Request) {
			for range answerMax/len(piece) + 1 {
				send(w, `{"choices":[{"delta":{"content":"`+piece+`"}}]}`)
			}
			hang(w, r)
		}), "")
		said, got, _ := strings.Cut(strings.ReplaceAll(strings.TrimPrefix(e.run(t.Context(), "", nil), "用big "), "< <", "<<"), " ")
		if b, _ := json.Marshal(protocol.MarkdownContent{Text: said}); len(said) != answerMax || len(b) > 200<<10 || got != "ai_unavailable 回答太长，已经中断，请分几次问" {
			t.Errorf("%s = %d 字，编码后 %d，%s", name, len(said), len(b), got)
		}
	}
	if h, _ := e.svc.pool.health(id); h.lastErr != "" {
		t.Errorf("不该算提供方的失败：%+v", h)
	}
}

// 用量到了上限就记一次触达，不用等下一次被拒绝：界面这时已经不让再问了。
func TestQuotaHit(t *testing.T) {
	e := newEnv(t)
	id := e.provider(t, "First", "intranet", "big")
	e.setRoute(t, "chat", ref{id, "big"}.id(), "", "")
	e.at(t, id, newModel(t, says("好")), "") // 每次 42 个
	e.api(t, "PUT", "/settings", `{"daily_token_limit":80,"on_overload":"queue","context_rounds":10,"proxy_url":""}`, 200, nil)
	ok := fmt.Sprintf("21 chat %d:big 30+12 ok", id)
	for i, want := range [][]string{{ok}, {ok, "21 chat 0: 0+0 blocked 上限"}, {ok}} { // 每人每天只记一次
		e.run(t.Context(), "", nil)
		if got := e.usage(t); !slices.Equal(got, want) {
			t.Errorf("第 %d 次 = %q，应为 %q", i+1, got, want)
		}
	}
}
