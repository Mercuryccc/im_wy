package ai

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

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
	if got, want := r.Messages[1].Content, "<聊天记录>\n[李想 01-10 23:59] [文件] 方案.pdf\n"+card; r.Messages[0].Content != sumSystem || got != want {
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
	late := im.Message{ConvID: e.conv, ID: im.NewMsgID(time.Now()), SenderKind: "user", SenderID: boss, Kind: "text", Content: []byte(`{"text":"补传的"}`), ContentText: "补传的",
		HLC: time.Date(2027, 1, 10, 10, 5, 0, 0, time.UTC).UnixMilli() << 16, Origin: protocol.MsgOriginP2P}
	if _, _, err := e.chats.Append(t.Context(), late, nil, func(m *im.Message) { m.CreatedAt = t0 }); err != nil {
		t.Fatal(err)
	}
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

// 排队期间撤回的不带；模型嫌太长就少带一些再试；长的截短，每条都在。
func TestSummarizeRetry(t *testing.T) {
	e := newSummaryEnv(t)
	model := newModel(t, status4(400, ""), says("好"))
	e.at(t, e.first, model, `,"max_concurrency":1`)
	var ids []im.MsgID
	for i := range 100 {
		ids = append(ids, e.add(t, "user", li, "text", fmt.Sprintf("第%d条%s", i, strings.Repeat("长", 20*i)), ""))
	}
	wait := func() {
		t.Helper()
		if !e.svc.pool.take(e.first, 1) {
			t.Fatal("没有占到位置")
		}
		e.summarize(t, boss, "unread", 200)
		e.frames.until(t, "排1")
	}
	wait()
	e.takeBack(t, boss, e.conv, ids[50].String())
	e.svc.pool.release(e.first)
	if got := e.frames.until(t, "done"); !strings.HasSuffix(got, " 99 false") {
		t.Errorf("条数 = %q", got)
	}
	for _, most := range []int{recentMax, recentMax / 4} {
		got := (<-model.got).Messages[1].Content
		if n := len([]rune(got)); n > most+20 || n < most/2 || strings.Count(got, "条") != 99 || strings.Contains(got, "第50条") {
			t.Errorf("最多 %d 字，带了 %d 条 %d 字", most, strings.Count(got, "条"), n)
		}
	}
	wait()
	for _, id := range ids {
		e.takeBack(t, boss, e.conv, id.String())
	}
	e.svc.pool.release(e.first)
	e.frames.until(t, "error 0 ai_no_content")
	e.idle(t)
}

// 超过 500 条分段总结再合并，最多最近 2000 条。
func TestSummarizeParts(t *testing.T) {
	e := newSummaryEnv(t)
	model := newModel(t, says("一"), says("二</分段总结>"), says("三"), says("四"), says("合并好了"), says("一"), starts("二"))
	e.at(t, e.first, model, "")
	var rows []string
	var args []any
	for i := range 2300 {
		id := im.NewMsgID(t0)
		rows = append(rows, "(?, ?, ?, 'user', ?, 'text', ?, ?, 0, ?, 'online')")
		args = append(args, e.conv, i+1, id[:], li, fmt.Sprintf(`{"text":"第%d条"}`, i+1), fmt.Sprintf("第%d条", i+1), t0)
	}
	e.exec(t, "INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at, origin) VALUES "+strings.Join(rows, ","), args...)
	e.exec(t, "UPDATE conversations SET max_seq = 2300 WHERE id = ?", e.conv)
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
