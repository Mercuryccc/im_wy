package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"

	"im/server/internal/protocol"
)

// 验收：群里 @AI、会话总结、写作、知识库问答和重新生成，答成的、答到一半平台返回得不对的、没答完就结束或断开的、平台和搜索服务把收到的内容放进出错说明的、
// 答完写不进数据库的，日志里都没有提问、回答和发给模型的内容。
func TestAILogsHaveNoSecrets(t *testing.T) {
	const login, key, talk, question, passage, fileName, answer = "First-Key-51", "Model-Key-52", "群里聊的寅卯辰", "向助手提问巳午未", "制度片段申酉戌", "机密制度亥", "模型回答子丑癸" //nolint:gosec // 用例里的假值
	// 平台怎么回应；broken 是回答以前数据库坏了
	const well, half, short, cut, fault, refuse, broken = 0, 1, 2, 3, 4, 5, 6
	var platform, entry, fileID atomic.Int64
	var searchDown atomic.Bool
	var mu sync.Mutex
	var got strings.Builder // 平台收到的
	var a *logEnv
	a = newLogEnv(t, login, func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		say := func(more ...string) {
			for _, s := range append([]string{`{"choices":[{"index":0,"delta":{"content":"` + answer + `[1]"}}]}`}, more...) {
				_, _ = io.WriteString(w, "data: "+s+"\n\n")
			}
			_ = http.NewResponseController(w).Flush()
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/_search") && entry.Load() != 0 && !searchDown.Load():
			_, _ = fmt.Fprintf(w, `{"hits":{"hits":[{"_score":1,"_source":{"entry_id":%d,"file_id":%d},"inner_hits":{"chunks":{"hits":{"max_score":1,"hits":[{"_score":1,"_source":{"page":1,"text":%q}}]}}}}]}}`,
				entry.Load(), fileID.Load(), passage)
			return true
		case !strings.HasSuffix(r.URL.Path, "/chat/completions"):
			return false
		}
		mu.Lock()
		got.Write(body)
		mu.Unlock()
		switch platform.Load() {
		case refuse:
			return false
		case half:
			say(answer + string(body))
			return true
		case short:
			say()
			return true
		case cut:
			say()
			panic(http.ErrAbortHandler)
		case fault:
			e, _ := json.Marshal(map[string]any{"error": map[string]any{"message": answer + string(body)}})
			say(string(e))
			return true
		case broken:
			for _, table := range []string{"messages", "ai_usage"} {
				if _, err := a.conn.Exec("ALTER TABLE " + table + " ADD COLUMN broken INT NOT NULL"); err != nil { // 只有写入出错，查得到提问
					t.Error(err)
				}
			}
		}
		say("[DONE]")
		return true
	})
	a.secrets = append(a.secrets, key, talk, question, passage, fileName, answer)
	// 不接 Redis：任务比每分钟的上限多；这时存任务结果、记额度也都出错，一起查。
	a.cfg.RabbitMQURL, a.cfg.RedisAddr = "amqp://127.0.0.1:1/", "127.0.0.1:1"
	stop := a.start(serve)
	defer stop()
	res := a.signIn(login)

	// 每个任务都有结束帧，推给这条连接。
	ws := a.dial(res.AccessToken, res.DeviceID)
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(1 << 20)
	var ended []string
	done := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(ended) }
	go func() {
		for {
			_, data, err := ws.Read(t.Context())
			if err != nil {
				return
			}
			var f struct {
				T string           `json:"t"`
				D protocol.AIDelta `json:"d"`
			}
			if _ = json.Unmarshal(data, &f); f.T == protocol.FrameAIDelta && (f.D.State == protocol.AITaskDone || f.D.State == protocol.AITaskError) {
				mu.Lock()
				ended = append(ended, f.D.Feature+" "+f.D.State)
				mu.Unlock()
			}
		}
	}()

	var provider protocol.AIProvider
	a.must(http.StatusCreated, "POST", "/api/v1/admin/ai/providers", protocol.AIProviderCreateRequest{Name: "内网平台", Kind: "intranet", BaseURL: a.outside.URL, APIKey: key, Models: []string{"m"}, MaxConcurrency: 1, Enabled: true}, &provider)
	for _, feature := range []string{protocol.AIFeatureChat, protocol.AIFeatureSummary, protocol.AIFeatureWriting, protocol.AIFeatureKB} {
		a.must(http.StatusOK, "PUT", "/api/v1/admin/ai/routes/"+feature, protocol.AIRouteUpdateRequest{Primary: protocol.AIModelRef{ProviderID: provider.ID, Model: "m"}}, nil)
	}
	var group, chat protocol.Conv
	a.must(http.StatusCreated, "POST", "/api/v1/convs/groups", protocol.ConvCreateGroupRequest{Name: "巡检群", UserIDs: []int64{2}}, &group)
	a.must(http.StatusCreated, "POST", "/api/v1/ai/chats", nil, &chat)
	a.write(ws, group.ID, protocol.TextContent{Text: talk})

	// 文件库里的一个文件。im-worker 没有跑，直接记成进了知识库。
	var spaces protocol.SpaceListResponse
	a.must(http.StatusOK, "GET", "/api/v1/spaces", nil, &spaces)
	space := spaces.Items[0].ID
	var file protocol.SpaceEntry
	a.must(http.StatusCreated, "POST", fmt.Sprintf("/api/v1/spaces/%d/files", space),
		protocol.SpaceAddFileRequest{FileID: a.upload(protocol.UploadCreateRequest{Name: fileName + ".txt", Purpose: "space", SpaceID: space}, []byte(passage))}, &file)
	if _, err := a.conn.Exec("REPLACE INTO ai_index_jobs (entry_id, space_id, file_id, version, status, queued_at, updated_at) VALUES (?, ?, ?, 1, 'done', NOW(3), NOW(3))", file.ID, space, file.File.ID); err != nil {
		t.Fatal(err)
	}
	fileID.Store(file.File.ID)
	entry.Store(file.ID)

	asked := "" // 对话里最近一次问文件库的提问
	type way struct {
		feature string
		ask     func()
	}
	ways := []way{
		{protocol.AIFeatureChat, func() {
			a.write(ws, group.ID, protocol.TextContent{Text: "@AI 助手 " + question, MentionApps: []int64{protocol.AppIDAIAssistant}})
		}},
		{protocol.AIFeatureSummary, func() {
			a.must(http.StatusOK, "POST", "/api/v1/ai/summary", protocol.AISummaryRequest{ConvID: group.ID, Range: "today"}, nil)
		}},
		{protocol.AIFeatureWriting, func() {
			a.must(http.StatusOK, "POST", "/api/v1/ai/writing", protocol.AIWritingRequest{Scene: "chat", Action: "reply", ConvID: group.ID, Text: question}, nil)
		}},
		{protocol.AIFeatureKB, func() {
			a.must(http.StatusOK, "POST", "/api/v1/ai/kb/ask", protocol.AIKBAskRequest{Question: question, FileID: file.File.ID}, nil)
		}},
		{protocol.AIFeatureKB, func() {
			asked = a.newID()
			a.must(http.StatusOK, "POST", "/api/v1/ai/kb/ask", protocol.AIKBAskRequest{Question: question, ConvID: chat.ID, MsgID: asked}, nil)
		}},
		{protocol.AIFeatureKB, func() {
			a.must(http.StatusOK, "POST", "/api/v1/ai/chat/regenerate", protocol.AIRegenerateRequest{MsgID: asked, Feature: protocol.AIFeatureKB}, nil)
		}},
	}
	var want []string
	run := func(w way, reply int64, state string) {
		t.Helper()
		platform.Store(reply)
		want = append(want, w.feature+" "+state)
		w.ask()
		a.until(fmt.Sprint("第 ", len(want), " 个任务结束"), func() bool { return len(done()) >= len(want) })
	}
	for _, w := range ways { // 出错和答成的交替着来：连着错三次，平台会被当成不可用
		for _, reply := range []int64{half, short, cut, fault, refuse} {
			run(w, reply, protocol.AITaskError)
			run(w, well, protocol.AITaskDone)
		}
	}
	searchDown.Store(true)
	run(ways[3], well, protocol.AITaskError)
	searchDown.Store(false)
	run(ways[0], broken, protocol.AITaskDone) // 答完了，回答和调用记录都写不进去
	a.until("写不进数据库", func() bool { return strings.Contains(a.logs.String(), "没有写入 AI 的回答") })
	if end := done(); !slices.Equal(end, want) {
		t.Errorf("任务的结果 = %v，应为 %v", end, want)
	}
	mu.Lock()
	for _, s := range []string{talk, question, passage, fileName} {
		if !strings.Contains(got.String(), s) {
			t.Errorf("模型平台没有收到 %s", s)
		}
	}
	mu.Unlock()
	_ = ws.Close(websocket.StatusNormalClosure, "")
	stop()
	a.check("调用模型没有成功", `"feature":"chat"`, `"feature":"summary"`, `"feature":"writing"`, `"feature":"kb"`, "知识库检索没有成功", "没有写上 AI 调用记录", "没有写入 AI 的回答", "没有存下 AI 任务的结果")
}
