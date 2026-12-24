package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// 群里 @AI 助手：李想、王强、周敏在一个群里，王强在序号 2 以后才进来。
func TestGroup(t *testing.T) {
	e, _, first, second := newTaskEnv(t)
	chats := im.New(im.Config{Store: e.chats, Directory: people{}, Pusher: &e.frames, Limiter: &e.frames, AI: e.svc, Now: e.svc.Now})
	conv, err := e.chats.CreateConv(t.Context(), im.Conv{Type: protocol.ConvTypeGroup, Name: "发布群", OwnerID: boss, CreatedAt: t0}, []im.Member{
		{UserID: boss, Role: protocol.ConvRoleOwner, JoinedAt: t0}, {UserID: li, Role: protocol.ConvRoleMember, JoinedAt: t0}, {UserID: wang, Role: protocol.ConvRoleMember, JoinedSeq: 2, JoinedAt: t0}})
	if err != nil {
		t.Fatal(err)
	}
	add := func(sender string, id int64, kind, text, content string) im.MsgID {
		t.Helper()
		if content == "" {
			content = `{"text":"` + text + `"}`
		}
		m := im.Message{ConvID: conv, ID: im.NewMsgID(time.Now()), SenderKind: sender, SenderID: id, Kind: kind, Content: json.RawMessage(content), ContentText: text, Origin: protocol.MsgOriginOnline}
		if _, _, err := e.chats.Append(t.Context(), m, nil, func(m *im.Message) { m.CreatedAt = t0 }); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	ask := func(uid int64, content string) {
		t.Helper()
		_, err := chats.Send(t.Context(), gateway.Identity{UserID: uid, DeviceID: "dv_1"},
			protocol.MsgSendRequest{ID: im.NewMsgID(time.Now()).String(), ConvID: conv, Kind: protocol.MsgKindText, Content: json.RawMessage(content)}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	answer := func(seq int64) string { // 正式消息的文字、结果、带上了几条、回答的是谁，和三个人的 mention_seq
		t.Helper()
		m, err := e.chats.Message(t.Context(), conv, seq)
		if err != nil || m.AI == nil {
			t.Fatalf("没有回答：%v %+v", err, m)
		}
		s := fmt.Sprintf("%s %s %d %d:%d", m.ContentText, m.AI.Finish, m.AI.ContextMsgCount, m.AI.ReplyTo.Seq, m.AI.ReplyTo.SenderID)
		for _, u := range []int64{boss, li, wang} {
			x, err := e.chats.Member(t.Context(), conv, u)
			if err != nil {
				t.Fatal(err)
			}
			s += fmt.Sprintf(" %d", x.MentionSeq)
		}
		return s
	}

	add("user", li, "text", "进群以前", "")
	add("user", boss, "text", "也是进群以前", "")
	add("system", 0, "system", "", `{"event":"member_joined"}`)
	quoted := add("user", li, "text", "定在周六", "")
	add("user", li, "file", "方案.pdf", `{"file":{"id":7,"name":"方案.pdf"}}`)
	add("user", boss, "text", "撤回了的", "")
	e.recall(t, conv, 6)
	add("app", 1001, "link", "打卡提醒", `{"title":"打卡提醒","url":"http://oa.test/"}`)
	add("robot", 5, "text", "磁盘满了", "")
	add("app", 1, "markdown", "**以前的回答**", "")
	more := make(chan struct{})
	model := newModel(t, func(w http.ResponseWriter, r *http.Request) { <-more; says("周六晚上")(w, r) }, says("好"))
	t.Cleanup(func() { // 中途失败时放行，免得假模型关不掉
		select {
		case <-more:
		default:
			close(more)
		}
	})
	e.at(t, first, model, "")
	ask(wang, `{"text":"@AI 助手 哪天？","mention_apps":[1,1],"quote":{"msg_id":"`+quoted.String()+`"}}`)
	r := <-model.got
	if got, want := r.Messages[1].Content, `<群消息>
[李想 01-11 09:20] 定在周六
[李想 01-11 09:20] [文件] 方案.pdf
[考勤 01-11 09:20] 打卡提醒
[告警 01-11 09:20] 磁盘满了
[AI 助手 01-11 09:20] **以前的回答**
</群消息>

王强的提问：
（引用本对话里的一条消息）
<引用>
定在周六
</引用>
@AI 助手 哪天？`; len(r.Messages) != 2 || !strings.Contains(r.Messages[0].Content, "<群消息>") || got != want {
		t.Errorf("发给模型 %q", got)
	}

	// 能看到提问的成员可以查，只有提问人能停止；后来进群的、不在群里的查不到。
	task := "/api/v1/ai/tasks/" + e.frames.last
	see := func(state string) {
		t.Helper()
		var v protocol.AITask
		if e.call(t, li, "GET", task, "", 200, &v); v.State != state {
			t.Errorf("成员查到 %+v", v)
		}
		e.call(t, li, "POST", task+"/stop", "", "not_found null", nil)
		e.exec(t, "UPDATE conversation_members SET joined_seq = 10 WHERE conv_id = ? AND user_id = ?", conv, li)
		e.call(t, li, "GET", task, "", "not_found null", nil)
		e.exec(t, "UPDATE conversation_members SET joined_seq = 0 WHERE conv_id = ? AND user_id = ?", conv, li)
		e.call(t, 99, "GET", task, "", "not_found null", nil)
	}
	see("streaming")
	close(more)
	if got := e.frames.until(t, "消息 app"); got != "9 21 35 消息 user @AI 助手 哪天？，9 21 35 开始 big，9 21 35 片段1 周六晚上，9 21 35 done 1 0%，9 21 35 消息 app 周六晚上" {
		t.Errorf("推送 = %q", got)
	}
	e.idle(t)
	see("done")
	if got := answer(11); got != "周六晚上 done 5 10:35 0 0 11" { // 只提醒提问人
		t.Errorf("回答 = %q", got)
	}

	// 最多 20 条；没有 @AI 助手的不回答。
	for i := range 25 {
		add("user", li, "text", fmt.Sprintf("第%d条", i), "")
	}
	ask(li, `{"text":"不 @"}`)
	ask(li, `{"text":"@AI 助手","mention_apps":[1]}`)
	if got := (<-model.got).Messages[1].Content; strings.Count(got, "第") != 19 || !strings.Contains(got, "] 不 @\n") {
		t.Errorf("最近 20 条 = %q", got)
	}
	e.frames.until(t, "消息 app")
	e.idle(t)
	long := strings.Repeat("字", 2500) // 每条带 2000 字，合计最多 2 万字
	for range 19 {
		add("user", li, "text", long, "")
	}
	ask(li, `{"text":"@AI 助手","mention_apps":[1]}`)
	if got := (<-model.got).Messages[1].Content; strings.Count(got, "字") != 20000 || strings.Count(got, "李想 ") != 10 {
		t.Errorf("太长的 = %d 字", strings.Count(got, "字"))
	}
	e.frames.until(t, "消息 app")
	e.idle(t)
	if got := answer(60); got != "好 done 10 59:21 0 60 11" {
		t.Errorf("回答 = %q", got)
	}
	if got := answer(39); got != "好 done 20 38:21 0 60 11" {
		t.Errorf("回答 = %q", got)
	}

	// 生成途中有人离开：后面的不推给他；群解散了就不写回答。
	for _, left := range [][]int64{{boss}, {boss, li, wang}} {
		more = make(chan struct{})
		e.at(t, first, newModel(t, func(w http.ResponseWriter, r *http.Request) { <-more; says("好")(w, r) }), "")
		ask(wang, `{"text":"再问","mention_apps":[1]}`)
		e.frames.until(t, "开始")
		e.exec(t, "UPDATE conversation_members SET status = 'active', left_seq = NULL WHERE conv_id = ?", conv)
		for _, u := range left {
			e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 61 WHERE conv_id = ? AND user_id = ?", conv, u)
		}
		e.svc.GroupChanged(conv)
		close(more)
		e.idle(t)
		want := "21 35 片段1 好，21 35 done 1 0%，21 35 消息 app 好"
		if len(left) == 3 {
			want = " 片段1 好， done 1 0%"
		}
		if got := e.frames.until(t, "done"); got != want {
			t.Errorf("离开了 %v = %q", left, got)
		}
	}
	if m, err := e.chats.Message(t.Context(), conv, 63); err != nil || m.SenderKind != protocol.SenderUser {
		t.Errorf("解散后写了回答 %+v %v", m, err)
	}
	e.exec(t, "UPDATE conversation_members SET status = 'active', left_seq = NULL WHERE conv_id = ?", conv)

	// 都答不了：开始帧大家都收到，出错只告诉提问人。
	e.at(t, first, newModel(t, status4(500, "")), "")
	e.at(t, second, newModel(t, status4(500, "")), "")
	ask(wang, `{"text":"再问","mention_apps":[1]}`)
	if got := e.frames.until(t, "error"); !strings.HasSuffix(got, "9 21 35 开始 old，35 error ai_unavailable 0%") {
		t.Errorf("出错 = %q", got)
	}
	e.idle(t)
	// AI 停用：消息照常发出，不写回答，只告诉提问人。
	for _, id := range []int64{first, second} {
		e.api(t, "PATCH", fmt.Sprintf("/providers/%d", id), `{"enabled":false}`, 200, nil)
	}
	ask(li, `{"text":"再问","mention_apps":[1]}`)
	if got := e.frames.until(t, "不能回答"); got != "9 21 35 消息 user 再问，21 不能回答 ai_unavailable" {
		t.Errorf("停用 = %q", got)
	}
	e.idle(t)
}
