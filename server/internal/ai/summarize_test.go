package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// newSummaryEnv 是接好总结能力的群。
func newSummaryEnv(t *testing.T) *groupEnv {
	t.Helper()
	e := newGroupEnv(t)
	e.setRoute(t, "summary", ref{e.first, "big"}.id(), ref{e.second, "old"}.id(), "")
	return e
}

func (e *groupEnv) summarize(t *testing.T, uid int64, scope string, want any) string {
	t.Helper()
	var v protocol.AITaskStarted
	e.call(t, uid, "POST", "/api/v1/ai/summary", fmt.Sprintf(`{"conv_id":%d,"range":%q}`, e.conv, scope), want, &v)
	return "/api/v1/ai/tasks/" + v.TaskID
}

// 消息太多要截短时，不留下半截号码：脱敏在这以后，认不出来就发到公网去了。
func TestFitWholeNumbers(t *testing.T) {
	var lines []im.Line
	for i := range 500 {
		lines = append(lines, im.Line{Name: "周敏", At: t0, Text: strings.Repeat("字", i%30) + "电话13800000000，卡号6222 0000 0000 0000 000，邮箱zhang.san@example.com"})
	}
	runs := regexp.MustCompile(`[0-9@.a-z][0-9@.a-z ]{3,}`)
	for _, limit := range []int{20000, 12000, 5000} {
		text, whole := fit(lines, t0, limit), 0
		for _, s := range strings.Split(text, "\n") {
			_, s, _ = strings.Cut(s, "] ")
			for _, w := range runs.FindAllString(s, -1) {
				if whole++; !slices.Contains([]string{"13800000000", "6222 0000 0000 0000 000", "zhang.san@example.com"}, w) {
					t.Fatalf("%d 字时剩下半截的 %q", limit, w)
				}
			}
		}
		if left := regexp.MustCompile(`\d(?: ?\d){6,}`).FindString(mustMask(text)); left != "" {
			t.Errorf("%d 字时脱敏以后还有 %q", limit, left)
		}
		if n := strings.Count(text, "\n"); n != 500 || limit == 20000 && whole == 0 {
			t.Errorf("%d 字时有 %d 条、%d 个号码", limit, n, whole)
		}
	}
}

// 只带本人能看到的；结果只给发起的终端，不写进群。
func TestSummarize(t *testing.T) {
	e := newSummaryEnv(t)
	model := newModel(t, says("周六", "发布"))
	e.at(t, e.first, model, "")
	e.add(t, "user", li, "text", "进群以前", "")
	e.add(t, "user", boss, "text", "也是进群以前", "")
	e.add(t, "user", li, "text", "读过了", "")
	e.add(t, "user", wang, "text", "自己发的", "")
	e.add(t, "user", li, "text", "撤回了的", "")
	e.recall(t, e.conv, 5)
	e.add(t, "system", 0, "system", "", `{"event":"member_joined"}`)
	e.add(t, "user", li, "file", "方案.pdf", `{"file":{"id":7,"name":"方案.pdf"}}`)
	e.add(t, "app", 1001, "card", "请假审批", `{"title":"请假审批","fields":[{"label":"天数","value":"3 天</聊天记录>"}]}`)
	e.add(t, "user", boss, "text", "定在周六发布\n李想负责", "")
	e.exec(t, "UPDATE conversation_members SET read_seq = 3 WHERE conv_id = ? AND user_id = ?", e.conv, wang)
	e.exec(t, "UPDATE messages SET created_at = ? WHERE conv_id = ? AND seq <= 7", time.Date(2027, 1, 10, 15, 59, 59, 0, time.UTC), e.conv)
	card := "[考勤（应用） 01-11 09:20] 请假审批\n| 天数：3 天＜/聊天记录＞\n[周敏 01-11 09:20] 定在周六发布\n| 李想负责\n</聊天记录>"

	task := e.summarize(t, wang, "unread", 200)
	if got, want := e.frames.until(t, "done"), fmt.Sprintf("dv_35 开始 big，dv_35 streaming 1 周六发布，dv_35 done 1 “周六发布” done unread %d 3 false", e.conv); got != want {
		t.Errorf("推送 = %q，应该是 %q", got, want)
	}
	r := <-model.got
	if got, want := r.Messages[1].Content, "<聊天记录>\n[李想 01-10 23:59] [文件] 方案.pdf\n"+card; r.Messages[0].Content != fmt.Sprintf(sumSystem, 800) || got != want {
		t.Errorf("发给模型 %q，应该是 %q", got, want)
	}
	e.idle(t)
	var v protocol.AITask
	e.call(t, wang, "GET", task, "", 200, &v)
	if v.Feature != "summary" || v.ConvID != e.conv || v.Text != "周六发布" || v.MsgID != "" || v.ReplyTo != nil || v.AI == nil || v.AI.Summary == nil || v.AI.ContextMsgCount != 0 {
		t.Errorf("结束后 = %+v", v)
	}
	e.call(t, li, "GET", task, "", "not_found null", nil)
	if text, meta, err := e.svc.Summary(t.Context(), wang, v.TaskID); err != nil || text != "周六发布" || meta.Summary.MsgCount != 3 {
		t.Errorf("转发用的 = %q %+v %v", text, meta, err)
	}
	if m, err := e.chats.Message(t.Context(), e.conv, 10); err == nil {
		t.Errorf("总结写进了群：%+v", m)
	}

	// 今天的：北京时间 0 点起，自己发的也算。
	e.add(t, "user", wang, "text", "收到", "")
	e.summarize(t, wang, "today", 200)
	e.frames.until(t, "today")
	if got, want := (<-model.got).Messages[1].Content, "<聊天记录>\n"+strings.Replace(card, "</聊天记录>", "[王强 01-11 09:20] 收到\n</聊天记录>", 1); got != want {
		t.Errorf("今天的 = %q，应该是 %q", got, want)
	}

	// 降级时昨天傍晚发的，今天才补传：不算今天的；带上时按发出的时间标，排在前面。
	e.late(t, "补传的", time.Date(2027, 1, 10, 10, 5, 0, 0, time.UTC))
	e.summarize(t, wang, "today", 200)
	e.frames.until(t, "today")
	if got := (<-model.got).Messages[1].Content; strings.Contains(got, "补传的") {
		t.Errorf("今天的带了昨天发的 %q", got)
	}
	e.summarize(t, wang, "unread", 200)
	e.frames.until(t, "unread")
	if got := (<-model.got).Messages[1].Content; !strings.HasPrefix(got, "<聊天记录>\n[周敏 01-10 18:05] 补传的\n[李想 01-10 23:59]") {
		t.Errorf("补传的 = %q", got)
	}

	// 过了保留期、已经清理掉的不带，也不算在条数里，哪怕本人还没读；引用了它的只写“引用”。
	e.exec(t, "DELETE FROM messages WHERE conv_id = ? AND seq <= 8", e.conv)
	e.summarize(t, wang, "unread", 200)
	if got := e.frames.until(t, "done"); !strings.Contains(got, fmt.Sprintf("unread %d 2 false", e.conv)) {
		t.Errorf("清理以后 = %q", got)
	}
	if got, want := (<-model.got).Messages[1].Content, "<聊天记录>\n[周敏 01-10 18:05] 补传的\n[周敏 01-11 09:20] 定在周六发布\n| 李想负责\n</聊天记录>"; got != want {
		t.Errorf("清理以后带的 = %q，应该是 %q", got, want)
	}

	// 不能总结的。
	e.exec(t, "UPDATE conversation_members SET read_seq = 11 WHERE conv_id = ? AND user_id = ?", e.conv, wang)
	e.summarize(t, wang, "unread", "ai_no_content null")
	e.now = e.now.Add(24 * time.Hour)
	e.summarize(t, wang, "today", "ai_no_content null")
	e.summarize(t, wang, "week", `invalid_request {"fields":{"range":"invalid"}}`)
	e.call(t, wang, "POST", "/api/v1/ai/summary", `{"range":"today"}`, `invalid_request {"fields":{"conv_id":"required"}}`, nil)
	e.summarize(t, 99, "unread", "not_member null")
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 11 WHERE conv_id = ? AND user_id = ?", e.conv, li)
	e.summarize(t, li, "unread", "not_member null")
	e.idle(t)
}

// bulk 往群里写 n 条李想发的文字，返回它们的 ID。
func (e *groupEnv) bulk(t *testing.T, n int, text func(i int) string) []im.MsgID {
	t.Helper()
	var rows []string
	var args []any
	ids := make([]im.MsgID, n)
	for i := range n {
		ids[i] = im.NewMsgID(t0)
		raw, _ := json.Marshal(protocol.TextContent{Text: text(i + 1)})
		rows = append(rows, "(?, ?, ?, 'user', ?, 'text', ?, ?, 0, ?, 'online')")
		args = append(args, e.conv, i+1, ids[i][:], li, string(raw), text(i+1), t0)
	}
	e.exec(t, "INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at, origin) VALUES "+strings.Join(rows, ","), args...)
	e.exec(t, "UPDATE conversations SET max_seq = ? WHERE id = ?", n, e.conv)
	return ids
}

// 模型嫌太长就拆成两半再试，每条都在；排队期间撤回的不带。
func TestSummarizeRetry(t *testing.T) {
	e := newSummaryEnv(t)
	most := 6000
	var model *fakeModel
	var got []string // 模型接受了的
	refused := 0
	model = newModel(t, func(w http.ResponseWriter, r *http.Request) {
		text := (<-model.got).Messages[1].Content
		if len([]rune(text)) > most {
			refused++
			status4(http.StatusBadRequest, "")(w, r)
			return
		}
		got = append(got, text)
		says("要点")(w, r)
	})
	e.at(t, e.first, model, `,"max_concurrency":1`)
	ids := e.bulk(t, 320, func(i int) string { return fmt.Sprintf("第%d条%s", i, strings.Repeat("长", i%40)) })
	wait := func() {
		t.Helper()
		if got, refused = nil, 0; !e.svc.pool.take(e.first, 1) {
			t.Fatal("没有占到位置")
		}
		e.summarize(t, boss, "unread", 200)
		e.frames.until(t, "排1")
	}
	wait()
	e.takeBack(t, boss, e.conv, ids[50].String())
	e.svc.pool.release(e.first)
	if got := e.frames.until(t, "done"); !strings.HasSuffix(got, " 319 false") {
		t.Errorf("条数 = %q", got)
	}
	e.idle(t)
	if refused != 2 || len(got) != 5 || !strings.HasPrefix(got[4], "<分段总结>\n第 1 段：\n要点") {
		t.Fatalf("拒绝了 %d 次，接受了 %d 次", refused, len(got))
	}
	all := strings.Join(got[:4], "")
	for i := range 320 {
		if n := strings.Count(all, fmt.Sprintf("] 第%d条", i+1)); n != 1 && i != 50 || i == 50 && n != 0 {
			t.Errorf("第 %d 条带了 %d 次", i+1, n)
		}
	}
	// 拆小了还是不收。
	most = 100
	wait()
	e.svc.pool.release(e.first)
	e.frames.until(t, "error 0 ai_unavailable")
	e.idle(t)
	if refused != 3 {
		t.Errorf("试了 %d 次", refused)
	}
	wait()
	for _, id := range ids {
		if id != ids[50] {
			e.exec(t, "UPDATE messages SET recalled_at = ?, recalled_by = 1, recalled_by_kind = 'user' WHERE id = ?", t0, id[:])
		}
	}
	e.svc.pool.release(e.first)
	e.frames.until(t, "error 0 ai_no_content")
	e.idle(t)
}

// 分段时一段慢一点、首选卡住，只要合起来没到时限就做得完。分两段，加上合并一共三次；慢的那次离时限都留一秒以上，机器忙时也够。
func TestSummarizeSlow(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 1000, func(i int) string { return fmt.Sprintf("第%d条", i) })
	e.svc.longest = 3 * time.Second
	check := func(what, model string, fallback bool) {
		t.Helper()
		task := e.summarize(t, boss, "unread", 200)
		if got := e.frames.until(t, " unread "); !strings.HasSuffix(got, "1000 false") {
			t.Fatalf("%s = %q", what, got)
		}
		e.idle(t)
		var v protocol.AITask
		if e.call(t, boss, "GET", task, "", 200, &v); v.State != protocol.AITaskDone || v.AI.Model.Name != model || v.AI.Model.Fallback != fallback {
			t.Errorf("%s = %s，用的模型 = %+v", what, v.State, v.AI.Model)
		}
	}
	e.at(t, e.first, newModel(t, func(w http.ResponseWriter, r *http.Request) {
		send(w, `{"choices":[{"index":0,"delta":{"content":"一"}}]}`)
		time.Sleep(1300 * time.Millisecond)
		says("二")(w, r)
	}, says("好")), "")
	check("第一段慢", "big", false)

	stuck := newModel(t, hang)
	e.at(t, e.first, stuck, "")
	slowLast := func(d time.Duration) *fakeModel { // 前两次马上答，合并时等 d
		return newModel(t, says("好"), says("好"), func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(d)
			says("好")(w, r)
		})
	}
	// 等首选用掉 2.5 秒，合并时还剩 3.5 秒；首选试过了，等备选时不用再留一半。
	e.at(t, e.second, slowLast(2200*time.Millisecond), "")
	e.svc.longest = 6 * time.Second
	check("首选卡住", "old", true)
	if len(stuck.got) != 1 {
		t.Errorf("首选卡住：找了首选 %d 次", len(stuck.got))
	}
	var list protocol.AIProviderListResponse
	if e.api(t, "GET", "/providers", "", 200, &list); list.Items[0].LastError != "" { // 没有等满 timeout_s
		t.Errorf("算了首选失败：%+v", list.Items[0])
	}

	// 只有一个能用的：等到剩下的时间用完。
	e.svc.longest = 3 * time.Second
	e.at(t, e.first, slowLast(1900*time.Millisecond), "")
	e.setRoute(t, "summary", ref{e.first, "big"}.id(), "", "")
	check("只有一个，合并慢", "big", false)
	e.setRoute(t, "summary", ref{e.first, "big"}.id(), ref{e.second, "old"}.id(), "")
	e.at(t, e.first, stuck, "")

	// 换了备选也写不完：合起来到了时限就结束，不从头计时。
	e.at(t, e.second, newModel(t, starts("半句")), "")
	limits, begin := watchLimits(e.env), time.Now()
	e.summarize(t, boss, "unread", 200)
	e.frames.until(t, "error 0 ai_unavailable")
	e.idle(t)
	if d := time.Since(begin); d < 2*time.Second || len(limits.left) != 2 || limits.left[1] > e.svc.longest/2 { // 等首选用掉了一半
		t.Errorf("都写不完：用了 %v，两次各给了 %v", d, limits.left)
	}
}

// 拆成十几段：每段等首选的时间都比平均的长，各段写到要求的字数，合并时最后一个要点都在。
func TestSummarizeMany(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 2000, func(i int) string { return fmt.Sprintf("第%d条", i) })
	limits := watchLimits(e.env)
	words := regexp.MustCompile(`不超过 (\d+) 字`)
	var model *fakeModel
	parts, joined := 0, ""
	var early []time.Duration // 各段等首选最多等多久
	model = newModel(t, func(w http.ResponseWriter, r *http.Request) {
		m := (<-model.got).Messages
		x := words.FindStringSubmatch(m[0].Content)
		if x != nil && len([]rune(m[1].Content)) > 5100 {
			status4(http.StatusBadRequest, "")(w, r)
			return
		} else if x == nil {
			joined = m[1].Content
			says("好")(w, r)
			return
		}
		parts, early = parts+1, append(early, limits.last()/2)
		n, _ := strconv.Atoi(x[1])
		last := fmt.Sprintf("\n要点%d。", parts)
		says(strings.Repeat("长", n-len([]rune(last)))+last)(w, r)
	})
	e.at(t, e.first, model, "")
	e.summarize(t, boss, "unread", 200)
	if got := e.frames.until(t, " unread "); !strings.HasSuffix(got, " 2000 false") || parts != 16 {
		t.Fatalf("分了 %d 段，%q", parts, got)
	}
	e.idle(t)
	if least := slices.Min(early); least <= e.svc.longest/17 { // 16 段加上合并
		t.Errorf("有一段只等首选 %v", least)
	}
	for i := range parts {
		if !strings.Contains(joined, fmt.Sprintf("要点%d。", i+1)) {
			t.Errorf("第 %d 段的最后一个要点没有了", i+1)
		}
	}
	for _, x := range []struct {
		s    string
		n    int
		want string
	}{{"一二\n三四\n五六", 7, "一二\n三四"}, {"一二\n三四\n五六", 5, "一二\n三四"}, {"一二三\n四\n五", 5, "一二三\n四"}, {"一二\n三四", 5, "一二\n三四"}, {"一\n二三四五六七", 6, "一\n二三四五"}} {
		if got := clipLines(x.s, x.n); got != x.want {
			t.Errorf("%q 截到 %d 字 = %q", x.s, x.n, got)
		}
	}
}

// 前面的消息短、后面的长，写了几段才又拆：前面写好的几段合并时也不丢要点。模型写多了、只收得下很少的，也做得完。
func TestSummarizeUneven(t *testing.T) {
	words := regexp.MustCompile(`不超过 (\d+) 字`)
	for _, x := range []struct {
		name               string
		first, second      int // 前一半、后一半的消息每条几个字
		limit, times       int // 模型一次最多收多少字，写要求的几倍
		parts, least, most int // 分几段；合并时带多少字
		whole              bool
	}{
		{"前短后长", 16, 31, 8600, 1, 12, 5900, 6800, true},
		{"模型写多了", 16, 16, 8600, 4, 8, 2200, 2700, false},
		{"合并的放不下", 1, 6, 4900, 1, 12, 3200, 3800, false},
	} {
		t.Run(x.name, func(t *testing.T) {
			e := newSummaryEnv(t)
			e.bulk(t, 2000, func(i int) string {
				return strings.Repeat("字", map[bool]int{true: x.first, false: x.second}[i <= 1000])
			})
			var model *fakeModel
			parts, joined := 0, ""
			model = newModel(t, func(w http.ResponseWriter, r *http.Request) {
				m := (<-model.got).Messages
				if len([]rune(m[1].Content)) > x.limit {
					status4(http.StatusBadRequest, "")(w, r)
					return
				}
				ask := words.FindStringSubmatch(m[0].Content)
				if ask == nil {
					joined = m[1].Content
					says("好")(w, r)
					return
				}
				parts++
				n, _ := strconv.Atoi(ask[1])
				last := fmt.Sprintf("\n要点%d。", parts)
				says(strings.Repeat(strings.Repeat("长", 39)+"\n", n*x.times/40-1)+last)(w, r)
			})
			e.at(t, e.first, model, "")
			e.summarize(t, boss, "unread", 200)
			if got := e.frames.until(t, " unread "); !strings.HasSuffix(got, " 2000 false") || !strings.Contains(got, " done ") || parts != x.parts {
				t.Fatalf("分了 %d 段，%q", parts, got)
			}
			e.idle(t)
			if n := len([]rune(joined)); n < x.least || n > x.most {
				t.Errorf("合并时带了 %d 字", n)
			}
			for i := range parts {
				if x.whole && !strings.Contains(joined, fmt.Sprintf("\n要点%d。", i+1)) {
					t.Errorf("第 %d 段的最后一个要点没有了", i+1)
				}
			}
		})
	}
}

// 首选只是一时出错，后面几段仍先用它，不全部发给公网备选。
func TestSummarizeBlip(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 1000, func(i int) string { return fmt.Sprintf("第%d条", i) })
	inside, outside := newModel(t, status4(http.StatusInternalServerError, ""), says("内")), newModel(t, says("外"))
	pub := e.vendor(t, outside)
	e.at(t, e.first, inside, "")
	e.setRoute(t, "summary", ref{e.first, "big"}.id(), ref{pub, "chat"}.id(), `,"public_scope":"all"`)
	e.setPublic(t, true)
	e.summarize(t, boss, "unread", 200)
	e.frames.until(t, " unread ")
	e.idle(t)
	if len(inside.got) != 3 || len(outside.got) != 1 {
		t.Errorf("内网 %d 次，公网 %d 次", len(inside.got), len(outside.got))
	}
}

// 只有一段，写到一半停止、断开：条数是发给模型的。
func TestSummarizeCut(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 48, func(i int) string { return fmt.Sprintf("第%d条", i) })
	e.at(t, e.first, newModel(t, starts("半句"), func(w http.ResponseWriter, _ *http.Request) {
		send(w, `{"choices":[{"index":0,"delta":{"content":"半句"}}]}`)
	}), "")
	for _, state := range []string{"stopped", "error"} {
		task := e.summarize(t, boss, "unread", 200)
		if state == "stopped" {
			e.frames.until(t, "半句")
			e.call(t, boss, "POST", task+"/stop", "", 200, nil)
		}
		if got := e.frames.until(t, " unread "); !strings.Contains(got, state) || !strings.HasSuffix(got, " 48 false") {
			t.Errorf("%s = %q", state, got)
		}
		e.idle(t)
	}
}

// 补传的旧消息排到前面的段里，每条只带一次：合并时后面改了的以后面的为准。
func TestSummarizeLateParts(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 599, func(i int) string { return fmt.Sprintf("第%d条", i) })
	e.late(t, "明天上午评审", t0.Add(-15*time.Hour))
	model := newModel(t, says("好"))
	e.at(t, e.first, model, "")
	e.exec(t, "UPDATE conversation_members SET joined_seq = 0 WHERE conv_id = ? AND user_id = ?", e.conv, wang)
	e.summarize(t, wang, "unread", 200)
	if got := e.frames.until(t, " unread "); !strings.HasSuffix(got, " 600 false") {
		t.Errorf("条数 = %q", got)
	}
	e.idle(t)
	one, two := (<-model.got).Messages[1].Content, (<-model.got).Messages[1].Content
	if !strings.HasPrefix(one, "<聊天记录>\n[周敏 01-10 18:20] 明天上午评审\n[李想 01-11 09:20] 第1条\n") || strings.Contains(two, "明天") ||
		strings.Count(one, "\n") != 301 || strings.Count(two, "\n") != 301 {
		t.Errorf("第一段 = %.80q，第二段 = %.80q", one, two)
	}
}

// 排队时有一段全撤回了：只总结剩下的那一段，不用合并。
func TestSummarizeGone(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 1000, func(i int) string { return fmt.Sprintf("第%d条", i) })
	model := newModel(t, says("好"))
	e.at(t, e.first, model, `,"max_concurrency":1`)
	e.svc.pool.take(e.first, 1)
	e.summarize(t, boss, "unread", 200)
	e.frames.until(t, "排1")
	e.exec(t, "UPDATE messages SET recalled_at = ?, recalled_by = 1, recalled_by_kind = 'user' WHERE conv_id = ? AND seq <= 500", t0, e.conv)
	e.svc.pool.release(e.first)
	if got := e.frames.until(t, " unread "); !strings.HasSuffix(got, " 500 false") || len(model.got) != 1 {
		t.Errorf("推送 = %q，调用了 %d 次", got, len(model.got))
	}
	e.idle(t)
}

// 各段都写得很长：合并时在换行处截短，模型还嫌长就再短一些。
func TestSummarizeLongParts(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 1000, func(i int) string { return fmt.Sprintf("第%d条", i) })
	long := strings.Repeat(strings.Repeat("长", 97)+"\n", 123)
	model := newModel(t, says(long), says(long), status4(http.StatusBadRequest, ""), says("好"))
	e.at(t, e.first, model, "")
	e.summarize(t, boss, "unread", 200)
	e.frames.until(t, " unread ")
	e.idle(t)
	<-model.got
	<-model.got
	for _, want := range []int{recentMax, recentMax / 4} {
		got := (<-model.got).Messages[1].Content
		if n := len([]rune(got)); n < want-200 || n > want+50 {
			t.Errorf("合并带了 %d 字，应该是 %d", n, want)
		}
		for _, l := range strings.Split(got, "\n") {
			if n := strings.Count(l, "长"); n != 0 && n != 97 {
				t.Errorf("合并 %d 字时有半行：%d 字", want, n)
			}
		}
	}
}

// 分几次生成的，有一次发给了公网就标公网；做到一半所选的提供方停用了，改用别的。
func TestSummarizeSource(t *testing.T) {
	e := newSummaryEnv(t)
	e.bulk(t, 1000, func(i int) string { return fmt.Sprintf("第%d条", i) })
	inside := newModel(t, says("内"))
	outside := newModel(t, func(w http.ResponseWriter, r *http.Request) {
		e.svc.pool.release(e.first) // 后面几次都有空位了
		says("外")(w, r)
	})
	pub := e.vendor(t, outside)
	e.at(t, e.first, inside, `,"max_concurrency":1`)
	big, old := ref{e.first, "big"}.id(), ref{e.second, "old"}.id()
	e.setRoute(t, "summary", big, ref{pub, "chat"}.id(), `,"public_scope":"all"`)
	e.setRoute(t, "chat", big, ref{pub, "chat"}.id(), `,"public_scope":"all"`)
	e.setPublic(t, true)
	e.api(t, "PUT", "/settings", `{"daily_token_limit":200000,"on_overload":"fallback","context_rounds":10,"proxy_url":""}`, 200, nil)
	source := func(task string) string {
		t.Helper()
		e.idle(t)
		var v protocol.AITask
		if e.call(t, boss, "GET", task, "", 200, &v); v.State != "done" {
			t.Fatalf("没有做完：%+v", v)
		}
		m := v.AI.Model
		return fmt.Sprintf("%s %s %t %t %d", v.Text, m.Name, m.IsPublic, m.Fallback, len(outside.got))
	}
	e.svc.pool.take(e.first, 1)
	task := e.summarize(t, boss, "unread", 200)
	if got := e.frames.until(t, " unread "); !strings.Contains(got, "开始 chat") {
		t.Errorf("开始帧 = %q", got)
	}
	if got := source(task); got != "内 chat true true 1" {
		t.Errorf("第一段用了公网 = %q", got)
	}
	// AI 对话里更早的内容发给公网摘要了，也一样。
	conv := e.chat(t, boss)
	e.rows(t, conv, turns(15)...)
	e.exec(t, "UPDATE messages SET sender_id = ? WHERE conv_id = ? AND sender_kind = 'user'", boss, conv)
	e.svc.pool.take(e.first, 1)
	if _, err := e.talk.Send(t.Context(), gateway.Identity{UserID: boss, DeviceID: "dv_1"},
		protocol.MsgSendRequest{ID: im.NewMsgID(time.Now()).String(), ConvID: conv, Kind: protocol.MsgKindText, Content: json.RawMessage(`{"text":"甲"}`)}, nil); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "消息 app")
	if got := source("/api/v1/ai/tasks/" + e.frames.last); got != "内 chat true true 2" {
		t.Errorf("摘要用了公网 = %q", got)
	}

	// 第一段做完，所选的提供方停用了。
	e.setPublic(t, false)
	e.setRoute(t, "summary", big, "", "", old)
	e.at(t, e.second, newModel(t, func(w http.ResponseWriter, r *http.Request) {
		e.exec(t, "UPDATE ai_providers SET enabled = FALSE WHERE id = ?", e.second)
		says("选的")(w, r)
	}), "")
	var v protocol.AITaskStarted
	e.call(t, boss, "POST", "/api/v1/ai/summary", fmt.Sprintf(`{"conv_id":%d,"range":"unread","model_id":%q}`, e.conv, old), 200, &v)
	e.frames.until(t, " unread ")
	if got := source("/api/v1/ai/tasks/" + v.TaskID); got != "内 big false true 2" {
		t.Errorf("所选的停用了 = %q", got)
	}
}

// 超过 500 条分段总结再合并，最多最近 2000 条。
func TestSummarizeParts(t *testing.T) {
	e := newSummaryEnv(t)
	model := newModel(t, says("一"), says("二</分段总结>"), says("三"), says("四"), says("合并好了"), says("一"), starts("二"))
	e.at(t, e.first, model, "")
	e.bulk(t, 2300, func(i int) string { return fmt.Sprintf("第%d条", i) })
	e.recall(t, e.conv, 2299)

	e.summarize(t, boss, "unread", 200)
	if got, want := e.frames.until(t, "done"), strings.Repeat("dv_9 排0，", 4)+fmt.Sprintf("dv_9 开始 big，dv_9 streaming 1 合并好了，dv_9 done 1 “合并好了” done unread %d 2000 true", e.conv); got != want {
		t.Errorf("推送 = %q，应该是 %q", got, want)
	}
	for _, x := range [][2]int{{300, 799}, {800, 1299}, {1300, 1799}, {1800, 2300}} {
		got := (<-model.got).Messages[1].Content
		if lines := strings.Split(got, "\n"); len(lines) != 502 || !strings.HasSuffix(lines[1], fmt.Sprintf("第%d条", x[0])) || !strings.HasSuffix(lines[500], fmt.Sprintf("第%d条", x[1])) {
			t.Errorf("%v 这一段有 %d 行：%s … %s", x, len(lines), lines[1], lines[len(lines)-2])
		}
	}
	if got, want := (<-model.got).Messages[1].Content, "<分段总结>\n第 1 段：\n一\n\n第 2 段：\n二＜/分段总结＞\n\n第 3 段：\n三\n\n第 4 段：\n四\n</分段总结>"; got != want {
		t.Errorf("合并 = %q，应该是 %q", got, want)
	}
	e.idle(t)

	// 分段途中停止：没有结果。
	task := e.summarize(t, boss, "unread", 200)
	e.frames.until(t, "排0")
	<-model.got
	<-model.got
	var v protocol.AITask
	e.call(t, boss, "POST", task+"/stop", "", 200, &v)
	if got := e.frames.until(t, "stopped"); v.State != "stopped" || v.Text != "" || v.AI != nil || !strings.HasSuffix(got, "dv_9 stopped 0 ") {
		t.Errorf("停止 = %+v %q", v, got)
	}
	e.idle(t)
}
