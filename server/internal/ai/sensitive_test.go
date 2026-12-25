package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/search"
)

// newSensitiveEnv 四项能力都首选公网、备选内网，敏感词是“代号”。outside、inside 是两边的模型。
func newSensitiveEnv(t *testing.T) (e *groupEnv, outside, inside *fakeModel, route func(primary, fallback string)) {
	t.Helper()
	e = newGroupEnv(t)
	outside, inside = newModel(t, says("外")), newModel(t, says("内"))
	pub := e.vendor(t, outside)
	e.at(t, e.first, inside, "")
	e.svc.SetKB(&fakeFinder{found: []search.Passage{{Entry: 1, FileID: 11, SpaceID: 7, File: "差旅.pdf", Space: "财务", Text: "住宿费分档。", Snippet: "住宿费分档。"}}}, e.talk)
	names := map[string]string{"外": ref{pub, "chat"}.id(), "内": ref{e.first, "big"}.id()}
	route = func(primary, fallback string) {
		t.Helper()
		for _, f := range []string{"chat", "kb", "summary", "writing"} {
			e.setRoute(t, f, names[primary], names[fallback], `,"public_scope":"all"`)
		}
	}
	route("外", "内")
	e.setPublic(t, true)
	e.words(t, `"代号"`)
	return e, outside, inside, route
}

func (e *groupEnv) send(t *testing.T, conv int64, text string) string {
	t.Helper()
	content, _ := json.Marshal(protocol.TextContent{Text: text})
	_, err := e.talk.Send(t.Context(), gateway.Identity{UserID: li, DeviceID: "dv_1"},
		protocol.MsgSendRequest{ID: im.NewMsgID(time.Now()).String(), ConvID: conv, Kind: protocol.MsgKindText, Content: content}, nil)
	if x := asError(err); x != nil {
		return x.Body.Code
	} else if err != nil {
		t.Fatal(err)
	}
	return ""
}

// 每个入口都先看用户写的内容：有内网模型的马上用它，不去公网模型那里排队；没有的当场拒绝，提问不写入对话。
func TestSensitiveEntries(t *testing.T) {
	e, outside, inside, route := newSensitiveEnv(t)
	conv := e.chat(t, li)
	old := e.rows(t, conv, "以前问的代号", "答1:")[1].String()
	e.add(t, "user", li, "text", "几点开会", "")
	// 写回复的人的名字也算。
	e.words(t, `"周敏"`)
	e.write(t, boss, fmt.Sprintf(`{"scene":"chat","action":"reply","conv_id":%d}`, e.conv), 200)
	e.frames.until(t, "done")
	e.idle(t)
	if len(inside.got) != 1 || len(outside.got) != 0 {
		t.Fatalf("名字里有：内网 %d 次，公网 %d 次", len(inside.got), len(outside.got))
	}
	<-inside.got
	e.words(t, `"代号"`)
	post := func(path, body string) func(want any) {
		return func(want any) { e.call(t, li, "POST", "/api/v1/ai/"+path, body, want, nil) }
	}
	entries := map[string]func(want any){
		"对话": func(want any) {
			if got := e.send(t, conv, "代号是什么"); want == 200 && got != "" || want != 200 && got != protocol.CodeAISensitiveBlocked {
				t.Errorf("对话 = %q", got)
			}
		},
		"群里": func(want any) {
			e.say(t, li, `{"text":"@AI 助手 代号","mention_apps":[1]}`)
			if want != 200 {
				e.frames.until(t, "21 不能回答 ai_sensitive_blocked")
			}
		},
		"知识库": func(want any) {
			post("kb/ask", fmt.Sprintf(`{"conv_id":%d,"msg_id":%q,"question":"代号"}`, conv, im.NewMsgID(time.Now())))(want)
		},
		"问文件":      post("kb/ask", `{"file_id":11,"question":"代号"}`),
		"润色":       post("writing", `{"scene":"chat","action":"polish","text":"代号"}`),
		"润色的要求":    post("writing", `{"scene":"chat","action":"polish","text":"开会","instruction":"提到代号"}`),
		"回复的草稿":    post("writing", fmt.Sprintf(`{"scene":"chat","action":"reply","conv_id":%d,"text":"代号"}`, e.conv)),
		"回复的要求":    post("writing", fmt.Sprintf(`{"scene":"chat","action":"reply","conv_id":%d,"instruction":"提到代号"}`, e.conv)),
		"重新生成":     post("chat/regenerate", `{"msg_id":"`+old+`"}`),
		"按知识库重新生成": post("chat/regenerate", `{"msg_id":"`+old+`","feature":"kb"}`),
	}
	pub := e.provider(t, "Busy", "public", "chat") // 公网的正忙，要排队
	e.exec(t, "UPDATE ai_providers SET max_concurrency = 1, base_url = ? WHERE id = ?", outside.URL, pub)
	for _, f := range []string{"chat", "kb", "summary", "writing"} {
		e.setRoute(t, f, ref{pub, "chat"}.id(), ref{e.first, "big"}.id(), `,"public_scope":"all"`)
	}
	e.svc.pool.take(pub, 1)
	for name, ask := range entries {
		ask(200)
		if got := e.frames.until(t, "done"); strings.Contains(got, "排") {
			t.Errorf("%s，推送 = %q", name, got)
		}
		e.idle(t)
		if len(inside.got) != 1 {
			t.Errorf("%s，内网收到 %d 次", name, len(inside.got))
		} else {
			<-inside.got
		}
	}

	route("外", "")
	before := e.last(t, conv)
	for _, ask := range entries {
		ask("ai_sensitive_blocked null")
	}
	e.idle(t)
	if after := e.last(t, conv); after != before || len(outside.got) != 0 {
		t.Errorf("对话里多了 %q，公网收到 %d 次", after, len(outside.got))
	}
}

// 按有敏感词的内容写成的摘要，里面没有那个词也不发往公网。
func TestSensitiveSummary(t *testing.T) {
	e, outside, inside, route := newSensitiveEnv(t)
	e.tenRounds(t)
	ask := func(conv int64, q, want string) {
		t.Helper()
		in, out := len(inside.got), len(outside.got)
		if got := e.send(t, conv, q); got != "" {
			t.Fatal(got)
		}
		e.frames.until(t, "消息 app")
		e.idle(t)
		if got := fmt.Sprintf("内%d外%d", len(inside.got)-in, len(outside.got)-out); got != want {
			t.Errorf("%s = %s，应该是 %s", q, got, want)
		}
	}
	rounds := func(first string) int64 {
		t.Helper()
		conv := e.chat(t, li)
		e.rows(t, conv, append([]string{first, "答1:"}, turns(15)[2:]...)...)
		return conv
	}
	conv := rounds("代号甲的报价三百万")
	ask(conv, "做摘要的这次", "内2外0")
	ask(conv, "接着用摘要", "内1外0")
	ask(rounds(strings.Repeat("长", foldInput)+"代号"), "词在截掉的那一段里", "内2外0")
	// 后来没有内网模型了：不带摘要，还能接着问。
	route("内", "外")
	conv = rounds("代号甲的报价三百万")
	ask(conv, "首选是内网", "内2外0")
	route("外", "")
	ask(conv, "只有公网", "内0外1")
	route("外", "内")
	e.rows(t, conv, slices.Repeat([]string{"后来又问", "再问"}, 13)...) // 又攒了十几轮，里面都没有：并着原来的摘要重做，还算命中
	ask(conv, "重做摘要", "内2外0")
	for len(outside.got) > 0 {
		if r := <-outside.got; strings.Contains(fmt.Sprint(r.Messages), "摘要，只供参考") {
			t.Errorf("摘要发往了公网 %q", r.Messages)
		}
	}
	route("外", "内")

	// 公网关着时做的，开了以后也一样；提问截短以后看不到的也算。
	e.setPublic(t, false)
	conv = rounds(strings.Repeat("长", foldInput) + "代号")
	ask(conv, "关着时做摘要", "内2外0")
	e.setPublic(t, true)
	ask(conv, "开了以后", "内1外0")

	// 做完摘要以后才加的词：重新做。
	conv = rounds("甲方报价三百万")
	ask(conv, "还没有这个词", "内0外2")
	ask(conv, "接着用", "内0外1")
	e.words(t, `"代号","甲方"`)
	ask(conv, "加了词", "内2外0")
}

// 分段总结里有一段命中，后面各段和合并都不用公网；合并时内网出错也不换成公网。
func TestSensitiveParts(t *testing.T) {
	e, outside, inside, route := newSensitiveEnv(t)
	e.bulk(t, 1000, func(i int) string { return fmt.Sprintf("第%d条%s", i, map[bool]string{true: "代号"}[i == 6]) })
	task := e.summarize(t, boss, "unread", 200)
	e.frames.until(t, " unread ")
	e.idle(t)
	var v protocol.AITask
	if e.call(t, boss, "GET", task, "", 200, &v); len(inside.got) != 3 || len(outside.got) != 0 || !v.AI.Model.SensitiveRerouted || v.AI.Model.IsPublic {
		t.Errorf("内网 %d 次，公网 %d 次，%+v", len(inside.got), len(outside.got), v.AI.Model)
	}
	// 命中的在后面一段：前一段用过公网，结果标公网，也记着是按敏感内容写的。
	e.exec(t, "UPDATE messages SET content_text = '改了' WHERE conv_id = ? AND content_text LIKE '%代号%'", e.conv)
	e.exec(t, "UPDATE messages SET content_text = '代号' WHERE conv_id = ? AND seq = (SELECT s FROM (SELECT MAX(seq) AS s FROM messages WHERE conv_id = ?) x)", e.conv, e.conv)
	task = e.summarize(t, boss, "unread", 200)
	e.frames.until(t, " unread ")
	e.idle(t)
	if e.call(t, boss, "GET", task, "", 200, &v); len(outside.got) != 1 || !v.AI.Model.IsPublic || !v.AI.Sensitive {
		t.Errorf("在后面一段：公网 %d 次，%+v", len(outside.got), v.AI)
	}
	<-outside.got
	route("内", "外")
	e.at(t, e.first, newModel(t, says("一"), says("二"), status4(http.StatusInternalServerError, "")), "")
	e.summarize(t, boss, "unread", 200)
	e.frames.until(t, "error 0 ai_unavailable")
	e.idle(t)
	if len(outside.got) != 0 {
		t.Errorf("合并时换成了公网：%d 次", len(outside.got))
	}
}

// 内网模型按敏感内容写的回答，里面没有那个词，也不随上下文发往公网。
func TestSensitiveAnswers(t *testing.T) {
	e, outside, inside, _ := newSensitiveEnv(t)
	check := func(what string, asked func(), done string, want string) {
		t.Helper()
		in, out := len(inside.got), len(outside.got)
		asked()
		e.frames.until(t, done)
		e.idle(t)
		if got := fmt.Sprintf("内%d外%d", len(inside.got)-in, len(outside.got)-out); got != want {
			t.Errorf("%s = %s，应该是 %s", what, got, want)
		}
	}
	chat := func(want string, list ...string) {
		t.Helper()
		conv := e.chat(t, li)
		e.rows(t, conv, list...)
		check(strings.Join(list, " "), func() { e.send(t, conv, "换算成美元") }, "消息 app", want)
	}
	chat("内0外1", "报价多少", "答1:三百万")
	chat("内1外0", "报价多少", "密1:三百万")
	chat("内1外0", "报价多少", "密1:三百万", "引2:", "答1:又问了一遍") // 引用的
	chat("内0外1", "报价多少", "密1:三百万", "答1:又问了一遍")        // 只看最新的回答
	chat("内0外1", "报价多少", "库1:三百万")
	e.tenRounds(t)
	chat("内2外0", append([]string{"报价多少", "密1:三百万"}, turns(15)[2:]...)...) // 并进了摘要
	e.words(t, `"代号","摘录"`)
	chat("内1外0", "报价多少", "库1:三百万") // 出处里有

	// 群里：下一次提问、总结、回复建议都带着它。
	e.words(t, `"代号"`)
	group := func(want string) {
		t.Helper()
		check("群里提问", func() { e.say(t, li, `{"text":"@AI 助手 换算","mention_apps":[1]}`) }, "消息 app", want)
		check("总结", func() { e.summarize(t, wang, "today", 200) }, " today ", want)
		check("回复建议", func() {
			e.write(t, li, fmt.Sprintf(`{"scene":"chat","action":"reply","conv_id":%d}`, e.conv), 200)
		}, "done", want)
	}
	e.add(t, "user", boss, "text", "一", "")
	e.add(t, "user", boss, "text", "二", "")
	group("内0外1")
	e.written(t, "三百万", &protocol.AIMessageMeta{Feature: "chat", Model: protocol.AIModelUsed{SensitiveRerouted: true}})
	group("内1外0")
}

// written 在群里放一条 AI 写的内容。
func (e *groupEnv) written(t *testing.T, text string, meta *protocol.AIMessageMeta) im.MsgID {
	t.Helper()
	content, _ := json.Marshal(protocol.MarkdownContent{Text: text})
	m := im.Message{ConvID: e.conv, ID: im.NewMsgID(time.Now()), SenderKind: protocol.SenderApp, SenderID: protocol.AppIDAIAssistant, Kind: protocol.MsgKindMarkdown,
		Content: content, ContentText: text, Origin: protocol.MsgOriginOnline, AI: meta}
	if _, _, err := e.chats.Append(t.Context(), m, nil, func(m *im.Message) { m.CreatedAt = t0 }); err != nil {
		t.Fatal(err)
	}
	return m.ID
}

// 群里引用了有标记的，它已经不在最近 20 条里：同样只给内网模型，没有内网模型时不带引用。
func TestMarkedQuote(t *testing.T) {
	t.Run("有标记", func(t *testing.T) { markedQuote(t, "三百万", true) })
	t.Run("正文里有词", func(t *testing.T) { markedQuote(t, "代号，三百万", false) })
}

func markedQuote(t *testing.T, text string, marked bool) {
	t.Helper()
	e, outside, inside, _ := newSensitiveEnv(t)
	id := e.written(t, text, &protocol.AIMessageMeta{Feature: "chat", Sensitive: marked})
	for range groupLines {
		e.add(t, "user", li, "text", "几点开会", "")
	}
	ask := func() string {
		t.Helper()
		e.say(t, li, `{"text":"@AI 助手 换算","mention_apps":[1],"quote":{"msg_id":"`+id.String()+`"}}`)
		e.frames.until(t, "消息 app")
		e.idle(t)
		return fmt.Sprintf("内%d外%d", len(inside.got), len(outside.got))
	}
	if got := ask(); got != "内1外0" {
		t.Errorf("引用的 = %s", got)
	}
	e.exec(t, "UPDATE ai_providers SET enabled = FALSE WHERE id = ?", e.first)
	if got := ask(); got != "内1外1" {
		t.Fatalf("没有内网模型 = %s", got)
	}
	if got := sent(t, outside); strings.Contains(got, "三百万") || strings.Contains(got, "<引用>") {
		t.Errorf("发往公网 = %q", got)
	}
}

// asks 依次在群里提问、总结、要回复建议，返回两边的模型各收到几次、公网收到的全部内容。
func (e *groupEnv) asks(t *testing.T, outside, inside *fakeModel) (count, public string) {
	t.Helper()
	for _, f := range []struct {
		ask  func()
		done string
	}{
		{func() { e.say(t, li, `{"text":"@AI 助手 换算","mention_apps":[1]}`) }, "消息 app"},
		{func() { e.summarize(t, wang, "today", 200) }, " today "},
		{func() {
			e.write(t, li, fmt.Sprintf(`{"scene":"chat","action":"reply","conv_id":%d}`, e.conv), 200)
		}, "done"},
	} {
		in, out := len(inside.got), len(outside.got)
		f.ask()
		e.frames.until(t, f.done)
		e.idle(t)
		count += fmt.Sprintf("内%d外%d ", len(inside.got)-in, len(outside.got)-out)
	}
	for len(outside.got) > 0 {
		public += sent(t, outside)
	}
	return count, public
}

// 内容命中了，公网备选用不上：等内网首选时不给它留时间。
func TestSensitiveWait(t *testing.T) {
	e, outside, _, route := newSensitiveEnv(t)
	route("内", "外")
	e.bulk(t, 600, func(i int) string { return fmt.Sprintf("第%d条，代号甲", i) })
	e.svc.longest = 2500 * time.Millisecond
	e.at(t, e.first, newModel(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(1200 * time.Millisecond) // 过了第一段时限的一半
		says("内")(w, r)
	}, says("内")), "")
	e.summarize(t, boss, "unread", 200)
	if got := e.frames.until(t, " unread "); !strings.Contains(got, " done unread ") || len(outside.got) != 0 {
		t.Errorf("公网 %d 次，%q", len(outside.got), got)
	}
	e.idle(t)
}

// 写的时候内容命中过，不管当时为什么用内网模型，以后带上它都不发往公网。
func TestSensitiveMark(t *testing.T) {
	e, outside, inside, route := newSensitiveEnv(t)
	var pub int64
	if err := e.conn.QueryRow("SELECT id FROM ai_providers WHERE kind = 'public'").Scan(&pub); err != nil {
		t.Fatal(err)
	}
	in, out := ref{e.first, "big"}.id(), ref{pub, "chat"}.id()
	next := func(name string, ask func(), done string) {
		t.Helper()
		was := len(outside.got)
		ask()
		e.frames.until(t, done)
		e.idle(t)
		if len(outside.got) != was {
			t.Errorf("%s：发往了公网 %q", name, sent(t, outside))
		}
	}
	// 知识库首选内网，摘录里没有这个词，回答也没有写编号。
	e.setRoute(t, "kb", in, out, `,"public_scope":"all"`)
	e.svc.SetKB(&fakeFinder{found: []search.Passage{{Entry: 1, FileID: 11, SpaceID: 7, File: "报价.pdf", Space: "财务", Text: "报价三百万，代号甲。", Snippet: "报价三百万"}}}, e.talk)
	conv := e.chat(t, li)
	next("知识库", func() {
		e.call(t, li, "POST", "/api/v1/ai/kb/ask", fmt.Sprintf(`{"conv_id":%d,"msg_id":%q,"question":"报价多少"}`, conv, im.NewMsgID(time.Now())), 200, nil)
	}, "消息 app")
	next("接着问", func() { e.send(t, conv, "换算成美元") }, "消息 app")

	// 总结首选内网、没有对本人开放、总开关关着时写的，转发到群里以后。
	e.add(t, "user", li, "text", "代号甲报价三百万", "")
	written := func(name string) {
		t.Helper()
		var v protocol.AITask
		task := ""
		next(name, func() { task = e.summarize(t, boss, "today", 200) }, " today ")
		e.call(t, boss, "GET", task, "", 200, &v)
		if v.AI == nil || !v.AI.Sensitive || v.AI.Model.SensitiveRerouted {
			t.Errorf("%s = %+v", name, v.AI)
		}
	}
	e.setRoute(t, "summary", in, out, `,"public_scope":"all"`)
	written("首选内网")
	e.setRoute(t, "summary", out, in, `,"allow_public":false`)
	written("没有对本人开放")
	route("外", "内")
	e.setPublic(t, false)
	written("总开关关着")
	e.setPublic(t, true)
	e.exec(t, "DELETE FROM messages WHERE conv_id = ?", e.conv)
	e.add(t, "user", li, "text", "几点开会", "")
	if got, _ := e.asks(t, outside, inside); got != "内0外1 内0外1 内0外1 " {
		t.Errorf("没有的 = %s", got)
	}
	e.written(t, "报价三百万", &protocol.AIMessageMeta{Feature: "summary", Forwarded: true, Sensitive: true})
	if got, _ := e.asks(t, outside, inside); got != "内1外0 内1外0 内1外0 " {
		t.Errorf("转发来的 = %s", got)
	}
}

// 没有能用的内网模型时，有标记的不带，照常回答；用户写的里面有词的还是拒绝。
func TestMarkedDropped(t *testing.T) {
	e, outside, inside, route := newSensitiveEnv(t)
	inner := func() { e.setRoute(t, "kb", ref{e.first, "big"}.id(), "", `,"allow_public":false`) }
	inner()
	e.add(t, "user", li, "text", "王强进群以前", "")
	e.add(t, "user", li, "text", "也是", "")
	e.add(t, "user", li, "text", "几点开会", "")
	e.written(t, "三百万", &protocol.AIMessageMeta{Feature: "chat", Sensitive: true})
	e.written(t, "起一个代号，三百万", &protocol.AIMessageMeta{Feature: "chat"}) // 自己写出来的，没有标记
	e.written(t, "内部办法", &protocol.AIMessageMeta{Feature: "kb"})
	e.written(t, "办法的表格", &protocol.AIMessageMeta{Feature: "chat", FromKB: true})
	if got, _ := e.asks(t, outside, inside); got != "内1外0 内1外0 内1外0 " {
		t.Errorf("有内网模型 = %s", got)
	}
	check := func(name, count string) {
		t.Helper()
		got, public := e.asks(t, outside, inside)
		if got != count || strings.Contains(public, "三百万") || strings.Contains(public, "办法") || !strings.Contains(public, "几点开会") {
			t.Errorf("%s = %s，公网收到 %q", name, got, public)
		}
	}
	chat := func(want string, quote int, list ...string) {
		t.Helper()
		conv := e.chat(t, li)
		c := protocol.TextContent{Text: "换算成美元"}
		if ids := e.rows(t, conv, list...); quote > 0 {
			c.Quote = &protocol.MsgQuote{MsgID: ids[quote].String()}
		}
		content, _ := json.Marshal(c)
		if _, err := e.talk.Send(t.Context(), gateway.Identity{UserID: li, DeviceID: "dv_1"},
			protocol.MsgSendRequest{ID: im.NewMsgID(time.Now()).String(), ConvID: conv, Kind: protocol.MsgKindText, Content: content}, nil); err != nil {
			t.Fatal(err)
		}
		e.frames.until(t, map[bool]string{true: "ai_sensitive_blocked", false: "消息 app"}[want == ""])
		e.idle(t)
		if want == "" {
			return
		}
		if got := sent(t, outside); got != want {
			t.Errorf("%q = %q", list, got)
		}
	}
	e.exec(t, "UPDATE ai_providers SET enabled = FALSE WHERE id = ?", e.first)
	check("内网的停用了", "内0外1 内0外1 内0外1 ")
	chat(">几点开会<答3:九点>换算成美元", 0, "报价多少", "密1:三百万", "几点开会", "答3:九点", "引2:", "答5:三百万")
	chat(">换算成美元", 2, "报价多少", "密1:三百万")
	chat(">几点开会<答3:九点>换算成美元", 0, "怎么管理项目", "答1:起一个代号", "几点开会", "答3:九点")
	chat(">换算成美元", 2, "怎么管理项目", "答1:起一个代号")
	chat("", 0, "问代号", "答1:三百万")
	e.setRoute(t, "kb", ref{e.first, "big"}.id(), "", `,"public_scope":"all"`) // 知识库开放了：只去掉有敏感标记的
	chat(">年假几天<库1:五天>换算成美元", 0, "年假几天", "库1:五天", "报价多少", "密3:三百万")
	e.exec(t, "UPDATE ai_providers SET enabled = TRUE WHERE id = ?", e.first)
	route("外", "内")
	inner()
	broken := newModel(t, status4(http.StatusInternalServerError, ""))
	e.at(t, e.first, broken, "")
	check("内网的出错", "内0外1 内0外1 内0外1 ")
	if len(broken.got) == 0 {
		t.Error("没有先试内网模型")
	}
	e.add(t, "user", li, "text", "代号几点开会", "") // 人写的不能去掉，仍然拒绝
	e.say(t, li, `{"text":"@AI 助手 换算","mention_apps":[1]}`)
	e.frames.until(t, "ai_sensitive_blocked")
	e.idle(t)
}

// 知识库没有对本人开放公网时，知识库写的、带着它写的只给内网模型；开放了照常。
func TestKBMarkInGroup(t *testing.T) {
	e, outside, inside, _ := newSensitiveEnv(t)
	in := ref{e.first, "big"}.id()
	e.add(t, "user", li, "text", "王强进群以前", "")
	e.add(t, "user", li, "text", "也是", "")
	for _, meta := range []*protocol.AIMessageMeta{{Feature: "kb"}, {Feature: "chat", FromKB: true}} {
		e.exec(t, "DELETE FROM messages WHERE conv_id = ?", e.conv)
		e.written(t, "内部办法", meta)
		e.setRoute(t, "kb", in, "", `,"allow_public":false`)
		if got, _ := e.asks(t, outside, inside); got != "内1外0 内1外0 内1外0 " {
			t.Errorf("%+v = %s", meta, got)
		}
		e.setRoute(t, "kb", in, "", `,"public_scope":"all"`)
		if got, public := e.asks(t, outside, inside); got != "内0外1 内0外1 内0外1 " || strings.Count(public, "内部办法") != 3 {
			t.Errorf("开放了，%+v = %s，%q", meta, got, public)
		}
	}
	e.setRoute(t, "kb", in, "", `,"allow_public":false`)
	e.exec(t, "UPDATE ai_providers SET enabled = FALSE WHERE id = ?", e.first)
	if got, public := e.asks(t, outside, inside); got != "内0外1 内0外1 内0外1 " || strings.Contains(public, "内部办法") {
		t.Errorf("没有内网模型 = %s，%q", got, public)
	}
}
