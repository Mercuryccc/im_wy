package stub

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// aiServer 起一个接口桩：ai.delta 不等间隔，知识库重试和重建 10 毫秒后完成。
func aiServer(t *testing.T, opts ...func(*Server)) (*Server, *httptest.Server) {
	t.Helper()
	fast := func(s *Server) {
		st := aiSt(s)
		st.interval, st.kbDelay = 0, 10*time.Millisecond
	}
	return newTestServer(t, append([]func(*Server){fast}, opts...)...)
}

// aiSlow 让生成停在开始帧之后，便于测试停止、排队和频率限制。
func aiSlow(s *Server) { aiSt(s).interval = time.Hour }

func aiDo(t *testing.T, srv *httptest.Server, token, method, path string, body any) result {
	t.Helper()
	return call(t, srv, method, path, token, "", body)
}

func aiOK[T any](t *testing.T, r result, status int) T {
	t.Helper()
	if r.status != status {
		t.Fatalf("got %d %s, want %d", r.status, r.body, status)
	}
	return decode[T](t, r.body)
}

// aiUntil 读帧直到 taskID 的结束帧，返回它的全部 ai.delta 和期间收到的其他帧。
func aiUntil(t *testing.T, c *client, taskID string) ([]protocol.AIDelta, []frame) {
	t.Helper()
	var ds []protocol.AIDelta
	var others []frame
	for {
		f := c.read()
		if f.T != protocol.FrameAIDelta {
			others = append(others, f)
			continue
		}
		d := decode[protocol.AIDelta](t, f.D)
		if d.TaskID != taskID {
			others = append(others, f)
			continue
		}
		ds = append(ds, d)
		if d.State == protocol.AITaskDone || d.State == protocol.AITaskStopped || d.State == protocol.AITaskError {
			return ds, others
		}
	}
}

// aiNext 读下一帧，要求是 typ。
func aiNext(t *testing.T, c *client, typ string) frame {
	t.Helper()
	f := c.read()
	if f.T != typ {
		t.Fatalf("want %s, got %+v", typ, f)
	}
	return f
}

// aiPong 确认连接上没有排着别的帧：发 ping，下一帧必须是 pong。
func aiPong(t *testing.T, c *client) {
	t.Helper()
	c.write(`{"t":"ping"}`)
	if f := c.read(); f.T != protocol.FramePong {
		t.Fatalf("want pong, got %+v", f)
	}
}

func aiJoin(ds []protocol.AIDelta) string {
	var b strings.Builder
	for _, d := range ds {
		b.WriteString(d.Text)
	}
	return b.String()
}

// aiCheckStream 检查帧的顺序：开始帧（chunk_no 0，带 model），片段从 1 连续递增，最后是结束帧。
func aiCheckStream(t *testing.T, ds []protocol.AIDelta, end string) {
	t.Helper()
	if len(ds) < 3 || ds[0].State != protocol.AITaskStreaming || ds[0].ChunkNo != 0 || ds[0].Model == nil {
		t.Fatalf("start = %+v", ds)
	}
	for i, d := range ds[1 : len(ds)-1] {
		if d.ChunkNo != i+1 || d.Text == "" || d.Model != nil {
			t.Fatalf("chunk %d = %+v", i+1, d)
		}
	}
	last := ds[len(ds)-1]
	if last.State != end || last.ChunkNo != len(ds)-2 || last.QuotaUsedPct == nil || last.Text != "" {
		t.Fatalf("end = %+v", last)
	}
}

func aiNewChat(t *testing.T, srv *httptest.Server, token string) protocol.Conv {
	t.Helper()
	r := aiDo(t, srv, token, http.MethodPost, "/api/v1/ai/chats", nil)
	if r.status != http.StatusCreated && r.status != http.StatusOK {
		t.Fatalf("new chat: %d %s", r.status, r.body)
	}
	return decode[protocol.Conv](t, r.body)
}

func aiKBInChat(convID int64, n int, q string) protocol.AIKBAskRequest {
	return protocol.AIKBAskRequest{Question: q, ConvID: convID, MsgID: msgID(n)}
}

// ---- 用户侧 ----

func TestAIStatusAndModels(t *testing.T) {
	_, srv := aiServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	st := aiOK[protocol.AIStatusResponse](t, aiDo(t, srv, wq, http.MethodGet, "/api/v1/ai/status", nil), http.StatusOK)
	if !st.Available || st.AppID != 1 || len(st.Features) != 4 || st.Features[0].Feature != "chat" ||
		st.Features[0].Model == nil || st.Features[0].Model.Name != "qwen2.5-72b-instruct" || st.Features[0].MayUsePublic ||
		st.Quota.Used != 24000 || st.Quota.UsedPct != 12 || st.Quota.DailyLimit != 200000 || st.KBSpaceCount != 4 ||
		st.ContextRounds != 20 {
		t.Fatalf("status = %+v", st)
	}

	m := aiOK[protocol.AIModelsResponse](t, aiDo(t, srv, wq, http.MethodGet, "/api/v1/ai/models?feature=chat", nil), http.StatusOK)
	if len(m.Items) != 1 || len(m.Items[0].Models) != 2 || !m.Items[0].Models[0].Default ||
		m.Items[0].Models[0].ModelID != "1:qwen2.5-72b-instruct" || m.Items[0].Models[1].ModelID != "1:qwen2.5-7b-instruct" {
		t.Fatalf("chat models = %+v", m)
	}
	m = aiOK[protocol.AIModelsResponse](t, aiDo(t, srv, wq, http.MethodGet, "/api/v1/ai/models", nil), http.StatusOK)
	if len(m.Items) != 4 || m.Items[2].Feature != "writing" || len(m.Items[2].Models) != 2 || m.Items[2].Models[1].Available {
		t.Fatalf("models = %+v", m)
	}
	apiErr(t, aiDo(t, srv, wq, http.MethodGet, "/api/v1/ai/models?feature=x", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, aiDo(t, srv, "", http.MethodGet, "/api/v1/ai/status", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)

	// 吴昊今天的额度已用完。
	wh := login(t, srv, "IT0019", protocol.PlatformWindows).AccessToken
	st = aiOK[protocol.AIStatusResponse](t, aiDo(t, srv, wh, http.MethodGet, "/api/v1/ai/status", nil), http.StatusOK)
	if st.Available || st.Reason != protocol.AIReasonQuotaExceeded || st.Msg == "" || st.Features[1].Available {
		t.Fatalf("quota exceeded status = %+v", st)
	}
	e := apiErr(t, aiDo(t, srv, wh, http.MethodPost, "/api/v1/ai/writing",
		protocol.AIWritingRequest{Scene: "chat", Action: "polish", Text: "明天开会"}), http.StatusTooManyRequests, protocol.CodeAIQuotaExceeded)
	if e.Details["daily_limit"] != float64(200000) || e.Details["used"] != float64(200000) {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestAIChatsCRUD(t *testing.T) {
	_, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	tok := l.AccessToken
	chat := aiNewChat(t, srv, tok)
	if chat.Type != protocol.ConvTypeApp || chat.PeerAppID != 1 || chat.MemberCount != 1 || chat.Title != "" {
		t.Fatalf("new chat = %+v", chat)
	}
	if again := aiNewChat(t, srv, tok); again.ID != chat.ID {
		t.Fatalf("empty chat not reused: %d vs %d", again.ID, chat.ID)
	}
	list := aiOK[protocol.AIChatListResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/chats", nil), http.StatusOK)
	if len(list.Items) != 0 {
		t.Fatalf("chat without messages listed: %+v", list)
	}

	path := fmt.Sprint("/api/v1/ai/chats/", chat.ID)
	apiErr(t, aiDo(t, srv, tok, http.MethodPatch, path, protocol.AIChatUpdateRequest{Title: "  "}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, aiDo(t, srv, tok, http.MethodPatch, path, protocol.AIChatUpdateRequest{Title: strings.Repeat("长", 31)}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	apiErr(t, aiDo(t, srv, ln, http.MethodPatch, path, protocol.AIChatUpdateRequest{Title: "x"}), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, aiDo(t, srv, tok, http.MethodPatch, "/api/v1/ai/chats/1024", protocol.AIChatUpdateRequest{Title: "x"}),
		http.StatusNotFound, protocol.CodeNotFound)
	v := aiOK[protocol.Conv](t, aiDo(t, srv, tok, http.MethodPatch, path, protocol.AIChatUpdateRequest{Title: " 周报 "}), http.StatusOK)
	if v.Title != "周报" {
		t.Fatalf("renamed = %+v", v)
	}
	ev := decode[protocol.AIChatUpdatedEvent](t, aiNext(t, c, protocol.FrameEventPush).D)
	if ev.Kind != protocol.EventAIChatUpdated || ev.ConvID != chat.ID || ev.Title != "周报" {
		t.Fatalf("event = %+v", ev)
	}
	// 还没有消息的删除后只去掉标题，下次新建又用它。
	if r := aiDo(t, srv, tok, http.MethodDelete, path, nil); r.status != http.StatusNoContent {
		t.Fatalf("delete empty = %d %s", r.status, r.body)
	}
	if ev := decode[protocol.AIChatUpdatedEvent](t, aiNext(t, c, protocol.FrameEventPush).D); ev != (protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: chat.ID}) {
		t.Fatalf("title removed = %+v", ev)
	}
	if again := aiNewChat(t, srv, tok); again.ID != chat.ID || again.Title != "" {
		t.Fatalf("empty chat not reused after delete: %+v", again)
	}
	aiOK[protocol.Conv](t, aiDo(t, srv, tok, http.MethodPatch, path, protocol.AIChatUpdateRequest{Title: "周报"}), http.StatusOK)
	aiNext(t, c, protocol.FrameEventPush)

	// 有了消息才出现在列表里；重命名过的不再自动取标题。
	r := aiOK[protocol.AITaskStarted](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", aiKBInChat(chat.ID, 1, "机房温度")), http.StatusOK)
	if _, others := aiUntil(t, c, r.TaskID); len(others) != 1 || others[0].T != protocol.FrameMsgPush {
		t.Fatalf("renamed chat got title event: %+v", others)
	}
	aiNext(t, c, protocol.FrameMsgPush) // 回答
	list = aiOK[protocol.AIChatListResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/chats", nil), http.StatusOK)
	if len(list.Items) != 1 || list.Items[0].Title != "周报" || list.Items[0].MaxSeq != 2 || list.Items[0].LastMsg == nil {
		t.Fatalf("list = %+v", list)
	}
	if second := aiNewChat(t, srv, tok); second.ID == chat.ID {
		t.Fatal("chat with messages reused as new chat")
	}

	if r := aiDo(t, srv, tok, http.MethodDelete, path, nil); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.status, r.body)
	}
	for {
		f := aiNext(t, c, protocol.FrameEventPush)
		if ev := decode[protocol.ConvSettingsEvent](t, f.D); ev.Kind == protocol.EventConvSettings {
			if ev.ConvID != chat.ID || ev.HiddenSeq != 2 {
				t.Fatalf("conv_settings = %+v", ev)
			}
			break
		}
	}
	list = aiOK[protocol.AIChatListResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/chats", nil), http.StatusOK)
	if len(list.Items) != 0 {
		t.Fatalf("deleted chat still listed: %+v", list)
	}
	if r := aiDo(t, srv, tok, http.MethodDelete, path, nil); r.status != http.StatusNoContent {
		t.Fatalf("delete again = %d", r.status)
	}
	apiErr(t, aiDo(t, srv, ln, http.MethodDelete, path, nil), http.StatusNotFound, protocol.CodeNotFound)
}

func TestAIKBAskInChat(t *testing.T) {
	_, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	tok := l.AccessToken
	chat := aiNewChat(t, srv, tok)
	req := aiKBInChat(chat.ID, 1, "出差住宿超标怎么报销")
	r := aiOK[protocol.AITaskStarted](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", req), http.StatusOK)
	if !strings.HasPrefix(r.TaskID, "ait_") || r.State != protocol.AITaskStreaming || r.Question == nil ||
		r.Question.Seq != 1 || r.Question.ID != req.MsgID || r.Question.SenderID != 9 {
		t.Fatalf("started = %+v", r)
	}
	ds, others := aiUntil(t, c, r.TaskID)
	aiCheckStream(t, ds, protocol.AITaskDone)
	if ds[0].ConvID != chat.ID || ds[0].ReplyTo == nil || ds[0].ReplyTo.Seq != 1 || ds[0].MsgID == "" ||
		ds[0].Feature != protocol.AIFeatureKB || ds[len(ds)-1].Result != nil || *ds[len(ds)-1].QuotaUsedPct < 12 {
		t.Fatalf("frames = %+v", ds)
	}
	// 提问的 msg.push 和自动取标题的事件先到。
	if len(others) != 2 || others[0].T != protocol.FrameMsgPush || others[1].T != protocol.FrameEventPush ||
		decode[protocol.AIChatUpdatedEvent](t, others[1].D).Title != "出差住宿超标怎么报销" {
		t.Fatalf("other frames = %+v", others)
	}
	ans := decode[protocol.Message](t, aiNext(t, c, protocol.FrameMsgPush).D)
	content := decode[protocol.MarkdownContent](t, ans.Content)
	if ans.ID != ds[0].MsgID || ans.Seq != 2 || ans.SenderKind != protocol.SenderApp || ans.SenderID != 1 ||
		ans.Kind != protocol.MsgKindMarkdown || content.Text != aiJoin(ds) || ans.AI == nil || ans.AI.Finish != "done" ||
		ans.AI.KB == nil || ans.AI.KB.SpaceCount != 4 || len(ans.AI.Sources) == 0 ||
		ans.AI.Sources[0].FileName != "差旅费管理办法.pdf" || ans.AI.Sources[0].Page != 3 || ans.AI.ReplyTo.MsgID != req.MsgID {
		t.Fatalf("answer = %+v %s", ans, ans.Content)
	}

	task := aiOK[protocol.AITask](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/tasks/"+r.TaskID, nil), http.StatusOK)
	if task.State != "done" || task.Text != content.Text || task.FinishedAt == nil || task.AI == nil || task.Model == nil || task.SpaceIDs == nil || len(*task.SpaceIDs) != 0 {
		t.Fatalf("task = %+v", task)
	}
	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	apiErr(t, aiDo(t, srv, ln, http.MethodGet, "/api/v1/ai/tasks/"+r.TaskID, nil), http.StatusNotFound, protocol.CodeNotFound)

	// 重发同一提问 ID：不再写入，返回同一个任务。
	again := aiOK[protocol.AITaskStarted](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", req), http.StatusOK)
	if again.TaskID != r.TaskID || again.Question == nil || again.Question.Seq != 1 {
		t.Fatalf("resend = %+v", again)
	}
	aiPong(t, c)

	for _, tc := range []struct {
		name string
		req  protocol.AIKBAskRequest
		code string
	}{
		{"不是 AI 对话", aiKBInChat(1024, 2, "问题"), protocol.CodeInvalidRequest},
		{"没有提问 ID", protocol.AIKBAskRequest{Question: "问题", ConvID: chat.ID}, protocol.CodeInvalidRequest},
		{"问题为空", aiKBInChat(chat.ID, 3, " "), protocol.CodeInvalidRequest},
		{"问题超长", aiKBInChat(chat.ID, 4, strings.Repeat("问", 2001)), protocol.CodeInvalidRequest},
		{"没有权限的空间", protocol.AIKBAskRequest{Question: "值班", ConvID: chat.ID, MsgID: msgID(5), SpaceIDs: []int64{7}}, protocol.CodeNotFound},
		{"既不在对话里也不问文件", protocol.AIKBAskRequest{Question: "值班"}, protocol.CodeInvalidRequest},
	} {
		if e := decode[protocol.ErrorBody](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", tc.req).body).Err; e.Code != tc.code {
			t.Errorf("%s: got %+v, want %s", tc.name, e, tc.code)
		}
	}
}

func TestAIKBAskFile(t *testing.T) {
	_, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	l2 := login(t, srv, "IT0021", protocol.PlatformAndroid)
	c2 := authed(t, srv, l2)
	tok := l.AccessToken
	ask := func(q string, fileID int64) result {
		return aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", protocol.AIKBAskRequest{Question: q, FileID: fileID})
	}
	r := aiOK[protocol.AITaskStarted](t, ask("机房温度有什么要求", 5604), http.StatusOK)
	ds, _ := aiUntil(t, c, r.TaskID)
	aiCheckStream(t, ds, protocol.AITaskDone)
	res := ds[len(ds)-1].Result
	if res == nil || res.AI.KB == nil || res.AI.KB.FileID != 5604 || len(res.AI.Sources) != 2 || res.AI.Sources[0].Page != 2 ||
		!strings.Contains(res.Text, "18℃") || res.Text != aiJoin(ds) || ds[0].ConvID != 0 || ds[0].MsgID != "" {
		t.Fatalf("result = %+v", res)
	}
	if v := aiOK[protocol.AITask](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/tasks/"+r.TaskID, nil), http.StatusOK); v.SpaceIDs != nil {
		t.Errorf("问一个文件的检索范围 = %v", *v.SpaceIDs)
	}
	aiPong(t, c2) // 只推给发起请求的终端

	r = aiOK[protocol.AITaskStarted](t, ask("今天午饭吃啥", 5604), http.StatusOK)
	ds, _ = aiUntil(t, c, r.TaskID)
	if res := ds[len(ds)-1].Result; res == nil || res.Text != "文件库里没有找到相关内容" || !res.AI.KB.NoAnswer || len(res.AI.Sources) != 0 {
		t.Fatalf("no answer = %+v", ds)
	}

	for _, tc := range []struct {
		file   int64
		status string
		skip   string
	}{{5606, "pending", ""}, {5608, "skipped", "unsupported"}} {
		e := apiErr(t, ask("拓扑", tc.file), http.StatusConflict, protocol.CodeAIKBNotIndexed)
		if e.Details["status"] != tc.status || (tc.skip != "" && e.Details["skip_reason"] != tc.skip) {
			t.Errorf("file %d: details = %v", tc.file, e.Details)
		}
	}
	apiErr(t, ask("报销", 5607), http.StatusNotFound, protocol.CodeNotFound) // 综合办公室空间，王强不是成员
	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	e := apiErr(t, aiDo(t, srv, ln, http.MethodPost, "/api/v1/ai/kb/ask", protocol.AIKBAskRequest{Question: "报销", FileID: 5607}),
		http.StatusConflict, protocol.CodeAIKBNotIndexed)
	if e.Details["status"] != "failed" {
		t.Errorf("5607 details = %v", e.Details)
	}
	apiErr(t, ask("差旅", 5200), http.StatusNotFound, protocol.CodeNotFound) // 聊天附件不在知识库里
	zw := login(t, srv, "IT0012", protocol.PlatformWindows).AccessToken
	apiErr(t, aiDo(t, srv, zw, http.MethodPost, "/api/v1/ai/kb/ask", protocol.AIKBAskRequest{Question: "VPN", FileID: 5611}),
		http.StatusNotFound, protocol.CodeNotFound) // 王强的个人空间
}

func TestAISummaryAndForward(t *testing.T) {
	s, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	c2 := authed(t, srv, login(t, srv, "IT0021", protocol.PlatformAndroid))
	tok := l.AccessToken
	sum := func(convID int64, rng string) result {
		return aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/summary", protocol.AISummaryRequest{ConvID: convID, Range: rng})
	}
	r := aiOK[protocol.AITaskStarted](t, sum(1024, "unread"), http.StatusOK)
	ds, _ := aiUntil(t, c, r.TaskID)
	aiCheckStream(t, ds, protocol.AITaskDone)
	res := ds[len(ds)-1].Result
	if ds[0].ConvID != 1024 || res == nil || res.AI.Summary == nil || res.AI.Summary.MsgCount != 3 || res.AI.Summary.Range != "unread" ||
		!strings.Contains(res.Text, "明天上午十点评审") || res.AI.Feature != "summary" || res.AI.Finish != "done" {
		t.Fatalf("summary = %+v", ds[len(ds)-1])
	}
	aiPong(t, c2)
	// 今天的：昨天直连时发、今天才补传的不算。
	today := func() *protocol.AITaskResult {
		t.Helper()
		ds, _ := aiUntil(t, c, aiOK[protocol.AITaskStarted](t, sum(1024, "today"), http.StatusOK).TaskID)
		return ds[len(ds)-1].Result
	}
	aiLate(s, s.convs[1024], 98, 14*time.Hour, "昨晚直连时说的")
	ds, _ = aiUntil(t, c, aiOK[protocol.AITaskStarted](t, sum(1024, "unread"), http.StatusOK).TaskID)
	if got := ds[len(ds)-1].Result.Text; !strings.Contains(got, "共有 4 条消息") || strings.Contains(got, "昨晚直连时说的") { // 只列最近发出的 3 条
		t.Errorf("补传的没有排在前面：%q", got)
	}
	before := today()
	s.mu.Lock()
	cv := s.convs[1024]
	late := cv.msgs[len(cv.msgs)-1]
	late.Seq, late.ID, late.Origin, late.HLC = late.Seq+1, msgID(99), protocol.MsgOriginP2P, strconv.FormatInt(late.CreatedAt.Add(-26*time.Hour).UnixMilli()<<16, 10)
	late.Content = mustJSON(protocol.TextContent{Text: "昨天直连时说的"})
	cv.msgs = append(cv.msgs, late)
	s.mu.Unlock()
	if after := today(); after.AI.Summary.MsgCount != before.AI.Summary.MsgCount || strings.Contains(after.Text, "昨天直连时说的") {
		t.Errorf("今天的带了昨天发的：%d 条变成 %d 条，%q", before.AI.Summary.MsgCount, after.AI.Summary.MsgCount, after.Text)
	}
	s.mu.Lock()
	cv.msgs = cv.msgs[:len(cv.msgs)-1]
	s.mu.Unlock()

	apiErr(t, sum(2048, "unread"), http.StatusBadRequest, protocol.CodeAINoContent)
	apiErr(t, sum(2050, "unread"), http.StatusForbidden, protocol.CodeNotMember)
	apiErr(t, sum(1024, "week"), http.StatusBadRequest, protocol.CodeInvalidRequest)
	s.mu.Lock()
	s.convs[1101].members[9].status = protocol.ConvStatusLeft
	s.mu.Unlock()
	apiErr(t, sum(1101, "today"), http.StatusForbidden, protocol.CodeNotMember)
	s.mu.Lock()
	s.convs[1101].members[9].status = ""
	s.mu.Unlock()

	// 转发总结：服务端写入目标会话，保留“由 AI 生成”标识。
	zl := authed(t, srv, login(t, srv, "IT0012", protocol.PlatformWindows))
	fw := protocol.AIForwardRequest{TaskID: r.TaskID, Targets: []protocol.AIForwardTarget{{ConvID: 1101, MsgID: msgID(1)}}}
	out := aiOK[protocol.AIForwardResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/forward", fw), http.StatusOK)
	m := out.Items[0]
	if len(out.Items) != 1 || m.ConvID != 1101 || m.SenderID != 9 || m.Kind != protocol.MsgKindText || m.AI == nil ||
		!m.AI.Forwarded || m.AI.Feature != "summary" || m.AI.ReplyTo != nil || m.AI.Summary == nil {
		t.Fatalf("forward = %+v", out)
	}
	if p := decode[protocol.Message](t, aiNext(t, zl, protocol.FrameMsgPush).D); p.ID != msgID(1) || p.AI == nil {
		t.Fatalf("push = %+v", p)
	}
	again := aiOK[protocol.AIForwardResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/forward", fw), http.StatusOK)
	if again.Items[0].Seq != m.Seq {
		t.Fatalf("resend wrote again: %+v", again)
	}
	chat := aiNewChat(t, srv, tok)
	target := func(convID int64, n int) []protocol.AIForwardTarget {
		return []protocol.AIForwardTarget{{ConvID: convID, MsgID: msgID(n)}}
	}
	for _, tc := range []struct {
		name   string
		req    protocol.AIForwardRequest
		status int
		code   string
	}{
		{"不是成员", protocol.AIForwardRequest{TaskID: r.TaskID, Targets: target(2050, 2)}, 403, protocol.CodeNotMember},
		{"全员禁言", protocol.AIForwardRequest{TaskID: r.TaskID, Targets: target(1102, 3)}, 403, protocol.CodeConvMuted},
		{"应用会话", protocol.AIForwardRequest{TaskID: r.TaskID, Targets: target(chat.ID, 4)}, 400, protocol.CodeInvalidRequest},
		{"两个都填", protocol.AIForwardRequest{TaskID: r.TaskID, MsgID: msgID(1), Targets: target(1101, 5)}, 400, protocol.CodeInvalidRequest},
		{"超过 9 个", protocol.AIForwardRequest{TaskID: r.TaskID, Targets: make([]protocol.AIForwardTarget, 10)}, 400, protocol.CodeInvalidRequest},
		{"任务不存在", protocol.AIForwardRequest{TaskID: "ait_x", Targets: target(1101, 6)}, 404, protocol.CodeNotFound},
		{"不是 AI 消息", protocol.AIForwardRequest{MsgID: "0193f2c4-0400-7000-8000-000000000001", Targets: target(1101, 7)}, 404, protocol.CodeNotFound},
		{"ID 被别的会话用过", protocol.AIForwardRequest{TaskID: r.TaskID, Targets: target(2048, 1)}, 409, protocol.CodeConflict},
	} {
		apiErr(t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/forward", tc.req), tc.status, tc.code)
	}

	many := func(targets ...protocol.AIForwardTarget) map[string]any {
		t.Helper()
		e := apiErr(t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/forward", protocol.AIForwardRequest{TaskID: r.TaskID, Targets: targets}), 400, protocol.CodeInvalidRequest)
		return e.Details["fields"].(map[string]any)
	}
	if f := many(protocol.AIForwardTarget{ConvID: 1101, MsgID: msgID(8)}, protocol.AIForwardTarget{ConvID: 2048, MsgID: msgID(8)}, protocol.AIForwardTarget{ConvID: 1101, MsgID: msgID(9)}); len(f) != 2 || f["targets[1].msg_id"] != "duplicate" || f["targets[2].conv_id"] != "duplicate" {
		t.Errorf("目标重复 = %v", f)
	}
	s.mu.Lock()
	s.convs[1101].members[9].status = protocol.ConvStatusLeft
	s.mu.Unlock()
	apiErr(t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/forward", protocol.AIForwardRequest{TaskID: r.TaskID, Targets: target(1101, 8)}), http.StatusForbidden, protocol.CodeNotMember)
	s.mu.Lock()
	s.convs[1101].members[9].status = ""
	s.mu.Unlock()
	// 转发出来的总结再逐条转发，还是 text。
	each := aiOK[protocol.ConvForwardResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/convs/1101/forward",
		protocol.ConvForwardRequest{ID: msgID(30), MsgIDs: []string{msgID(1)}, Mode: "each", TargetConvIDs: []int64{2048}}), http.StatusOK)
	if len(each.Items) != 1 || each.Items[0].Err != nil {
		t.Fatalf("逐条转发 = %+v", each)
	}
	s.mu.Lock()
	if last := s.convs[2048].msgs[len(s.convs[2048].msgs)-1]; last.Kind != protocol.MsgKindText || last.AI == nil || !last.AI.Forwarded || !strings.Contains(string(last.Content), "明天上午十点评审") {
		t.Errorf("总结再逐条转发 = %+v", last)
	}
	s.mu.Unlock()

	// 转发 AI 回答：markdown，内容同原消息。
	kb := aiOK[protocol.AITaskStarted](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", aiKBInChat(chat.ID, 20, "值班表什么时候报")), http.StatusOK)
	ds, _ = aiUntil(t, c, kb.TaskID)
	out = aiOK[protocol.AIForwardResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/forward",
		protocol.AIForwardRequest{MsgID: ds[0].MsgID, Targets: target(2048, 21)}), http.StatusOK)
	if m := out.Items[0]; m.Kind != protocol.MsgKindMarkdown || m.AI == nil || !m.AI.Forwarded || len(m.AI.Sources) == 0 || m.SenderKind != "user" {
		t.Fatalf("forward answer = %+v", m)
	}
	// 撤回后和 content 一样不再返回 ai。
	ok[protocol.MsgRecallResponse](t, authed(t, srv, l).request(protocol.FrameMsgRecall, protocol.MsgRecallRequest{ConvID: 2048, MsgID: msgID(21)}))
	h := aiOK[protocol.ConvHistoryResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/convs/2048/messages?msg_ids="+msgID(21), nil), http.StatusOK)
	if m := h.Items[0]; m.Recalled == nil || m.Content != nil || m.AI != nil {
		t.Fatalf("recalled = %+v", m)
	}
}

// aiLate 在 cv 里补传一条以前直连时发的文字消息，before 是多久以前发的。
func aiLate(s *Server, cv *conv, n int, before time.Duration, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := cv.msgs[len(cv.msgs)-1]
	m.Seq, m.ID, m.Origin, m.HLC = m.Seq+1, msgID(n), protocol.MsgOriginP2P, strconv.FormatInt(m.CreatedAt.Add(-before).UnixMilli()<<16, 10)
	m.Kind, m.Content = protocol.MsgKindText, mustJSON(protocol.TextContent{Text: text})
	cv.msgs = append(cv.msgs, m)
}

func TestAIWriting(t *testing.T) {
	s, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	tok := l.AccessToken
	write := func(token string, req protocol.AIWritingRequest) result {
		return aiDo(t, srv, token, http.MethodPost, "/api/v1/ai/writing", req)
	}
	r := aiOK[protocol.AITaskStarted](t, write(tok, protocol.AIWritingRequest{Scene: "chat", Action: "polish", Text: "明天开会"}), http.StatusOK)
	ds, _ := aiUntil(t, c, r.TaskID)
	aiCheckStream(t, ds, protocol.AITaskDone)
	if res := ds[len(ds)-1].Result; ds[0].Action != "polish" || ds[0].ConvID != 0 || res == nil || !strings.Contains(res.Text, "明天开会") ||
		res.AI.Feature != "writing" {
		t.Fatalf("polish = %+v", ds)
	}
	r = aiOK[protocol.AITaskStarted](t, write(tok, protocol.AIWritingRequest{Scene: "chat", Action: "reply", ConvID: 1024}), http.StatusOK)
	ds, _ = aiUntil(t, c, r.TaskID)
	if ds[0].ConvID != 1024 || !strings.Contains(ds[len(ds)-1].Result.Text, "明天上午十点评审") {
		t.Fatalf("reply = %+v", ds)
	}
	aiLate(s, s.convs[1024], 98, 14*time.Hour, "昨晚说的") // 补传的旧消息不是最后一条
	r = aiOK[protocol.AITaskStarted](t, write(tok, protocol.AIWritingRequest{Scene: "chat", Action: "reply", ConvID: 1024}), http.StatusOK)
	if ds, _ = aiUntil(t, c, r.TaskID); !strings.Contains(ds[len(ds)-1].Result.Text, "明天上午十点评审") {
		t.Errorf("补传以后 reply = %q", ds[len(ds)-1].Result.Text)
	}

	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken // 部门管理员能发布公告
	draft := protocol.AIWritingRequest{Scene: "notice", Action: "draft", Instruction: "元旦值班安排"}
	aiOK[protocol.AITaskStarted](t, write(ln, draft), http.StatusOK)
	zw := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	apiErr(t, write(zw, draft), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, write(zw, protocol.AIWritingRequest{Scene: "chat", Action: "reply", ConvID: 2050}), http.StatusBadRequest, protocol.CodeAINoContent)
	apiErr(t, write(zw, protocol.AIWritingRequest{Scene: "chat", Action: "reply", ConvID: 2049}), http.StatusForbidden, protocol.CodeNotMember)
	for name, req := range map[string]protocol.AIWritingRequest{
		"场景不对":    {Scene: "mail", Action: "polish", Text: "x"},
		"场景和动作不配": {Scene: "chat", Action: "draft", Instruction: "x"},
		"翻译没有语言":  {Scene: "chat", Action: "translate", Text: "x"},
		"语言不对":    {Scene: "chat", Action: "translate", Text: "x", TargetLang: "fr"},
		"没有文字":    {Scene: "chat", Action: "rewrite"},
		"文字超长":    {Scene: "chat", Action: "rewrite", Text: strings.Repeat("字", 5001)},
		"要求超长":    {Scene: "chat", Action: "rewrite", Text: "x", Instruction: strings.Repeat("字", 501)},
		"起草没有要求":  {Scene: "notice", Action: "draft"},
		"回复没有会话":  {Scene: "chat", Action: "reply"},
	} {
		if e := decode[protocol.ErrorBody](t, write(tok, req).body).Err; e.Code != protocol.CodeInvalidRequest {
			t.Errorf("%s: got %+v", name, e)
		}
	}
}

func TestAIStopQueueAndRateLimit(t *testing.T) {
	s, srv := aiServer(t, aiSlow)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows)
	cw := authed(t, srv, wq)
	ln := login(t, srv, "IT0002", protocol.PlatformWindows)
	zw := login(t, srv, "IT0012", protocol.PlatformWindows)
	cz := authed(t, srv, zw)
	polish := protocol.AIWritingRequest{Scene: "chat", Action: "polish", Text: "明天开会"}
	start := func(token string) protocol.AITaskStarted {
		return aiOK[protocol.AITaskStarted](t, aiDo(t, srv, token, http.MethodPost, "/api/v1/ai/writing", polish), http.StatusOK)
	}
	one := 1
	aiOK[protocol.AIProvider](t, aiDo(t, srv, wq.AccessToken, http.MethodPatch, "/api/v1/admin/ai/providers/1",
		protocol.AIProviderUpdateRequest{MaxConcurrency: &one}), http.StatusOK)

	a, b, z := start(wq.AccessToken), start(ln.AccessToken), start(zw.AccessToken)
	if a.State != "streaming" || b.State != "queued" || b.QueuePos != 1 || z.State != "queued" || z.QueuePos != 2 {
		t.Fatalf("a %+v, b %+v, z %+v", a, b, z)
	}
	if d := decode[protocol.AIDelta](t, aiNext(t, cz, protocol.FrameAIDelta).D); d.State != "queued" || d.QueuePos != 2 {
		t.Fatalf("queued frame = %+v", d)
	}
	apiErr(t, aiDo(t, srv, zw.AccessToken, http.MethodPost, "/api/v1/ai/tasks/"+b.TaskID+"/stop", nil), http.StatusNotFound, protocol.CodeNotFound)
	stopped := aiOK[protocol.AITask](t, aiDo(t, srv, ln.AccessToken, http.MethodPost, "/api/v1/ai/tasks/"+b.TaskID+"/stop", nil), http.StatusOK)
	if stopped.State != "stopped" || stopped.FinishedAt == nil || stopped.Model != nil {
		t.Fatalf("stopped = %+v", stopped)
	}
	if d := decode[protocol.AIDelta](t, aiNext(t, cz, protocol.FrameAIDelta).D); d.State != "queued" || d.QueuePos != 1 {
		t.Fatalf("moved up = %+v", d)
	}

	// 停止生成中的任务：一个字也没生成，结果为空；排在后面的开始生成。
	if d := decode[protocol.AIDelta](t, aiNext(t, cw, protocol.FrameAIDelta).D); d.TaskID != a.TaskID || d.State != "streaming" {
		t.Fatalf("a start = %+v", d)
	}
	stopRes := aiOK[protocol.AITask](t, aiDo(t, srv, wq.AccessToken, http.MethodPost, "/api/v1/ai/tasks/"+a.TaskID+"/stop", nil), http.StatusOK)
	if stopRes.State != "stopped" || stopRes.ChunkNo != 0 || stopRes.AI == nil || stopRes.AI.Finish != "stopped" {
		t.Fatalf("stop = %+v", stopRes)
	}
	if d := decode[protocol.AIDelta](t, aiNext(t, cw, protocol.FrameAIDelta).D); d.State != "stopped" || d.ChunkNo != 0 || d.Result == nil {
		t.Fatalf("a end = %+v", d)
	}
	if d := decode[protocol.AIDelta](t, aiNext(t, cz, protocol.FrameAIDelta).D); d.State != "streaming" || d.Model == nil {
		t.Fatalf("started = %+v", d)
	}
	again := aiOK[protocol.AITask](t, aiDo(t, srv, wq.AccessToken, http.MethodPost, "/api/v1/ai/tasks/"+a.TaskID+"/stop", nil), http.StatusOK)
	if again.State != "stopped" {
		t.Fatalf("stop again = %+v", again)
	}

	// 生成了一部分再停止：已生成的部分作为结果给出。
	s.mu.Lock()
	tz := aiSt(s).tasks[z.TaskID]
	s.aiStep(tz)
	s.mu.Unlock()
	stopRes = aiOK[protocol.AITask](t, aiDo(t, srv, zw.AccessToken, http.MethodPost, "/api/v1/ai/tasks/"+z.TaskID+"/stop", nil), http.StatusOK)
	if stopRes.ChunkNo != 1 || stopRes.Text == "" {
		t.Fatalf("partial stop = %+v", stopRes)
	}

	// 频率限制：每人同时最多 3 个未结束的任务。
	ten := 10
	aiOK[protocol.AIProvider](t, aiDo(t, srv, wq.AccessToken, http.MethodPatch, "/api/v1/admin/ai/providers/1",
		protocol.AIProviderUpdateRequest{MaxConcurrency: &ten}), http.StatusOK)
	for i := 0; i < 3; i++ {
		start(wq.AccessToken)
	}
	r := aiDo(t, srv, wq.AccessToken, http.MethodPost, "/api/v1/ai/writing", polish)
	apiErr(t, r, http.StatusTooManyRequests, protocol.CodeRateLimited)
	if r.status != http.StatusTooManyRequests {
		t.Fatal("want 429")
	}
}

func TestAIRegenerate(t *testing.T) {
	_, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	tok := l.AccessToken
	chat := aiNewChat(t, srv, tok)
	q := aiKBInChat(chat.ID, 1, "密码忘了怎么办")
	r := aiOK[protocol.AITaskStarted](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", q), http.StatusOK)
	first, _ := aiUntil(t, c, r.TaskID)
	aiNext(t, c, protocol.FrameMsgPush)

	regen := func(token string, req protocol.AIRegenerateRequest) result {
		return aiDo(t, srv, token, http.MethodPost, "/api/v1/ai/chat/regenerate", req)
	}
	r = aiOK[protocol.AITaskStarted](t, regen(tok, protocol.AIRegenerateRequest{MsgID: q.MsgID, ModelID: "1:qwen2.5-7b-instruct"}), http.StatusOK)
	ds, _ := aiUntil(t, c, r.TaskID)
	if ds[0].Feature != "chat" || ds[0].Model.Name != "qwen2.5-7b-instruct" || ds[0].Model.Fallback || ds[0].ReplyTo.MsgID != q.MsgID {
		t.Fatalf("regenerate = %+v", ds[0])
	}
	task := func() protocol.AITask {
		t.Helper()
		return aiOK[protocol.AITask](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/tasks/"+r.TaskID, nil), http.StatusOK)
	}
	if v := task(); v.SpaceIDs != nil {
		t.Errorf("对话模式的检索范围 = %v", *v.SpaceIDs)
	}
	ans := decode[protocol.Message](t, aiNext(t, c, protocol.FrameMsgPush).D)
	if ans.Seq != 3 || ans.AI.ReplyTo.Seq != 1 || ans.AI.Feature != "chat" {
		t.Fatalf("answer = %+v", ans)
	}
	r = aiOK[protocol.AITaskStarted](t, regen(tok, protocol.AIRegenerateRequest{MsgID: q.MsgID, Feature: "kb", SpaceIDs: []int64{3}}), http.StatusOK)
	ds, _ = aiUntil(t, c, r.TaskID)
	ans = decode[protocol.Message](t, aiNext(t, c, protocol.FrameMsgPush).D)
	if ds[0].Feature != "kb" || ans.AI.KB == nil || len(ans.AI.KB.SpaceIDs) != 1 || ans.AI.KB.SpaceCount != 1 || ans.AI.Sources[0].FileID != 5603 {
		t.Fatalf("kb answer = %+v", ans.AI)
	}
	if v := task(); v.SpaceIDs == nil || !slices.Equal(*v.SpaceIDs, []int64{3}) {
		t.Errorf("任务的检索范围 = %+v", v)
	}

	apiErr(t, regen(tok, protocol.AIRegenerateRequest{MsgID: first[0].MsgID}), http.StatusNotFound, protocol.CodeNotFound) // 回答不是提问
	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	apiErr(t, regen(ln, protocol.AIRegenerateRequest{MsgID: q.MsgID}), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, regen(tok, protocol.AIRegenerateRequest{MsgID: q.MsgID, Feature: "writing"}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	e := apiErr(t, regen(tok, protocol.AIRegenerateRequest{MsgID: q.MsgID, ModelID: "3:deepseek-chat"}), http.StatusForbidden, protocol.CodeAIModelNotAllowed)
	if e.Details["model_id"] != "3:deepseek-chat" {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestAIDeleteChatStopsTask(t *testing.T) {
	_, srv := aiServer(t, aiSlow)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	tok := l.AccessToken
	chat := aiNewChat(t, srv, tok)
	r := aiOK[protocol.AITaskStarted](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/kb/ask", aiKBInChat(chat.ID, 1, "值班")), http.StatusOK)
	aiNext(t, c, protocol.FrameMsgPush)
	aiNext(t, c, protocol.FrameEventPush)
	if d := decode[protocol.AIDelta](t, aiNext(t, c, protocol.FrameAIDelta).D); d.State != "streaming" {
		t.Fatalf("start = %+v", d)
	}
	if r := aiDo(t, srv, tok, http.MethodDelete, fmt.Sprint("/api/v1/ai/chats/", chat.ID), nil); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d", r.status)
	}
	if d := decode[protocol.AIDelta](t, aiNext(t, c, protocol.FrameAIDelta).D); d.TaskID != r.TaskID || d.State != "stopped" {
		t.Fatalf("stopped = %+v", d)
	}
	aiNext(t, c, protocol.FrameEventPush) // conv_settings
	aiPong(t, c)                          // 没有写入回答
}

// TestAIMsgSendHooks 模拟 ws.go 的 msg.send 调用 AI 的两个挂钩：AI 对话里提问、群里 @AI 助手。
func TestAIMsgSendHooks(t *testing.T) {
	s, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	cz := authed(t, srv, login(t, srv, "IT0012", protocol.PlatformWindows))
	tok := l.AccessToken
	chat := aiNewChat(t, srv, tok)

	// send 按 ws.go msgSend 的顺序：检查、写入、开始回答。
	send := func(convID int64, n int, kind string, content any, modelID string) *apiError {
		s.mu.Lock()
		defer s.mu.Unlock()
		cv := s.convs[convID]
		req := protocol.MsgSendRequest{ID: msgID(n), ConvID: convID, Kind: kind, Content: mustJSON(content), ModelID: modelID}
		if e := s.aiCheckMsgSend(cv, 9, req); e != nil {
			return e
		}
		msg := s.newMsg(cv, 9, kind, req.Content)
		msg.ID = req.ID
		s.appendMsg(cv, msg, nil, nil)
		s.aiOnMsgSent(cv, msg, modelID)
		return nil
	}
	if e := send(chat.ID, 1, protocol.MsgKindImage, protocol.ImageContent{File: protocol.FileRef{ID: 5202}}, ""); e == nil ||
		e.Code != protocol.CodeInvalidRequest {
		t.Fatalf("image to AI: %+v", e)
	}
	if e := send(chat.ID, 2, protocol.MsgKindText, protocol.TextContent{Text: "x"}, "9:none"); e == nil || e.Code != protocol.CodeAIModelNotAllowed {
		t.Fatalf("bad model: %+v", e)
	}
	if e := send(chat.ID, 3, protocol.MsgKindText, protocol.TextContent{Text: "帮我把会议纪要改得正式一些"}, ""); e != nil {
		t.Fatal(e)
	}
	aiNext(t, c, protocol.FrameMsgPush)
	ev := decode[protocol.AIChatUpdatedEvent](t, aiNext(t, c, protocol.FrameEventPush).D)
	if ev.Title != "帮我把会议纪要改得正式一些" {
		t.Fatalf("auto title = %+v", ev)
	}
	f := aiNext(t, c, protocol.FrameAIDelta)
	ds, _ := aiUntil(t, c, decode[protocol.AIDelta](t, f.D).TaskID)
	ans := decode[protocol.Message](t, aiNext(t, c, protocol.FrameMsgPush).D)
	if ans.AI == nil || ans.AI.Feature != "chat" || ans.SenderKind != "app" || ans.Seq != 2 || ds[len(ds)-1].State != "done" {
		t.Fatalf("answer = %+v", ans)
	}

	// 群里 @AI 助手：生成过程推给在线的群成员，回答提醒提问人。
	if r := aiMentionAppsErr(s.convs[1024], []int64{1}); r != "" {
		t.Fatalf("mention ai in group: %q", r)
	}
	if aiMentionAppsErr(s.convs[2048], []int64{1}) != "not_group" || aiMentionAppsErr(s.convs[1024], []int64{5}) != "not_found" {
		t.Fatal("mention_apps check")
	}
	aiLate(s, s.convs[1024], 97, 365*24*time.Hour, "机密文件怎么归档") // 补传的旧消息不在最近发出的 20 条里
	if e := send(1024, 4, protocol.MsgKindText, protocol.TextContent{Text: "@AI 助手 上周定的发布窗口是哪天？", MentionApps: []int64{1}}, ""); e != nil {
		t.Fatal(e)
	}
	aiNext(t, cz, protocol.FrameMsgPush)
	f = aiNext(t, cz, protocol.FrameAIDelta)
	start := decode[protocol.AIDelta](t, f.D)
	if start.ConvID != 1024 || start.ReplyTo == nil || start.ReplyTo.SenderID != 9 || start.ReplyTo.Seq != 358 {
		t.Fatalf("group start = %+v", start)
	}
	aiUntil(t, cz, start.TaskID)
	ans = decode[protocol.Message](t, aiNext(t, cz, protocol.FrameMsgPush).D)
	if ans.Seq != 359 || ans.AI == nil || ans.AI.Sensitive || ans.AI.ContextMsgCount != 20 || ans.AI.ReplyTo.SenderID != 9 {
		t.Fatalf("group answer = %+v", ans.AI)
	}
	aiNext(t, c, protocol.FrameMsgPush)
	aiUntil(t, c, start.TaskID)
	aiNext(t, c, protocol.FrameMsgPush)
	// 群里的任务，能看到提问的成员也能查。
	zt := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	aiOK[protocol.AITask](t, aiDo(t, srv, zt, http.MethodGet, "/api/v1/ai/tasks/"+start.TaskID, nil), http.StatusOK)
	for _, v := range ok[protocol.SyncConvsResponse](t, c.request(protocol.FrameSyncConvs, struct{}{})).Items {
		if v.ID == 1024 && v.MentionSeq != 359 {
			t.Fatalf("mention_seq = %d", v.MentionSeq)
		}
	}

	// 不能回答时只给提问人推一帧 error，群消息照常发出。
	s.mu.Lock()
	aiSt(s).settings.dailyLimit = 1000
	s.mu.Unlock()
	if e := send(1024, 5, protocol.MsgKindText, protocol.TextContent{Text: "@AI 助手 在吗", MentionApps: []int64{1}}, ""); e != nil {
		t.Fatal(e)
	}
	aiNext(t, c, protocol.FrameMsgPush)
	d := decode[protocol.AIDelta](t, aiNext(t, c, protocol.FrameAIDelta).D)
	if d.State != "error" || d.Err == nil || d.Err.Code != protocol.CodeAIQuotaExceeded || d.ReplyTo.Seq != 360 {
		t.Fatalf("error frame = %+v", d)
	}
	aiNext(t, cz, protocol.FrameMsgPush)
	aiPong(t, cz)
}

// 提问撤回就停下、回答撤回后查不到，退群的人不再收到，群解散了不写回答。
func TestAIRecallAndLeave(t *testing.T) {
	s, srv := aiServer(t, aiSlow)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	zl := login(t, srv, "IT0012", protocol.PlatformWindows)
	cz := authed(t, srv, zl)
	drain := func(c *client) (out []string) { // 到现在为止收到的帧
		t.Helper()
		c.write(`{"t":"ping"}`)
		for f := c.read(); f.T != protocol.FramePong; f = c.read() {
			if d := decode[protocol.AIDelta](t, f.D); f.T == protocol.FrameAIDelta {
				out = append(out, d.State+d.Text)
			} else if m := decode[protocol.Message](t, f.D); f.T == protocol.FrameMsgPush {
				out = append(out, m.SenderKind)
			}
		}
		return out
	}
	ask := func(n int) *aiTask {
		t.Helper()
		ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, protocol.MsgSendRequest{ID: msgID(n), ConvID: 1101, Kind: protocol.MsgKindText,
			Content: mustJSON(protocol.TextContent{Text: "@AI 助手 几点？", MentionApps: []int64{1}})}))
		id := decode[protocol.AIDelta](t, aiNext(t, c, protocol.FrameAIDelta).D).TaskID
		s.mu.Lock()
		x := aiSt(s).tasks[id]
		s.aiStep(x)
		s.mu.Unlock()
		aiNext(t, c, protocol.FrameAIDelta)
		return x
	}
	finish := func(x *aiTask) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for x.finishedAt == nil {
			s.aiStep(x)
		}
	}
	recall := func(id string) {
		t.Helper()
		ok[protocol.MsgRecallResponse](t, c.request(protocol.FrameMsgRecall, protocol.MsgRecallRequest{ConvID: 1101, MsgID: id}))
	}
	see := func(x *aiTask, state string) {
		t.Helper()
		if v := aiOK[protocol.AITask](t, aiDo(t, srv, zl.AccessToken, http.MethodGet, "/api/v1/ai/tasks/"+x.id, nil), http.StatusOK); v.State != state || v.Text != "" || v.AI != nil {
			t.Fatalf("撤回以后查到 %+v", v)
		}
	}

	x := ask(1)
	drain(cz)
	recall(msgID(1))
	if got := fmt.Sprint(drain(cz)); got != "[system stopped]" {
		t.Fatalf("撤回提问 = %s", got)
	}
	see(x, "stopped")
	drain(c)
	x = ask(2)
	finish(x)
	drain(c)
	recall(x.msgID)
	see(x, "done")

	drain(c)
	drain(cz)
	x = ask(3)
	convNoContent(t, convDo(t, srv, zl.AccessToken, http.MethodPost, "/1101/leave", nil))
	drain(cz)
	drain(c)
	s.mu.Lock()
	s.aiStep(x)
	s.mu.Unlock()
	if got, left := drain(c), drain(cz); len(got) != 1 || len(left) != 0 {
		t.Fatalf("退群以后，提问人收到 %v，退群的收到 %v", got, left)
	}
	apiErr(t, aiDo(t, srv, zl.AccessToken, http.MethodGet, "/api/v1/ai/tasks/"+x.id, nil), http.StatusNotFound, protocol.CodeNotFound)
	convNoContent(t, convDo(t, srv, l.AccessToken, http.MethodPost, "/1101/dissolve", nil))
	finish(x)
	// 接口只给到解散为止，后面写的看不到，所以直接看会话。
	s.mu.Lock()
	defer s.mu.Unlock()
	if ms := s.convs[1101].msgs; ms[len(ms)-1].SenderKind != protocol.SenderSystem {
		t.Fatalf("解散以后还写了 %+v", ms[len(ms)-1])
	}
}

func TestAIPublicSwitchAndSensitive(t *testing.T) {
	s, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	tok := l.AccessToken
	post := func(path string, body any) result { return aiDo(t, srv, tok, http.MethodPost, path, body) }

	e := apiErr(t, post("/api/v1/admin/ai/public/enable", protocol.AIPublicEnableRequest{ApprovalNo: "保密〔2027〕3 号"}),
		http.StatusBadRequest, protocol.CodeAIPublicConfirmRequired)
	if fmt.Sprint(e.Details["missing"]) != "[acknowledged]" {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, post("/api/v1/admin/ai/providers/3/test", nil), http.StatusConflict, protocol.CodeAIPublicDisabled)
	sw := aiOK[protocol.AIPublicSwitch](t, post("/api/v1/admin/ai/public/enable",
		protocol.AIPublicEnableRequest{ApprovalNo: "保密〔2027〕3 号", Acknowledged: true}), http.StatusOK)
	if !sw.Enabled || sw.ApprovalNo != "保密〔2027〕3 号" || sw.ChangedBy == nil || sw.ChangedBy.ID != 9 {
		t.Fatalf("switch = %+v", sw)
	}
	if r := aiOK[protocol.AIProviderTestResponse](t, post("/api/v1/admin/ai/providers/3/test", nil), http.StatusOK); !r.OK || r.Model != "deepseek-chat" {
		t.Fatalf("test = %+v", r)
	}

	// 公网对信息技术部开放：王强能选 deepseek-chat，周敏不能。
	m := aiOK[protocol.AIModelsResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/models?feature=chat", nil), http.StatusOK)
	if len(m.Items[0].Models) != 3 || m.Items[0].Models[2].ModelID != "3:deepseek-chat" || !m.Items[0].Models[2].IsPublic {
		t.Fatalf("models = %+v", m)
	}
	st := aiOK[protocol.AIStatusResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/status", nil), http.StatusOK)
	if !st.Features[0].MayUsePublic || st.Features[1].MayUsePublic {
		t.Fatalf("may_use_public = %+v", st.Features)
	}
	zm := login(t, srv, "BG0041", protocol.PlatformWeb).AccessToken
	m = aiOK[protocol.AIModelsResponse](t, aiDo(t, srv, zm, http.MethodGet, "/api/v1/ai/models?feature=chat", nil), http.StatusOK)
	if len(m.Items[0].Models) != 2 {
		t.Fatalf("zhoumin models = %+v", m)
	}

	// 选公网模型：内容命中敏感词时改用内网模型。
	chat := aiNewChat(t, srv, tok)
	ask := func(n int, text string) protocol.AIDelta {
		s.mu.Lock()
		cv := s.convs[chat.ID]
		req := protocol.MsgSendRequest{ID: msgID(n), ConvID: chat.ID, Kind: "text", Content: mustJSON(protocol.TextContent{Text: text}),
			ModelID: "3:deepseek-chat"}
		if e := s.aiCheckMsgSend(cv, 9, req); e != nil {
			s.mu.Unlock()
			t.Fatal(e)
		}
		msg := s.newMsg(cv, 9, "text", req.Content)
		msg.ID = req.ID
		s.appendMsg(cv, msg, nil, nil)
		s.aiOnMsgSent(cv, msg, req.ModelID)
		s.mu.Unlock()
		for {
			if f := c.read(); f.T == protocol.FrameAIDelta {
				d := decode[protocol.AIDelta](t, f.D)
				aiUntil(t, c, d.TaskID)
				return d
			}
		}
	}
	if d := ask(1, "写一段周报"); d.Model.Name != "deepseek-chat" || !d.Model.IsPublic || d.Model.Fallback {
		t.Fatalf("public model = %+v", d.Model)
	}
	if d := ask(2, "这份机密文件怎么归档"); d.Model.IsPublic || !d.Model.SensitiveRerouted || !d.Model.Fallback {
		t.Fatalf("rerouted = %+v", d.Model)
	}
	s.mu.Lock()
	for _, m := range s.convs[chat.ID].msgs {
		if m.AI != nil && m.AI.Sensitive != m.AI.Model.SensitiveRerouted {
			t.Errorf("第 %d 条的标记 = %+v", m.Seq, m.AI)
		}
	}
	s.mu.Unlock()

	// 只配了公网模型时命中敏感词：拒绝。
	aiOK[protocol.AIRoute](t, aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/routes/chat", protocol.AIRouteUpdateRequest{
		Primary: protocol.AIModelRef{ProviderID: 3, Model: "deepseek-chat"}, AllowPublic: true, PublicDeptIDs: []int64{3}}), http.StatusOK)
	s.mu.Lock()
	err := s.aiCheckMsgSend(s.convs[chat.ID], 9, protocol.MsgSendRequest{Kind: "text", Content: mustJSON(protocol.TextContent{Text: "绝密"})})
	s.mu.Unlock()
	if err == nil || err.Code != protocol.CodeAISensitiveBlocked {
		t.Fatalf("sensitive blocked: %+v", err)
	}

	// 关闭公网：只配了公网模型的能力不可用，之前选的公网模型不再可选。
	if sw := aiOK[protocol.AIPublicSwitch](t, post("/api/v1/admin/ai/public/disable", nil), http.StatusOK); sw.Enabled {
		t.Fatalf("disable = %+v", sw)
	}
	st = aiOK[protocol.AIStatusResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/status", nil), http.StatusOK)
	if st.Features[0].Available || st.Features[0].Reason != protocol.AIReasonNotAllowed || !st.Available {
		t.Fatalf("status after disable = %+v", st.Features[0])
	}
	apiErr(t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/summary", protocol.AISummaryRequest{ConvID: 1024, Range: "unread",
		ModelID: "3:deepseek-chat"}), http.StatusForbidden, protocol.CodeAIModelNotAllowed)
}

// 关闭总开关：进行中的按出错结束；排队的重新选模型，自己选了公网模型的不替他换。
func TestAIPublicDisable(t *testing.T) {
	s, srv := aiServer(t, aiSlow)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c, tok := authed(t, srv, l), l.AccessToken
	one := 1
	aiOK[protocol.AIProvider](t, aiDo(t, srv, tok, http.MethodPatch, "/api/v1/admin/ai/providers/3", protocol.AIProviderUpdateRequest{MaxConcurrency: &one}), http.StatusOK)
	aiOK[protocol.AIPublicSwitch](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/public/enable", protocol.AIPublicEnableRequest{ApprovalNo: "1 号", Acknowledged: true}), http.StatusOK)
	aiOK[protocol.AIRoute](t, aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/routes/chat", protocol.AIRouteUpdateRequest{Primary: protocol.AIModelRef{ProviderID: 3, Model: "deepseek-chat"},
		Fallback: &protocol.AIModelRef{ProviderID: 1, Model: "qwen2.5-72b-instruct"}, AllowPublic: true, PublicDeptIDs: []int64{3}, ConfirmPublic: true}), http.StatusOK)
	want := map[int64]string{}
	for i, x := range []struct{ model, want string }{{"", "ai_unavailable"}, {"", "qwen2.5-72b-instruct"}, {"3:deepseek-chat", "ai_model_not_allowed"}} {
		chat := aiNewChat(t, srv, tok)
		want[chat.ID] = x.want
		s.mu.Lock()
		cv := s.convs[chat.ID]
		msg := s.newMsg(cv, 9, "text", mustJSON(protocol.TextContent{Text: "写周报"}))
		msg.ID = msgID(i + 1)
		s.appendMsg(cv, msg, nil, nil)
		s.aiOnMsgSent(cv, msg, x.model)
		s.mu.Unlock()
	}
	frames := func(what string) (ds []protocol.AIDelta) {
		t.Helper()
		for len(ds) < 3 {
			if f := c.read(); f.T == protocol.FrameAIDelta {
				d := decode[protocol.AIDelta](t, f.D)
				if d.ReplyTo == nil {
					t.Errorf("%s没有带 reply_to：%+v", what, d)
				}
				ds = append(ds, d)
			}
		}
		return ds
	}
	frames("第一帧")
	aiOK[protocol.AIPublicSwitch](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/public/disable", nil), http.StatusOK)
	for _, d := range frames("关闭以后") {
		got := d.State
		if d.Err != nil {
			got = d.Err.Code
		} else if d.Model != nil {
			got = d.Model.Name
		}
		if got != want[d.ConvID] {
			t.Errorf("会话 %d = %s，应为 %s", d.ConvID, got, want[d.ConvID])
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if u := aiSt(s).usage; len(u) == 0 || u[len(u)-1].in != 0 || u[len(u)-1].out != 0 { // 还没有写出来就断了，只记请求次数
		t.Errorf("用量 = %+v", u[max(0, len(u)-1):])
	}
}

func TestAISensitiveWords(t *testing.T) {
	s, srv := aiServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	put := func(body string) result {
		return aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/sensitive-words", json.RawMessage(body))
	}
	enable := func() result {
		return aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/public/enable", protocol.AIPublicEnableRequest{ApprovalNo: "1 号", Acknowledged: true})
	}
	reason := func(r result, code, key string) string {
		t.Helper()
		return fmt.Sprint(apiErr(t, r, http.StatusBadRequest, code).Details[key])
	}
	aiOK[protocol.AISensitiveWords](t, put(`{"custom":["Project-X"]}`), http.StatusOK)
	for body, want := range map[string]string{`{}`: "map[custom:required]", `{"custom":null}`: "map[custom:required]", `{"custom":["\u200b"]}`: "map[custom:empty]"} {
		if got := reason(put(body), protocol.CodeInvalidRequest, "fields"); got != want {
			t.Errorf("%s = %s", body, got)
		}
	}
	s.mu.Lock()
	for text, want := range map[string]bool{"PROJECT-x": true, "ｐｒｏｊｅｃｔ－ｘ": true, "Pro\u200bject-X": true, "Project X": false} {
		if s.aiSensitive(text) != want {
			t.Errorf("%q 命中不对", text)
		}
	}
	aiSt(s).builtin = nil
	s.mu.Unlock()
	// 词表全空时不能开启，开着时不能清空。
	aiOK[protocol.AIPublicSwitch](t, enable(), http.StatusOK)
	if got := reason(put(`{"custom":[]}`), protocol.CodeInvalidRequest, "fields"); got != "map[custom:public_enabled]" {
		t.Errorf("开着时清空 = %s", got)
	}
	aiOK[protocol.AIPublicSwitch](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/public/disable", nil), http.StatusOK)
	aiOK[protocol.AISensitiveWords](t, put(`{"custom":[]}`), http.StatusOK)
	if got := reason(enable(), protocol.CodeAIPublicConfirmRequired, "missing"); got != "[sensitive_words]" {
		t.Errorf("词表空着时开启 = %s", got)
	}
}

// ---- 后台 ----

func TestAIAdminProviders(t *testing.T) {
	_, srv := aiServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	for _, who := range []string{"IT0002", "IT0012"} { // 部门管理员和普通用户都不行
		other := login(t, srv, who, protocol.PlatformWeb).AccessToken
		apiErr(t, aiDo(t, srv, other, http.MethodGet, "/api/v1/admin/ai/providers", nil), http.StatusForbidden, protocol.CodeForbidden)
	}
	list := aiOK[protocol.AIProviderListResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/admin/ai/providers", nil), http.StatusOK)
	if len(list.Items) != 3 || list.Items[0].Status != "ok" || list.Items[1].Status != "down" || list.Items[2].Status != "public_off" ||
		list.Items[2].APIKeyMasked != "••••3f9a" || list.Items[1].APIKeySet || strings.Contains(string(mustJSON(list)), "sk-") {
		t.Fatalf("providers = %+v", list)
	}

	create := func(req protocol.AIProviderCreateRequest) result {
		return aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/providers", req)
	}
	good := protocol.AIProviderCreateRequest{Name: "通义千问", Kind: "public", BaseURL: "https://dashscope.example.com/v1",
		Models: []string{"qwen-max"}, MaxConcurrency: 4, APIKey: "k-123456"}
	bad := good
	bad.BaseURL = "http://dashscope.example.com/v1"
	e := apiErr(t, create(bad), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fields, _ := e.Details["fields"].(map[string]any); fields["base_url"] != "https_required" {
		t.Fatalf("details = %v", e.Details)
	}
	bad = good
	bad.UseProxy = true
	apiErr(t, create(bad), http.StatusBadRequest, protocol.CodeInvalidRequest)
	bad = good
	bad.Name = "DeepSeek"
	apiErr(t, create(bad), http.StatusConflict, protocol.CodeConflict)
	p := aiOK[protocol.AIProvider](t, create(good), http.StatusCreated)
	if p.Status != "disabled" || p.TimeoutS != 30 || p.APIKeyMasked != "••••" { // 太短，不显示末 4 位
		t.Fatalf("created = %+v", p)
	}
	path := fmt.Sprint("/api/v1/admin/ai/providers/", p.ID)
	for body, want := range map[string]string{
		`{"base_url":"https://other.example.com/v1"}`:                     "map[api_key:required]", // 换了服务器要重新填密钥
		`{"base_url":"https://u:p@dashscope.example.com/v1"}`:             "map[base_url:invalid]",
		`{"base_url":"https://dashscope.example.com/v2","api_key":"k 1"}`: "map[api_key:invalid]",
		`{"models":["` + strings.Repeat("m", 129) + `"]}`:                 "map[models:too_long]",
	} {
		e := apiErr(t, aiDo(t, srv, tok, http.MethodPatch, path, json.RawMessage(body)), http.StatusBadRequest, protocol.CodeInvalidRequest)
		if got := fmt.Sprint(e.Details["fields"]); got != want {
			t.Errorf("%s = %s，应为 %s", body, got, want)
		}
	}
	aiOK[protocol.AIProvider](t, aiDo(t, srv, tok, http.MethodPatch, path, json.RawMessage(`{"base_url":"https://dashscope.example.com:443/v2"}`)), http.StatusOK)
	e = apiErr(t, aiDo(t, srv, tok, http.MethodPatch, "/api/v1/admin/ai/providers/1", json.RawMessage(`{"base_url":"http://8.8.8.8/v1","api_key":""}`)), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fields, _ := e.Details["fields"].(map[string]any); fields["base_url"] != "public_address" {
		t.Fatalf("details = %v", e.Details)
	}
	on := true
	p = aiOK[protocol.AIProvider](t, aiDo(t, srv, tok, http.MethodPatch, path, protocol.AIProviderUpdateRequest{Enabled: &on,
		Models: []string{"qwen-max", "qwen-plus"}}), http.StatusOK)
	if p.Status != "public_off" || len(p.Models) != 2 {
		t.Fatalf("updated = %+v", p)
	}
	e = apiErr(t, aiDo(t, srv, tok, http.MethodPatch, "/api/v1/admin/ai/providers/1",
		protocol.AIProviderUpdateRequest{Models: []string{"qwen2.5-72b-instruct"}}), http.StatusConflict, protocol.CodeAIProviderInUse)
	if fmt.Sprint(e.Details["features"]) != "[chat summary writing kb]" {
		t.Fatalf("in use = %v", e.Details)
	}
	apiErr(t, aiDo(t, srv, tok, http.MethodDelete, "/api/v1/admin/ai/providers/1", nil), http.StatusConflict, protocol.CodeAIProviderInUse)
	if r := aiDo(t, srv, tok, http.MethodDelete, path, nil); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d", r.status)
	}
	apiErr(t, aiDo(t, srv, tok, http.MethodDelete, path, nil), http.StatusNotFound, protocol.CodeNotFound)
	if r := aiOK[protocol.AIProviderTestResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/providers/2/test", nil),
		http.StatusOK); r.OK || r.Err == nil {
		t.Fatalf("test down = %+v", r)
	}
	if r := aiOK[protocol.AIProviderTestResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/providers/1/test", nil),
		http.StatusOK); !r.OK || r.Model != "qwen2.5-72b-instruct" {
		t.Fatalf("test ok = %+v", r)
	}
}

func TestAIAdminRoutes(t *testing.T) {
	_, srv := aiServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	list := aiOK[protocol.AIRouteListResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/admin/ai/routes", nil), http.StatusOK)
	if len(list.Items) != 4 || list.Items[0].Primary == nil || list.Items[0].Primary.ModelID != "1:qwen2.5-72b-instruct" ||
		list.Items[0].Primary.ProviderName != "单位大模型平台" || len(list.Items[0].SelectableModels) != 2 ||
		len(list.Items[0].PublicDepts) != 1 || list.Items[0].PublicDepts[0].Name != "信息技术部" || list.Items[1].PublicDepts == nil {
		t.Fatalf("routes = %+v", list)
	}
	put := func(feature string, req protocol.AIRouteUpdateRequest) result {
		return aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/routes/"+feature, req)
	}
	apiErr(t, aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/routes/chat", json.RawMessage(`{"primary":{"provider_id":1,"model":"qwen2.5-72b-instruct"}}`)), http.StatusBadRequest, protocol.CodeInvalidRequest) // 没写 allow_public
	q72 := protocol.AIModelRef{ProviderID: 1, Model: "qwen2.5-72b-instruct"}
	e := apiErr(t, put("chat", protocol.AIRouteUpdateRequest{Primary: q72, AllowPublic: true, PublicScope: "all"}),
		http.StatusBadRequest, protocol.CodeAIPublicConfirmRequired)
	if e.Details["scope_all"] != true || e.Details["allow_public"] != false {
		t.Fatalf("details = %v", e.Details)
	}
	e = apiErr(t, put("summary", protocol.AIRouteUpdateRequest{Primary: q72, PublicDeptIDs: []int64{7}}),
		http.StatusBadRequest, protocol.CodeAIPublicConfirmRequired)
	if fmt.Sprint(e.Details["added_dept_ids"]) != "[7]" {
		t.Fatalf("details = %v", e.Details)
	}
	r := aiOK[protocol.AIRoute](t, put("summary", protocol.AIRouteUpdateRequest{Primary: q72, PublicDeptIDs: []int64{7},
		SelectableModels: []protocol.AIModelRef{q72, {ProviderID: 1, Model: "qwen2.5-7b-instruct"}}, ConfirmPublic: true}), http.StatusOK)
	if r.Fallback != nil || len(r.SelectableModels) != 2 || r.UpdatedBy == nil || r.PublicScope != "depts" {
		t.Fatalf("route = %+v", r)
	}
	for name, tc := range map[string]struct {
		feature string
		req     protocol.AIRouteUpdateRequest
	}{
		"能力不对":    {"translate", protocol.AIRouteUpdateRequest{Primary: q72}},
		"没有首选":    {"chat", protocol.AIRouteUpdateRequest{}},
		"模型不存在":   {"chat", protocol.AIRouteUpdateRequest{Primary: protocol.AIModelRef{ProviderID: 1, Model: "gpt"}}},
		"备选同首选":   {"chat", protocol.AIRouteUpdateRequest{Primary: q72, Fallback: &q72}},
		"可选超过 10": {"chat", protocol.AIRouteUpdateRequest{Primary: q72, SelectableModels: make([]protocol.AIModelRef, 11)}},
		"部门不存在":   {"chat", protocol.AIRouteUpdateRequest{Primary: q72, PublicDeptIDs: []int64{999}, ConfirmPublic: true}},
		"范围不对":    {"chat", protocol.AIRouteUpdateRequest{Primary: q72, PublicScope: "some"}},
	} {
		if e := decode[protocol.ErrorBody](t, put(tc.feature, tc.req).body).Err; e.Code != protocol.CodeInvalidRequest {
			t.Errorf("%s: got %+v", name, e)
		}
	}

	// 首选改成不可用的备用平台、又没有备选：写作辅助对用户不可用。
	aiOK[protocol.AIRoute](t, put("writing", protocol.AIRouteUpdateRequest{Primary: protocol.AIModelRef{ProviderID: 2,
		Model: "qwen2.5-14b-instruct"}}), http.StatusOK)
	st := aiOK[protocol.AIStatusResponse](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/ai/status", nil), http.StatusOK)
	if st.Features[2].Available || st.Features[2].Reason != protocol.AIReasonProviderDown {
		t.Fatalf("writing = %+v", st.Features[2])
	}
	e = apiErr(t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/ai/writing", protocol.AIWritingRequest{Scene: "chat", Action: "polish",
		Text: "x"}), http.StatusServiceUnavailable, protocol.CodeAIUnavailable)
	if e.Details["reason"] != protocol.AIReasonProviderDown {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestAIAdminSettingsAndWords(t *testing.T) {
	_, srv := aiServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	set := aiOK[protocol.AISettings](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/admin/ai/settings", nil), http.StatusOK)
	if set.DailyTokenLimit != 200000 || set.OnOverload != "queue" || set.ContextRounds != 20 || set.Public.Enabled ||
		len(set.RedactionRules) != 5 || set.UpdatedAt != nil {
		t.Fatalf("settings = %+v", set)
	}
	put := func(req protocol.AISettingsUpdateRequest) result {
		return aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/settings", req)
	}
	apiErr(t, put(protocol.AISettingsUpdateRequest{DailyTokenLimit: 1, OnOverload: "queue", ContextRounds: 15}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, put(protocol.AISettingsUpdateRequest{DailyTokenLimit: 1, OnOverload: "drop", ContextRounds: 10}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	for _, proxy := range []string{`,"proxy_url":"socks://x"`, `,"proxy_url":"http://u:p@x:3128"`, `,"proxy_url":"http://x:3128/a"`, `,"proxy_url":null`, ""} { // 整体替换，没写出来的不当成清空
		apiErr(t, aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/settings", json.RawMessage(`{"daily_token_limit":1,"on_overload":"queue","context_rounds":10`+proxy+`}`)),
			http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	set = aiOK[protocol.AISettings](t, put(protocol.AISettingsUpdateRequest{DailyTokenLimit: 500000, OnOverload: "fallback",
		ContextRounds: 10, ProxyURL: "http://proxy.example.local:3128"}), http.StatusOK)
	if set.DailyTokenLimit != 500000 || set.UpdatedBy == nil || set.ProxyURL == "" {
		t.Fatalf("settings = %+v", set)
	}
	// 额度提高后吴昊又能用；上下文轮数随之变化。
	wh := login(t, srv, "IT0019", protocol.PlatformWindows).AccessToken
	st := aiOK[protocol.AIStatusResponse](t, aiDo(t, srv, wh, http.MethodGet, "/api/v1/ai/status", nil), http.StatusOK)
	if !st.Available || st.Quota.UsedPct != 40 || st.ContextRounds != 10 {
		t.Fatalf("status = %+v", st)
	}

	w := aiOK[protocol.AISensitiveWords](t, aiDo(t, srv, tok, http.MethodGet, "/api/v1/admin/ai/sensitive-words", nil), http.StatusOK)
	if len(w.Builtin) != 3 || w.Custom == nil || len(w.Custom) != 0 || w.UpdatedAt != nil {
		t.Fatalf("words = %+v", w)
	}
	putWords := func(words ...string) result {
		return aiDo(t, srv, tok, http.MethodPut, "/api/v1/admin/ai/sensitive-words", protocol.AISensitiveWordsUpdateRequest{Custom: words})
	}
	apiErr(t, putWords("项目", " "), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, putWords(strings.Repeat("词", 33)), http.StatusBadRequest, protocol.CodeInvalidRequest)
	w = aiOK[protocol.AISensitiveWords](t, putWords(" 代号 ", "代号", "Project-X"), http.StatusOK)
	if fmt.Sprint(w.Custom) != "[代号 Project-X]" || w.UpdatedBy == nil {
		t.Fatalf("words = %+v", w)
	}
}

func TestAIAdminUsage(t *testing.T) {
	s, srv := aiServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	now := time.Now().In(aiCST)
	from, to := now.AddDate(0, 0, -29).Format(time.DateOnly), now.Format(time.DateOnly)
	get := func(path string) result { return aiDo(t, srv, tok, http.MethodGet, path, nil) }
	rng := "from=" + from + "&to=" + to

	ov := aiOK[protocol.AIUsageOverview](t, get("/api/v1/admin/ai/usage/overview?"+rng), http.StatusOK)
	if ov.Tokens <= 0 || ov.Requests <= 0 || ov.UsersUsed != 7 || ov.UsersTotal != 8 || ov.QuotaHits != 1 || ov.TodayRequests != 8 ||
		ov.PublicEnabled || ov.DailyTokenLimit != 200000 {
		t.Fatalf("overview = %+v", ov)
	}
	for _, q := range []string{"", "from=" + from, "from=2027-13-01&to=" + to, "from=" + to + "&to=" + from,
		"from=2025-01-01&to=2026-12-31"} {
		apiErr(t, get("/api/v1/admin/ai/usage/overview?"+q), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}

	rows := aiOK[protocol.AIUsageListResponse](t, get("/api/v1/admin/ai/usage?group_by=user&limit=2&"+rng), http.StatusOK)
	if len(rows.Items) != 2 || rows.NextCursor == "" || rows.Items[0].User == nil || rows.Items[0].Dept == nil ||
		rows.Items[0].Tokens < rows.Items[1].Tokens || rows.Items[0].Users != 0 {
		t.Fatalf("by user = %+v", rows)
	}
	rows = aiOK[protocol.AIUsageListResponse](t, get("/api/v1/admin/ai/usage?group_by=model&"+rng), http.StatusOK)
	if len(rows.Items) != 2 || rows.Items[0].Model == nil || rows.Items[0].Model.ProviderName != "单位大模型平台" || rows.Items[0].Users == 0 {
		t.Fatalf("by model = %+v", rows)
	}
	rows = aiOK[protocol.AIUsageListResponse](t, get("/api/v1/admin/ai/usage?group_by=dept&"+rng), http.StatusOK)
	if len(rows.Items) == 0 || rows.Items[0].Dept == nil {
		t.Fatalf("by dept = %+v", rows)
	}
	apiErr(t, get("/api/v1/admin/ai/usage?group_by=day&"+rng), http.StatusBadRequest, protocol.CodeInvalidRequest)

	daily := aiOK[protocol.AIUsageDailyResponse](t, get("/api/v1/admin/ai/usage/daily?from="+now.AddDate(0, 0, -6).Format(time.DateOnly)+
		"&to="+to), http.StatusOK)
	if len(daily.Items) != 7 || daily.Items[6].Date != to || daily.Items[6].Requests != 8 {
		t.Fatalf("daily = %+v", daily)
	}

	// 导出的文件名和列同真服务（ai.ExportUsage）。王强没有部门，用过的提供方删掉了一家。
	s.mu.Lock()
	s.users[9].depts = nil
	st := aiSt(s)
	st.usage = append(st.usage, aiUsage{date: to, userID: 9, feature: protocol.AIFeatureKB, ref: aiRef{98, "old"}, pkind: protocol.AIProviderPublic, in: 99_000_000, out: 1})
	s.mu.Unlock()
	for by, want := range map[string]string{
		"user":    "人员 姓名|工号|部门|请求次数|输入 token|输出 token|token 合计|发往公网的请求|触达上限人次 王强|IT0021|未分配部门|",
		"dept":    "部门 部门|请求次数|输入 token|输出 token|token 合计|发往公网的请求|使用人数|触达上限人次 未分配部门|",
		"feature": "能力 能力|请求次数|输入 token|输出 token|token 合计|发往公网的请求|使用人数 知识库问答|",
		"model":   "模型 提供方|类型|模型|请求次数|输入 token|输出 token|token 合计|发往公网的请求|使用人数 已删除的提供方（98）|公网|old|1|99000000|1|99000001|1|1",
	} {
		r := fileRaw(t, srv, http.MethodGet, "/api/v1/admin/ai/usage/export?group_by="+by+"&"+rng, tok, nil, nil)
		b, err := xlsx.Open(r.body)
		if err != nil {
			t.Fatal(r.status, err)
		}
		rows, err := b.Rows("AI 用量", 100)
		if err != nil || len(rows) < 2 {
			t.Fatal(rows, err)
		}
		name, _, _ := strings.Cut(want, " ")
		if got := name + " " + strings.Join(rows[0].Cells, "|") + " " + strings.Join(rows[1].Cells, "|"); !strings.HasPrefix(got, want) || len(rows[0].Cells) != len(rows[1].Cells) {
			t.Errorf("%s = %s\n应为 %s", by, got, want)
		}
		if got := r.header.Get("Content-Disposition"); !strings.HasSuffix(got, url.PathEscape("AI用量-按"+name+"-"+from+"-"+to+".xlsx")) {
			t.Errorf("%s 的文件名 = %s", by, got)
		}
	}
}

func TestAIAdminKBAndMetrics(t *testing.T) {
	s, srv := aiServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	get := func(path string) result { return aiDo(t, srv, tok, http.MethodGet, path, nil) }
	stats := aiOK[protocol.AIKBStats](t, get("/api/v1/admin/ai/kb/stats"), http.StatusOK)
	if stats.Done != 6 || stats.Pending != 1 || stats.Failed != 1 || stats.Skipped != 3 || stats.Chunks != 13 ||
		stats.OldestPendingAt == nil || stats.Rebuilding {
		t.Fatalf("stats = %+v", stats)
	}
	jobs := aiOK[protocol.AIKBJobListResponse](t, get("/api/v1/admin/ai/kb/jobs?status=failed"), http.StatusOK)
	if len(jobs.Items) != 1 || jobs.Items[0].FileID != 5607 || jobs.Items[0].Error == "" || jobs.Items[0].Space.Name != "综合办公室空间" {
		t.Fatalf("failed jobs = %+v", jobs)
	}
	jobs = aiOK[protocol.AIKBJobListResponse](t, get("/api/v1/admin/ai/kb/jobs?space_id=3&limit=2"), http.StatusOK)
	if len(jobs.Items) != 2 || jobs.NextCursor == "" || jobs.Items[0].FileID != 5606 {
		t.Fatalf("space jobs = %+v", jobs)
	}
	for _, j := range aiOK[protocol.AIKBJobListResponse](t, get("/api/v1/admin/ai/kb/jobs"), http.StatusOK).Items {
		if (j.FileName == "") != (j.Space.ID == 12 || j.Space.ID > 33) {
			t.Errorf("个人空间、群空间里的文件才不给文件名：%+v", j)
		}
	}
	apiErr(t, get("/api/v1/admin/ai/kb/jobs?status=x"), http.StatusBadRequest, protocol.CodeInvalidRequest)

	q := aiOK[protocol.AIKBQueuedResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/kb/jobs/retry", nil), http.StatusOK)
	if q.Queued != 1 {
		t.Fatalf("retry = %+v", q)
	}
	q = aiOK[protocol.AIKBQueuedResponse](t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/kb/rebuild", nil), http.StatusOK)
	if q.Queued != 11 {
		t.Fatalf("rebuild = %+v", q)
	}
	apiErr(t, aiDo(t, srv, tok, http.MethodPost, "/api/v1/admin/ai/kb/rebuild", nil), http.StatusConflict, protocol.CodeConflict)
	deadline := time.Now().Add(time.Second)
	for {
		stats = aiOK[protocol.AIKBStats](t, get("/api/v1/admin/ai/kb/stats"), http.StatusOK)
		if (stats.Done == 7 && !stats.Rebuilding) || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stats.Failed != 0 || stats.Done != 7 || stats.Rebuilding || stats.RebuildStartedAt == nil || stats.RebuildStatus != protocol.MonitorRunSucceeded || !stats.Available {
		t.Fatalf("after retry and rebuild = %+v", stats)
	}

	met := aiOK[protocol.AIMetrics](t, get("/api/v1/admin/ai/metrics"), http.StatusOK)
	if len(met.Providers) != 3 || met.WindowS != 900 || met.KBBacklog != 1 || met.PublicEnabled || met.Providers[1].Status != "down" ||
		met.Providers[0].MaxConcurrency != 16 || met.FailRate <= 0 {
		t.Fatalf("metrics = %+v", met)
	}
	_ = s
}

// aiUnzip 读出 zip 里每个文件的内容。
func aiUnzip(b []byte) (map[string]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		out[f.Name] = string(data)
	}
	return out, nil
}

func TestAIXLSX(t *testing.T) {
	data, err := aiXLSX([][]any{{"a&b", int64(1)}})
	if err != nil {
		t.Fatal(err)
	}
	files, err := aiUnzip(data)
	if err != nil || !strings.Contains(files["xl/worksheets/sheet1.xml"], "a&amp;b") || files["[Content_Types].xml"] == "" {
		t.Fatalf("xlsx = %v %v", files, err)
	}
}
