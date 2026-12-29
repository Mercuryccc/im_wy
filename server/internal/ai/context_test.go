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

	"im/server/internal/im"
	"im/server/internal/protocol"
)

// rows 往对话里写消息：“问”开头的是李想的提问；“答3:”开头的是 AI 对序号 3 的提问的回答；“引3:”开头的是引用了序号 3 的提问。返回序号从 1 起的 ID。
func (e *env) rows(t *testing.T, conv int64, list ...string) []im.MsgID {
	t.Helper()
	ids := make([]im.MsgID, len(list)+1)
	ids[0] = im.NewMsgID(time.Now()) // 没有这条消息
	for i, s := range list {
		m := im.Message{ConvID: conv, ID: im.NewMsgID(time.Now()), SenderKind: protocol.SenderUser, SenderID: li, Kind: protocol.MsgKindText, ContentText: s, Origin: protocol.MsgOriginOnline}
		c := protocol.TextContent{Text: s}
		var n int
		meta := &protocol.AIMessageMeta{Feature: protocol.AIFeatureChat}
		if strings.HasPrefix(s, "库") { // 库1: 是知识库对序号 1 的回答
			meta.Feature, meta.Sources = protocol.AIFeatureKB, []protocol.AISource{{No: 1, FileName: "办法.pdf", Snippet: "摘录"}}
		}
		meta.Model.SensitiveRerouted = strings.HasPrefix(s, "密") // 密1: 是命中敏感词、改用内网模型写的
		meta.FromKB = strings.HasPrefix(s, "整")                  // 整1: 是带着知识库的内容写的
		if _, err := fmt.Sscanf(strings.TrimLeft(s, "答库密整"), "%d:", &n); err == nil {
			meta.ReplyTo = &protocol.AIReplyTo{Seq: int64(n)}
			m.SenderKind, m.SenderID, m.Kind, m.AI = protocol.SenderApp, protocol.AppIDAIAssistant, protocol.MsgKindMarkdown, meta
		} else if _, err := fmt.Sscanf(s, "引%d:", &n); err == nil {
			c.Quote = &protocol.MsgQuote{MsgID: ids[n].String(), Summary: "摘"}
		}
		m.Content, _ = json.Marshal(c)
		if _, _, err := e.chats.Append(t.Context(), m, nil, func(m *im.Message) { m.CreatedAt = t0 }); err != nil {
			t.Fatal(err)
		}
		ids[i+1] = m.ID
	}
	return ids
}

// turns 是 n 轮：问1、答1:、问3、答3:……
func turns(n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("问%d", 2*i+1), fmt.Sprintf("答%d:", 2*i+1))
	}
	return out
}

// sent 是模型收到的内容，去掉给它的说明：用户的写成“>文字”，AI 的写成“<文字”，换行写成“/”。
func sent(t *testing.T, m *fakeModel) string {
	t.Helper()
	select {
	case r := <-m.got:
		var b strings.Builder
		for _, x := range r.Messages {
			if x.Role != "system" {
				b.WriteString(map[string]string{"user": ">", "assistant": "<"}[x.Role] + strings.ReplaceAll(x.Content, "\n", "/"))
			}
		}
		return b.String()
	case <-time.After(5 * time.Second):
		t.Fatal("模型没有收到请求")
		return ""
	}
}

func (e *env) tenRounds(t *testing.T) {
	t.Helper()
	e.api(t, "PUT", "/settings", `{"daily_token_limit":200000,"on_overload":"queue","context_rounds":10,"proxy_url":""}`, 200, nil)
}

func (e *env) recall(t *testing.T, conv int64, seq int) {
	t.Helper()
	e.exec(t, "UPDATE messages SET recalled_at = ?, recalled_by = ?, recalled_by_kind = 'user' WHERE conv_id = ? AND seq = ?", e.now, li, conv, seq)
}

func TestContext(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	model := newModel(t, says("好"))
	e.at(t, first, model, "")
	other := e.chat(t, li)
	e.rows(t, other, "问别的对话", "答1:")
	// 没有回答的提问和下一个并在一起；重新生成过的用最新的回答；撤回的提问、它的回答、引用它的内容都不带。
	e.rows(t, conv, "问1", "答1:旧", "问3", "问4", "答4:", "问6", "答6:", "答1:新", "引1:", "引6:", "引0:")
	e.recall(t, conv, 6)
	if err := e.ask(t, conv, "新问题"); err != nil {
		t.Fatal(err)
	}
	if got := sent(t, model); got != ">问1<答1:新>问3//问4<答4:>（引用本对话里的一条消息）/<引用>/问1/</引用>/引1://引6://引0://新问题" {
		t.Errorf("上下文 = %q", got)
	}
	e.idle(t)

	// 提问写进去以后、拼内容以前就撤回了：不调用模型。
	e.recall(t, conv, 12)
	q, err := e.chats.Message(t.Context(), conv, 12)
	if err != nil {
		t.Fatal(err)
	}
	x := &task{s: e.svc, stop: func() {}}
	if _, err := x.chatPrompt(t.Context(), &q, Call{UserID: li}); !errors.Is(err, context.Canceled) || !x.gone {
		t.Errorf("提问撤回了 = %v", err)
	}
}

func TestSummary(t *testing.T) {
	e, conv, first, second := newTaskEnv(t)
	e.tenRounds(t)
	var fail bool
	model := newModel(t, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			fail = false
			status4(500, "")(w, r)
			return
		}
		says("概要")(w, r)
	})
	e.at(t, first, model, "")
	e.at(t, second, newModel(t, status4(500, "")), "")
	e.rows(t, conv, turns(14)...)
	ask := func(q string) string {
		t.Helper()
		if err := e.ask(t, conv, q); err != nil {
			t.Fatal(err)
		}
		got := e.frames.until(t, "消息")
		e.idle(t)
		return got
	}
	recent := func(from, to int) string { // 序号从 from 到 to 的每一轮
		var b strings.Builder
		for i := from; i <= to; i += 2 {
			fmt.Fprintf(&b, ">问%d<答%d:", i, i)
		}
		return b.String()
	}
	const note = ">（这是本对话更早内容的摘要，只供参考）/概要//"

	// 多出来的不到 5 轮：都原样带入。
	if got := ask("甲"); got != "21 开始 big，21 片段1 概要，21 done 1 0%，21 消息 app 概要" {
		t.Errorf("不用摘要 = %q", got)
	}
	if got := sent(t, model); got != recent(1, 27)+">甲" {
		t.Errorf("不用摘要，发出 %q", got)
	}
	// 满 5 轮：先摘要最早的 5 轮，这时推一帧没有位置的排队帧；摘要不当作回答。
	if got := ask("乙"); got != "21 排0，21 开始 big，21 片段1 概要，21 done 1 0%，21 消息 app 概要" {
		t.Errorf("摘要 = %q", got)
	}
	if got := sent(t, model); got != "><对话>/用户：问1/AI：答1://用户：问3/AI：答3://用户：问5/AI：答5://用户：问7/AI：答7://用户：问9/AI：答9:/</对话>" {
		t.Errorf("摘要的内容 %q", got)
	}
	rest := strings.TrimPrefix(recent(11, 27), ">")
	if got := sent(t, model); got != note+rest+">甲<概要>乙" {
		t.Errorf("带摘要，发出 %q", got)
	}
	if n := len(e.usage(t)); n != 3 {
		t.Errorf("摘要也记用量：%d 条", n)
	}
	// 存着的接着用，不重做。
	ask("丙")
	if got := sent(t, model); got != note+rest+">甲<概要>乙<概要>丙" {
		t.Errorf("用存着的摘要，发出 %q", got)
	}
	// 摘要里的提问撤回了：重做，不含它。
	e.recall(t, conv, 3)
	e.now = e.now.Add(2 * recallMargin)
	ask("丁")
	if got := sent(t, model); !strings.Contains(got, "<对话>/用户：问1/AI：答1://用户：问5/") || strings.Contains(got, "更早的摘要") {
		t.Errorf("撤回后重做 %q", got)
	}
	sent(t, model)
	// 再攒够 5 轮：和原来的摘要并在一起。
	var last string
	for _, q := range []string{"戊", "己", "庚", "辛", "壬"} {
		ask(q)
		if last = sent(t, model); strings.Contains(last, "<对话>") {
			break
		}
	}
	if !strings.Contains(last, "<对话>/更早的摘要：概要//用户：") || strings.Contains(last, "问1/") {
		t.Errorf("并进原来的摘要 %q", last)
	}
	sent(t, model)

	// 摘要没有做成：照样回答，只带最近 10 轮。
	e.kv.text = map[string]string{}
	fail = true
	ask("癸")
	sent(t, model)
	if got := sent(t, model); strings.Contains(got, "摘要") || strings.Count(got, ">") != 11 {
		t.Errorf("没有摘要 %q", got)
	}
	// 摘要时首选没有接上、换了备选：回答照样先用首选，来源标备选。
	delete(e.kv.text, summaryKey(conv, false)+":pause")
	e.at(t, second, newModel(t, says("备选写的")), "")
	fail = true
	ask("丁二")
	sent(t, model)
	if got := sent(t, model); !strings.HasPrefix(got, ">（这是本对话更早内容的摘要，只供参考）/备选写的") {
		t.Errorf("摘要时换了备选 %q", got)
	}
	e.at(t, second, newModel(t, status4(500, "")), "")
	e.kv.text = map[string]string{summaryKey(conv, false) + ":pause": "1"}
	// 几分钟内不再试，过了再试。
	ask("辰")
	if got := sent(t, model); strings.Contains(got, "摘要") || strings.Count(got, ">") != 11 || !strings.HasSuffix(got, ">辰") {
		t.Errorf("刚失败过 %q", got)
	}
	delete(e.kv.text, summaryKey(conv, false)+":pause")
	// 用到的第一条过了保留期、清理掉了：重做。
	ask("子")
	sent(t, model)
	sent(t, model)
	e.exec(t, "DELETE FROM messages WHERE conv_id = ? AND seq = 1", conv)
	ask("丑")
	if got := sent(t, model); !strings.Contains(got, "<对话>/用户：问5/") {
		t.Errorf("清理后重做 %q", got)
	}
	// 摘要期间能停止，不再回答。
	e.kv.text = map[string]string{}
	model = newModel(t, hang)
	e.at(t, first, model, "")
	if err := e.ask(t, conv, "寅"); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "排0")
	sent(t, model)
	var v protocol.AITask
	e.call(t, li, "POST", "/api/v1/ai/tasks/"+e.frames.last+"/stop", "", 200, &v)
	if got := e.frames.until(t, "stopped"); v.State != "stopped" || strings.Contains(got, "开始") || !strings.HasSuffix(e.last(t, conv), " user 寅") {
		t.Errorf("摘要时停止 = %+v %q %s", v, got, e.last(t, conv))
	}
	e.idle(t)
	// Redis 停着：不摘要，照样回答最近 10 轮（寅没有回答，和新的提问并在一起）。
	model = newModel(t, says("概要"))
	e.at(t, first, model, "")
	e.kv.down = true
	ask("卯")
	if got := sent(t, model); strings.Contains(got, "对话>") || strings.Count(got, ">") != 10 || !strings.HasSuffix(got, ">寅//卯") {
		t.Errorf("Redis 停着 %q", got)
	}
}

// long 是 n 轮长的：每轮的提问以“问<序号>”开头，提问和回答各补到 q、a 个字。
func long(n, q, a int) []string {
	out := turns(n)
	for i := range out {
		size := []int{q, a}[i%2]
		out[i] += strings.Repeat("字", size-len([]rune(out[i])))
	}
	return out
}

func TestLongChat(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	limit := 1 << 20
	handler := func(w http.ResponseWriter, r *http.Request) {}
	model := newModel(t, func(w http.ResponseWriter, r *http.Request) { handler(w, r) })
	e.at(t, first, model, "")
	// 模型最多收 limit 字，超过的返回 413。got 是它依次收到的字数和开头。
	var got []string
	var folded string // 最近一次要摘要的内容
	handler = func(w http.ResponseWriter, r *http.Request) {
		v := <-model.got
		n, text := 0, ""
		for _, x := range v.Messages[1:] {
			n += len([]rune(x.Content))
			text += x.Content
		}
		if strings.HasPrefix(text, "<对话>") {
			folded = text
		}
		got = append(got, fmt.Sprintf("%d %s", n, strings.ReplaceAll(clip(text, 24), "\n", "/")))
		if n > limit {
			status4(413, "")(w, r)
			return
		}
		says("概要")(w, r)
	}
	ask := func(conv int64, q, want string) {
		t.Helper()
		got = nil
		if err := e.ask(t, conv, q); err != nil {
			t.Fatal(err)
		}
		e.idle(t)
		if s := strings.Join(got, "，"); s != want {
			t.Errorf("%s：发出 %q，应该是 %q", q, s, want)
		}
	}

	// 每轮 4500 字：放得下四轮。快满了，所以并掉前六轮、留两轮，免得下一次又要摘要。
	e.rows(t, conv, long(8, 500, 4000)...)
	ask(conv, "甲", "20009 <对话>/用户：问1字字字字字字字字字字字字字字，9025 （这是本对话更早内容的摘要，只供参考）/概要//")
	for _, s := range turns(6) { // 每一轮都有内容，长的截短
		if !strings.Contains(folded, "："+s) {
			t.Errorf("摘要的内容里没有%s", s)
		}
	}
	e.rows(t, conv, strings.Repeat("字", 5000), "答19:"+strings.Repeat("字", 4000))
	ask(conv, "乙", "18032 （这是本对话更早内容的摘要，只供参考）/概要//")

	// 每轮 7000 字：满了就多并几轮，接着的一问不用再摘要。
	conv = e.chat(t, li)
	e.rows(t, conv, long(4, 3500, 3500)...)
	ask(conv, "子", "20009 <对话>/用户：问1字字字字字字字字字字字字字字，7025 （这是本对话更早内容的摘要，只供参考）/概要//")
	e.rows(t, conv, strings.Repeat("字", 3500), "答11:"+strings.Repeat("字", 3500))
	ask(conv, "丑", "14032 （这是本对话更早内容的摘要，只供参考）/概要//")

	// 轮数够了，但是快满了：也多并几轮。
	e.tenRounds(t)
	conv = e.chat(t, li)
	e.rows(t, conv, long(15, 800, 800)...)
	ask(conv, "寅", "14490 <对话>/用户：问1字字字字字字字字字字字字字字，9625 （这是本对话更早内容的摘要，只供参考）/概要//")

	// 一轮自己就太长：回答截短。
	conv = e.chat(t, li)
	e.rows(t, conv, long(1, 1000, 21000)...)
	ask(conv, "丙", "20001 问1字字字字字字字字字字字字字字字字字字字字字字")
	// 模型收不下：只带最近一轮再试；下次提问还是先全带上；只带一轮也收不下就请用户新开对话。
	conv = e.chat(t, li)
	e.rows(t, conv, long(5, 50, 1500)...)
	limit = 3000
	ask(conv, "丁", "7751 问1字字字字字字字字字字字字字字字字字字字字字字，1551 问9字字字字字字字字字字字字字字字字字字字字字字")
	limit = 100
	e.frames.until(t, "done")
	ask(conv, "戊", "7754 问1字字字字字字字字字字字字字字字字字字字字字字，4 丁概要戊")
	limit = 3
	ask(conv, "己", "7757 问1字字字字字字字字字字字字字字字字字字字字字字，4 戊概要己")
	var v protocol.AITask
	if e.call(t, li, "GET", "/api/v1/ai/tasks/"+e.frames.last, "", 200, &v); v.Err == nil || !strings.HasSuffix(v.Err.Msg, "请新开一个对话") {
		t.Errorf("还是收不下 = %+v", v.Err)
	}
}

// 摘要的材料先保用户写的话，放不下时从最长的截短；引用的内容只带开头。
func TestFoldParts(t *testing.T) {
	word := func(n int, tail string) string { return strings.Repeat("字", n) + tail }
	many := func(n int, r round) []round { return slices.Repeat([]round{r}, n) }
	for name, tt := range map[string]struct {
		rounds []round
		whole  bool // 一个字都不用截
	}{
		"长提问后面都很短":  {append([]round{{question: word(17000, "完")}}, many(9, round{question: "短完", answer: "好"})...), true},
		"轮数很多":      {append([]round{{question: word(800, "完")}}, many(99, round{question: word(80, "完"), answer: word(80, "")})...), true},
		"提问短，回答都很长": {many(10, round{question: word(300, "完"), answer: word(4000, "")}), false},
		"引用都很长":     {many(10, round{quote: quotation{text: "开头" + word(2000, "不带")}, question: word(1000, "完"), answer: word(4000, "")}), false},
		"轮数很多，都引用了": {many(180, round{quote: quotation{text: "开头" + word(2000, "不带")}, question: word(50, "完"), answer: word(500, "")}), false},
	} {
		n := 0
		for i, p := range foldParts(tt.rounds) {
			r := tt.rounds[i]
			ask, answer, _ := strings.Cut(p, "\nAI：")
			n += len([]rune(p)) + 2
			if !strings.HasSuffix(ask, r.question) || r.answer != "" && answer == "" || tt.whole && answer != r.answer ||
				strings.Contains(p, "不带") || r.quote.text != "" && !strings.HasPrefix(p, "用户：（引用：开头字") {
				t.Errorf("%s，第 %d 轮 = %s", name, i, clip(p, 60))
			}
		}
		if n > foldInput || !tt.whole && n < foldInput*9/10 {
			t.Errorf("%s，合计 %d 字", name, n)
		}
	}
	// 提问自己就放不下：都截短，每一轮的提问和回答都有内容。
	n := 0
	for i, p := range foldParts(append(many(9, round{question: word(4000, ""), answer: word(4000, "")}), round{question: "短完", answer: "好"})) {
		ask, answer, _ := strings.Cut(p, "\nAI：")
		if n += len([]rune(p)) + 2; i < 9 && (len([]rune(ask)) < 1500 || len([]rune(answer)) < 500) || i == 9 && p != "用户：短完\nAI：好" {
			t.Errorf("第 %d 轮：提问 %d 字，回答 %d 字", i, len([]rune(ask)), len([]rune(answer)))
		}
	}
	if n > foldInput {
		t.Errorf("都很长时合计 %d 字", n)
	}
}

// 知识库没有对本人开放公网：对话可能用公网模型时，不带知识库的问答，引用的、摘要里的也不带。
func TestKBNotPublic(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	e.tenRounds(t)
	outside := newModel(t, says("概要"))
	pub := e.vendor(t, outside)
	inside := newModel(t, says("概要"))
	e.at(t, first, inside, "")
	public, private := ref{pub, "chat"}.id(), ref{first, "big"}.id()
	e.setRoute(t, "chat", public, private, `,"public_scope":"all"`)
	e.setRoute(t, "kb", private, "", `,"public_scope":"depts","public_dept_ids":[4]`)
	ask := func(q string) {
		t.Helper()
		if err := e.ask(t, conv, q); err != nil {
			t.Fatal(err)
		}
		e.frames.until(t, "消息")
		e.idle(t)
	}
	e.rows(t, conv, append([]string{"问1", "库1:内部办法", "引2:", "答3:"}, turns(16)[4:]...)...)

	// 公网总开关关着：只会用内网模型，照样带；摘要里也有。
	ask("甲")
	if got := sent(t, inside); !strings.Contains(got, "问1/AI：库1:内部办法") || !strings.Contains(got, "（引用：库1:内部办法）引2:") {
		t.Errorf("内网的摘要 = %q", got)
	}
	sent(t, inside)

	// 开了：存着的摘要里有，不用它，重做的里面没有；引用的也不带。
	e.setPublic(t, true)
	ask("乙")
	if got := sent(t, outside); !strings.HasPrefix(got, "><对话>/用户：引2:/AI：答3:/") || strings.Contains(got, "问1/") || strings.Contains(got, "内部办法") || strings.Contains(got, "甲") {
		t.Errorf("公网的摘要 = %q", got)
	}
	if got := sent(t, outside); strings.Contains(got, "内部办法") || strings.Contains(got, "甲") { // 问甲时带着知识库的问答
		t.Errorf("发往公网 = %q", got)
	}
	// 两份摘要分开存：轮流用两边的模型，都不用再摘要；用内网模型时还带着知识库的。
	e.setPublic(t, false)
	ask("内")
	if got := sent(t, inside); !strings.Contains(got, "只供参考") || len(inside.got) != 0 {
		t.Errorf("又用内网模型 = %q", got)
	}
	if v := e.kv.text[summaryKey(conv, false)]; !strings.Contains(v, `"kb":true`) {
		t.Errorf("平常的那份 = %s", v)
	}
	e.setPublic(t, true)
	ask("外")
	if got := sent(t, outside); !strings.Contains(got, "只供参考") || len(outside.got) != 0 || strings.Contains(got, ">内/") {
		t.Errorf("又用公网模型 = %q", got)
	}
	e.rows(t, conv, "整理成表格", "整41:内部办法的表", "问x", "库43:内部办法", "引2:")
	ask("丙")
	if got := sent(t, outside); strings.Contains(got, "内部办法") || strings.Contains(got, "问x") || strings.Contains(got, "表格") || !strings.HasSuffix(got, ">引2://丙") {
		t.Errorf("新的知识库问答也发往公网 = %q", got)
	}

	// 知识库也对本人开放：照常带，用的是平常的那份摘要，它落后了，先补上。
	e.setRoute(t, "kb", private, "", `,"public_scope":"all"`)
	ask("丁")
	sent(t, outside)
	if got := sent(t, outside); !strings.Contains(got, ">问x<库43:内部办法>（引用") {
		t.Errorf("都开放了 = %q", got)
	}
	// 拼好以后、发出以前才收回的：改用内网模型。
	e.setRoute(t, "kb", private, "", `,"public_scope":"depts","public_dept_ids":[4]`)
	err := e.svc.Run(t.Context(), Call{UserID: li, Feature: "chat", Messages: []Message{{"user", "问"}}, in: taint{kb: true}}, Sink{Queued: func(int) {}, Start: func(protocol.AIModelUsed, taint) {}, Text: func(string) {}})
	if err != nil || len(outside.got) != 0 || sent(t, inside) != ">问" {
		t.Errorf("才收回的：%v，发往公网 %d 次", err, len(outside.got))
	}
}

// newCopiesEnv 里 AI 对话首选公网、备选内网，知识库没有开放公网。more 再写 n 轮，第一轮的回答是 answer；
// ask 问一句，核对两边各发了几次，返回平常的那份摘要。
func newCopiesEnv(t *testing.T) (e *env, conv int64, inside, outside *fakeModel, more func(int, string) []im.MsgID, ask func(string, bool, string) string) {
	t.Helper()
	e, conv, first, _ := newTaskEnv(t)
	e.tenRounds(t)
	inside, outside = newModel(t, says("内概要")), newModel(t, says("外概要"))
	pub := e.vendor(t, outside)
	e.at(t, first, inside, "")
	private := ref{first, "big"}.id()
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), private, `,"public_scope":"all"`)
	e.setRoute(t, "kb", private, "", `,"allow_public":false`)
	more = func(n int, answer string) []im.MsgID {
		t.Helper()
		var seq int
		if err := e.conn.QueryRow("SELECT max_seq FROM conversations WHERE id = ?", conv).Scan(&seq); err != nil {
			t.Fatal(err)
		}
		var list []string
		for range n {
			list = append(list, "问", fmt.Sprintf("%s%d:", answer, seq+1))
			seq, answer = seq+2, "答"
		}
		return e.rows(t, conv, list...)
	}
	ask = func(what string, public bool, want string) string {
		t.Helper()
		e.setPublic(t, public)
		in, out := len(inside.got), len(outside.got)
		if err := e.ask(t, conv, what); err != nil {
			t.Fatal(err)
		}
		e.frames.until(t, "消息")
		e.idle(t)
		if got := fmt.Sprintf("内%d外%d", len(inside.got)-in, len(outside.got)-out); got != want {
			t.Errorf("%s：%s，应为 %s", what, got, want)
		}
		return e.kv.text[summaryKey(conv, false)]
	}
	return e, conv, inside, outside, more, ask
}

// 对话的摘要有两份：平常的一份，跳过了知识库问答的另存一份。
func TestSummaryCopies(t *testing.T) {
	_, _, inside, _, more, ask := newCopiesEnv(t)
	more(16, "答")
	main := ask("先摘要再回答", false, "内2外0")
	ask("平常的那份里没有知识库，照用", true, "内0外1")
	more(16, "库")
	if got := ask("跳过了知识库，另存", true, "内0外2"); got != main {
		t.Errorf("改了平常的那份：%s", got)
	}
	ask("另存的更新，用它", true, "内0外1")
	more(8, "答")
	if got := ask("接着另存的往下并", true, "内0外2"); got != main {
		t.Errorf("往下并时改了平常的那份：%s", got)
	}
	for len(inside.got) > 0 {
		<-inside.got
	}
	if got := ask("平常的那份补上知识库的", false, "内2外0"); !strings.Contains(got, `"kb":true`) {
		t.Errorf("补上以后 = %s", got)
	}
	if got := sent(t, inside); !strings.HasPrefix(got, "><对话>/更早的摘要：内概要//用户：问/AI：答") { // 还读得到的看原文
		t.Errorf("补上时用了另存的 = %q", got)
	}
	more(8, "答")
	if got := ask("再往下并", false, "内2外0"); !strings.Contains(got, `"kb":true`) {
		t.Errorf("再往下并以后 = %s", got)
	}
}

// 用公网模型聊了很久再换回内网：平常的那份没有或者太旧，更早的内容从另存的那份接上。
func TestSummaryJoin(t *testing.T) {
	last := func(m *fakeModel, n int) (got string) { // 最近 n 次收到的
		for len(m.got) > n {
			<-m.got
		}
		for len(m.got) > 0 {
			got += sent(t, m)
		}
		return got
	}
	t.Run("跳过的知识库问答还读得到", func(t *testing.T) {
		_, _, inside, outside, more, ask := newCopiesEnv(t)
		more(60, "库")
		ask("公网", true, "内0外2")
		more(20, "答")
		more(50, "库") // 163 是知识库的问答
		ask("接着聊", true, "内0外2")
		main := ask("换回内网", false, "内2外0") // 只多了一轮，为了知识库的这一轮也要摘要
		if got := last(inside, 2); !strings.HasPrefix(got, "><对话>/更早的摘要：外概要//用户：问/AI：库163:/</对话>>") || !strings.Contains(got, "只供参考）/内概要/") || strings.Count(got, "答") != 10 {
			t.Errorf("换回内网 = %q", got)
		}
		if !strings.Contains(main, `"kb":true`) {
			t.Errorf("平常的那份 = %s", main)
		}
		if got := ask("平常的那份接上了，照用", false, "内1外0"); got != main {
			t.Errorf("又改了平常的那份：%s", got)
		}
		ask("再用公网", true, "内0外1")
		if got := last(outside, 1); !strings.Contains(got, "只供参考）/外概要/") || strings.Contains(got, "库") {
			t.Errorf("再用公网 = %q", got)
		}
	})
	t.Run("没有要补的", func(t *testing.T) {
		_, _, inside, _, more, ask := newCopiesEnv(t)
		more(60, "库")
		ask("公网", true, "内0外2")
		more(110, "答")
		ask("接着聊", true, "内0外2")
		if main := ask("换回内网", false, "内1外0"); main != "" || !strings.Contains(last(inside, 1), "只供参考）/外概要/") {
			t.Errorf("没有用另存的，平常的那份 = %q", main)
		}
		more(5, "答")
		if main := ask("攒够了", false, "内2外0"); !strings.Contains(last(inside, 2), "更早的摘要：外概要//") || !strings.Contains(main, `"first":3,`) {
			t.Errorf("没有接着另存的，平常的那份 = %q", main)
		}
	})
	t.Run("都读得到", func(t *testing.T) {
		e, conv, inside, _, more, ask := newCopiesEnv(t)
		more(16, "库")
		ask("公网", true, "内0外2")
		e.exec(t, "DELETE FROM messages WHERE conv_id = ? AND seq < 3", conv) // 过了保留期
		more(6, "答")
		if ask("换回内网", false, "内2外0"); strings.Contains(last(inside, 2), "更早的摘要") {
			t.Error("还读得到原文，却用了另存的")
		}
	})
	t.Run("平常的那份停在前面", func(t *testing.T) {
		_, _, inside, _, more, ask := newCopiesEnv(t)
		more(16, "库")
		ask("内网", false, "内2外0")
		more(90, "答")
		more(20, "库")
		ask("公网", true, "内0外2")
		if main := ask("换回内网", false, "内2外0"); !strings.Contains(last(inside, 2), "更早的摘要：内概要//外概要//用户：问/AI：库") || !strings.Contains(main, `"first":1,`) {
			t.Errorf("没有接上，平常的那份 = %q", main)
		}
	})
	t.Run("先重新生成较早的提问", func(t *testing.T) {
		e, conv, inside, _, more, ask := newCopiesEnv(t)
		more(60, "库")
		ask("公网", true, "内0外2")
		ids := more(60, "答")
		ask("接着聊", true, "内0外2")
		e.setPublic(t, false)
		e.call(t, li, "POST", "/api/v1/ai/chat/regenerate", fmt.Sprintf(`{"msg_id":%q}`, ids[89]), 200, nil) // 前面有 200 条以上
		e.frames.until(t, "消息")
		e.idle(t)
		if got := e.kv.text[summaryKey(conv, false)]; got != "" {
			t.Errorf("存下了缺更早内容的 = %s", got)
		}
		more(20, "答")
		if ask("换回内网", false, "内2外0"); !strings.Contains(last(inside, 2), "更早的摘要：外概要//") {
			t.Error("更早的内容丢了")
		}
	})
	t.Run("跳过的在另存的开头以前", func(t *testing.T) {
		_, _, _, _, more, ask := newCopiesEnv(t)
		more(40, "答")
		more(1, "库")
		more(1, "库") // 81、83 是知识库的问答，提问前最近 200 条从 81 开始
		more(98, "答")
		ask("公网", true, "内0外2")
		if main := ask("换回内网", false, "内2外0"); !strings.Contains(main, `"first":83,`) {
			t.Errorf("平常的那份 = %s", main)
		}
	})
	t.Run("另存的是按敏感内容写的", func(t *testing.T) {
		e, conv, inside, _, more, ask := newCopiesEnv(t)
		e.words(t, `"代号"`)
		more(1, "代号")
		more(60, "库")
		ask("公网", true, "内2外0")
		more(110, "答")
		ask("接着聊", true, "内2外0")
		// 这一轮的回答也有标记，撤回了才只剩摘要里的；开放以后改用平常的那份，它还没有。
		e.recall(t, conv, 345)
		e.exec(t, "UPDATE ai_routes SET allow_public = TRUE, public_scope = 'all' WHERE feature = 'kb'")
		if ask("开放知识库", true, "内1外0"); !strings.Contains(last(inside, 1), "只供参考）/内概要/") {
			t.Error("没有接上另存的")
		}
	})
}

// 重新生成较早的提问，不改另存的那份摘要。
func TestRegenerateCopies(t *testing.T) {
	for name, before := range map[string]int{"平常的那份没有": 0, "平常的那份停在前面": 16} {
		t.Run(name, func(t *testing.T) {
			e, conv, _, _, more, ask := newCopiesEnv(t)
			if before > 0 {
				more(before, "答")
				ask("内网", false, "内2外0")
			}
			ids := more(60, "库")
			main := ask("公网", true, "内0外2")
			saved := e.kv.text[summaryKey(conv, true)]
			e.call(t, li, "POST", "/api/v1/ai/chat/regenerate", fmt.Sprintf(`{"msg_id":%q}`, ids[73]), 200, nil)
			e.frames.until(t, "消息")
			e.idle(t)
			if got := e.kv.text[summaryKey(conv, true)]; saved == "" || got != saved || e.kv.text[summaryKey(conv, false)] != main || (main == "") != (before == 0) {
				t.Errorf("另存的从 %s 变成 %s，平常的 %q", saved, got, main)
			}
		})
	}
}

// 摘要最多用五分之一的时间，回答用剩下的；排到了、正在摘要时不再带排队的位置。
func TestSummaryTime(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	e.tenRounds(t)
	limits := watchLimits(e)
	e.at(t, first, newModel(t, starts("概"), says("答")), `,"max_concurrency":1`)
	e.svc.longest = 5 * time.Second
	e.rows(t, conv, turns(15)...)
	if err := e.ask(t, conv, "乙"); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "消息 app 答")
	e.idle(t)
	// 摘要到了期限才停，回答的期限从那以后算，所以至少再晚 4 秒；不扣的话剩下的会超过 4 秒。
	if len(limits.at) != 2 || limits.left[0] > time.Second || limits.left[1] > 4*time.Second || limits.at[1].Sub(limits.at[0]) < 4*time.Second {
		t.Errorf("期限 = %v，还剩 %v", limits.at, limits.left)
	}

	e.svc.longest = generateMax
	delete(e.kv.text, summaryKey(conv, false)+":pause") // 摘要没做成会歇一会儿再试
	looked := make(chan struct{})
	e.at(t, first, newModel(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-looked:
		case <-r.Context().Done():
		}
		says("概")(w, r)
	}, says("答")), `,"max_concurrency":1`)
	e.svc.pool.take(first, 1)
	if err := e.ask(t, conv, "甲"); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "排1")
	e.svc.pool.release(first)
	e.frames.until(t, "排0")
	var v protocol.AITask
	if e.call(t, li, "GET", "/api/v1/ai/tasks/"+e.frames.last, "", 200, &v); v.State != "queued" || v.QueuePos != 0 {
		t.Errorf("正在摘要 = %+v", v)
	}
	close(looked)
	e.frames.until(t, "消息 app 答")
	e.idle(t)
}

func TestRegenerate(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	e.tenRounds(t)
	model := newModel(t, says("重答"))
	e.at(t, first, model, "")
	ids := e.rows(t, conv, append(turns(16), "问33")...)
	regen := func(uid int64, body string, want any) (v protocol.AITaskStarted) {
		t.Helper()
		e.call(t, uid, "POST", "/api/v1/ai/chat/regenerate", body, want, &v)
		return v
	}
	msg := func(n int) string { return `{"msg_id":"` + ids[n].String() + `"}` }
	v := regen(li, msg(33), 200)
	if got := e.frames.until(t, "消息"); v.State != "queued" || v.TaskID != e.frames.last || !strings.HasSuffix(got, "21 消息 app 重答") {
		t.Errorf("重新生成 = %+v %q", v, got)
	}
	e.idle(t)
	if got := e.last(t, conv); got != "34 app 重答 done big false 33" {
		t.Errorf("新的回答 = %q", got)
	}
	sent(t, model) // 摘要
	sent(t, model)
	saved := e.kv.text[summaryKey(conv, false)]
	// 较早的提问：只带它之前的内容；存着的摘要在它以后，不用也不改。
	regen(li, msg(5), 200)
	e.idle(t)
	if got := sent(t, model); got != ">问1<答1:>问3<答3:>问5" || saved == "" || e.kv.text[summaryKey(conv, false)] != saved {
		t.Errorf("较早的提问，发出 %q，存着 %q", got, e.kv.text[summaryKey(conv, false)])
	}
	e.recall(t, conv, 7)
	regen(li, msg(7), "not_found null")
	regen(li, msg(2), "not_found null") // 是回答
	regen(wang, msg(5), "not_found null")
	regen(li, `{"msg_id":"x"}`, "not_found null")
	regen(li, `{}`, `invalid_request {"fields":{"msg_id":"required"}}`)
	regen(li, strings.Replace(msg(5), "}", `,"feature":"summary"}`, 1), `invalid_request {"fields":{"feature":"invalid"}}`)
	regen(li, strings.Replace(msg(5), "}", `,"model_id":"9:x"}`, 1), `ai_model_not_allowed {"model_id":"9:x"}`)
	e.idle(t)
	e.frames.deny = true
	regen(li, msg(5), `rate_limited {"retry_after":2}`)
}
