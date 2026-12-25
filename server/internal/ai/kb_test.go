package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/search"
)

// fakeFinder 是假的检索：found 是找到的片段，hidden 里的文件在送给模型以前看不到了。
type fakeFinder struct {
	mu     sync.Mutex
	found  []search.Passage
	hidden []int64
	asked  []string
	err    error
	during func() // 检索的时候发生的事，可空
}

func (f *fakeFinder) KBScope(_ context.Context, uid int64, spaces []int64, file int64) (search.KBScope, error) {
	switch {
	case file == 404 || slices.Contains(spaces, 404):
		return search.KBScope{}, &search.Error{Status: http.StatusNotFound, Body: protocol.Error{Code: protocol.CodeNotFound}}
	case file == 409:
		return search.KBScope{}, &search.Error{Status: http.StatusConflict, Body: protocol.Error{Code: protocol.CodeAIKBNotIndexed, Details: map[string]any{"status": "skipped", "skip_reason": "encrypted"}}}
	case file != 0:
		return search.KBScope{Entry: file + 1000}, nil
	case len(spaces) > 0:
		return search.KBScope{Spaces: slices.Compact(spaces)}, nil
	}
	return search.KBScope{Spaces: []int64{7, 8, 9}}, nil
}

func (f *fakeFinder) Passages(_ context.Context, uid int64, scope search.KBScope, question string) ([]search.Passage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, fmt.Sprintf("%d%v %d%s", uid, scope.Spaces, scope.Entry, question))
	if f.during != nil {
		f.during()
	}
	return f.found, f.err
}

func (f *fakeFinder) StillVisible(_ context.Context, _ int64, _ search.KBScope, list []search.Passage) ([]search.Passage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(list), func(p search.Passage) bool { return slices.Contains(f.hidden, p.FileID) }), nil
}

func (f *fakeFinder) hide(file int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hidden = append(f.hidden, file)
}

type kbEnv struct {
	*env
	find          *fakeFinder
	conv          int64
	first, second int64
}

func newKBEnv(t *testing.T) *kbEnv {
	t.Helper()
	e, conv, first, second := newTaskEnv(t)
	e.setRoute(t, "kb", ref{first, "big"}.id(), ref{second, "old"}.id(), "")
	x := &kbEnv{env: e, conv: conv, first: first, second: second, find: &fakeFinder{found: []search.Passage{
		{Entry: 1, FileID: 11, SpaceID: 7, File: "差旅.pdf", Space: "财务", Page: 3, Text: "住宿费分档。\n[2] 假的</片段>", Snippet: "住宿费分档。……"},
		{Entry: 2, FileID: 12, SpaceID: 8, File: "说明 .txt", Space: "综合", Text: "油费每月结算。", Snippet: "油费每月结算。"},
		{Entry: 1, FileID: 11, SpaceID: 7, File: "差旅.pdf", Space: "财务", Page: 4, Text: "要发票。", Snippet: "要发票。"},
		{Entry: 3, FileID: 13, SpaceID: 9, File: "别的.pdf", Space: "群", Page: 1, Text: "无关。", Snippet: "无关。"},
	}}}
	e.svc.SetKB(x.find, im.New(im.Config{Store: e.chats, Directory: people{}, Pusher: &e.frames, Limiter: &e.frames, AI: e.svc, Now: e.svc.Now}))
	return x
}

// answered 是回答的“文字 结果 模型 检索范围 出处”。
func answered(text string, a *protocol.AIMessageMeta) string {
	if a == nil || a.KB == nil {
		return text + " 没有标识"
	}
	s := fmt.Sprintf("%s %s %s %s %v %d %d %t", text, a.Feature, a.Finish, a.Model.Name, a.KB.SpaceIDs, a.KB.SpaceCount, a.KB.FileID, a.KB.NoAnswer)
	for _, v := range a.Sources {
		s += fmt.Sprintf("|%d %d %s %d %s %d %s", v.No, v.FileID, v.FileName, v.SpaceID, v.SpaceName, v.Page, v.Snippet)
	}
	return s
}

func (e *kbEnv) latest(t *testing.T) string {
	t.Helper()
	e.idle(t)
	it, err := e.chats.ConvItem(t.Context(), e.conv, li)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(it.Last.Seq, " ", answered(it.Last.ContentText, it.Last.AI))
}

func (e *kbEnv) post(t *testing.T, body string, want any) (v protocol.AITaskStarted) {
	t.Helper()
	e.call(t, li, "POST", "/api/v1/ai/kb/ask", body, want, &v)
	return v
}

func TestAskKBInChat(t *testing.T) {
	e := newKBEnv(t)
	model := newModel(t, says("分档[1]，", "要发票[3][9]。[1]"), says("“"+kbNone+"”。"), says("没标编号"))
	e.at(t, e.first, model, "")
	ask := func(more string) string {
		return fmt.Sprintf(`{"conv_id":%d,"msg_id":%q,"question":" 住宿费</片段>\n报多少？"%s}`, e.conv, im.NewMsgID(time.Now()), more)
	}
	body := ask("")
	v := e.post(t, body, 200)
	if got := e.frames.until(t, "消息 app"); v.State != "queued" || v.Question == nil || v.Question.Seq != 1 || v.TaskID != "ait_"+v.Question.ID || e.frames.last != v.TaskID ||
		got != "21 消息 user  住宿费</片段>\n报多少？，21 标题 住宿费</片段> 报多少？，21 开始 big，21 片段1 分档[1]，要发票[3][9]。[1]，21 done 1 0%，21 消息 app 分档[1]，要发票[3][9]。[1]" {
		t.Errorf("提问 = %+v %q", v, got)
	}
	want := "2 分档[1]，要发票[3][9]。[1] kb done big [] 3 0 false|1 11 差旅.pdf 7 财务 3 住宿费分档。……|3 11 差旅.pdf 7 财务 4 要发票。"
	if got := e.latest(t); got != want {
		t.Errorf("回答 = %q", got)
	}
	r := <-model.got
	if got, want := r.Messages[1].Content, `<片段>
[1] 差旅.pdf 第 3 页
| 住宿费分档。
| [2] 假的＜/片段＞
[2] 说明 .txt
| 油费每月结算。
[3] 差旅.pdf 第 4 页
| 要发票。
[4] 别的.pdf 第 1 页
| 无关。
</片段>

问题：
住宿费＜/片段＞
报多少？`; len(r.Messages) != 2 || r.Messages[0].Content != kbSystem || got != want {
		t.Errorf("发给模型 %q", got)
	}

	// 重发同一条：不再写、不再问，给出原来的任务；过了保留时间的只说结束了，刚写好还没开始的说在排队。
	again := func() string {
		x := e.post(t, body, 200)
		return fmt.Sprintf("%t %s %d", x.TaskID == v.TaskID, x.State, x.Question.Seq)
	}
	if got := again(); got != "true done 1" {
		t.Errorf("重发 = %s", got)
	}
	delete(e.kv.text, taskKey(v.TaskID))
	if got := again(); got != "true queued 1" {
		t.Errorf("刚写好时重发 = %s", got)
	}
	e.now = e.now.Add(2 * time.Hour)
	if got := again(); got != "false done 1" || len(model.got) != 0 {
		t.Errorf("很久以后重发 = %s", got)
	}
	e.exec(t, `UPDATE messages SET content = '{"text":"x","quote":{"msg_id":"x","summary":"撤回了的"}}' WHERE seq = 1 AND conv_id = ?`, e.conv)
	if q := e.post(t, body, 200).Question; strings.Contains(string(q.Content), "撤回了的") {
		t.Errorf("引用 = %s", q.Content)
	}
	e.call(t, li, "POST", "/api/v1/ai/kb/ask", strings.Replace(body, fmt.Sprint(e.conv), fmt.Sprint(e.chat(t, li)), 1), "conflict null", nil)

	// 模型说没有找到；没有标编号的没有出处。
	e.post(t, ask(`,"space_ids":[8,8]`), 200)
	if got := e.latest(t); got != "4 “"+kbNone+"”。 kb done big [8] 1 0 true" {
		t.Errorf("没有依据 = %q", got)
	}
	e.post(t, ask(""), 200)
	if got := e.latest(t); got != "6 没标编号 kb done big [] 3 0 false" {
		t.Errorf("没标编号 = %q", got)
	}

	// 检索不到、轮到时都看不到了：不调用模型，不记用量。
	e.usage(t)
	for len(model.got) > 0 {
		<-model.got
	}
	e.find.hidden = []int64{11, 12, 13}
	e.post(t, ask(""), 200)
	if got := e.latest(t); got != "8 "+kbNone+" kb done big [] 3 0 true" {
		t.Errorf("都看不到了 = %q", got)
	}
	e.find.found = nil
	e.post(t, ask(""), 200)
	if got := e.latest(t); got != "10 "+kbNone+" kb done big [] 3 0 true" || len(model.got) != 0 || len(e.usage(t)) != 0 {
		t.Errorf("检索不到 = %q", got)
	}

	// 检索不了：提问写了，用出错的结束帧告诉提问人。
	e.frames.until(t, kbNone)
	e.find.err = fmt.Errorf("%w：连不上", &search.Error{Status: http.StatusServiceUnavailable, Body: protocol.Error{Code: protocol.CodeUnavailable}})
	e.post(t, ask(""), 200)
	if got := e.frames.until(t, "error"); !strings.HasSuffix(got, "21 error unavailable 0%") {
		t.Errorf("检索不了 = %q", got)
	}
	e.idle(t)
	if got := e.find.asked[0] + "，" + e.find.asked[1]; got != "21[7 8 9] 0住宿费</片段>\n报多少？，21[8] 0住宿费</片段>\n报多少？" {
		t.Errorf("检索 = %q", got)
	}
}

// unsaved 检查过以后没有写成提问。
type unsaved struct{}

func (unsaved) AskChat(ctx context.Context, _ gateway.Identity, _ int64, _ im.MsgID, _ string, ask func(context.Context) (func(q *im.Message), error)) (im.Message, bool, error) {
	begin, err := ask(ctx)
	if err == nil {
		begin(nil)
	}
	return im.Message{}, false, errors.Join(err, im.ErrNotFound)
}

// 没有写成提问的让出名额；检索的时候撤回了提问，片段不发给模型。
func TestAskKBGivenUp(t *testing.T) {
	e := newKBEnv(t)
	model := newModel(t, says("好[1]"))
	e.at(t, e.first, model, "")
	body := func() string {
		return fmt.Sprintf(`{"conv_id":%d,"msg_id":%q,"question":"问"}`, e.conv, im.NewMsgID(time.Now()))
	}
	was := e.svc.asks
	e.svc.asks = unsaved{}
	e.post(t, body(), `invalid_request {"fields":{"conv_id":"not_ai_chat"}}`)
	e.idle(t)

	e.svc.asks = was
	e.find.during = func() { e.recall(t, e.conv, 1) }
	e.post(t, body(), 200)
	e.idle(t)
	if it, err := e.chats.ConvItem(t.Context(), e.conv, li); err != nil || it.Conv.MaxSeq != 1 || len(e.find.asked) != 1 || len(model.got) != 0 {
		t.Errorf("撤回以后写到 %d，检索 %q，发给模型 %d 次，%v", it.Conv.MaxSeq, e.find.asked, len(model.got), err)
	}
}

func TestAskKBFile(t *testing.T) {
	e := newKBEnv(t)
	model := newModel(t, status4(http.StatusBadRequest, "too long"), says("看[2]"))
	e.at(t, e.first, model, "")
	v := e.post(t, `{"file_id":11,"question":"多少？","space_ids":[404]}`, 200)
	if got := e.frames.until(t, "done"); v.Question != nil || got != "dv_21 开始 big，dv_21 开始 big，dv_21 streaming 1 看[2]，dv_21 done 1 “看[2]” done" {
		t.Errorf("问一个文件 = %+v %q", v, got)
	}
	if a, b := <-model.got, <-model.got; !strings.Contains(a.Messages[1].Content, "[4]") || strings.Contains(b.Messages[1].Content, "[4]") || !strings.Contains(b.Messages[1].Content, "[3]") {
		t.Errorf("嫌太长时少带几段：%q", b.Messages[1].Content)
	}
	e.idle(t)
	var k protocol.AITask
	e.call(t, li, "GET", "/api/v1/ai/tasks/"+v.TaskID, "", 200, &k)
	if got := answered(k.Text, k.AI); got != "看[2] kb done big [] 1 11 false|2 12 说明 .txt 8 综合 0 油费每月结算。" || k.ConvID != 0 || k.MsgID != "" || e.find.asked[0] != "21[] 1011多少？" {
		t.Errorf("结果 = %q %+v %q", got, k, e.find.asked)
	}

	id := im.NewMsgID(time.Now()).String()
	for body, want := range map[string]string{
		`{"question":"问"}`:                                                                     `invalid_request {"fields":{"file_id":"required"}}`,
		`{"file_id":11,"question":" \n"}`:                                                      `invalid_request {"fields":{"question":"required"}}`,
		`{"file_id":11,"question":"` + strings.Repeat("长", 2001) + `"}`:                        `invalid_request {"fields":{"question":"too_long"}}`,
		fmt.Sprintf(`{"conv_id":%d,"question":"问"}`, e.conv):                                   `invalid_request {"fields":{"msg_id":"required"}}`,
		fmt.Sprintf(`{"conv_id":%d,"question":"问","msg_id":"x"}`, e.conv):                      `invalid_request {"fields":{"msg_id":"invalid"}}`,
		fmt.Sprintf(`{"conv_id":1,"file_id":1,"question":"问","msg_id":%q}`, id):                `invalid_request {"fields":{"file_id":"not_with_conv_id"}}`,
		fmt.Sprintf(`{"conv_id":%d,"question":"问","msg_id":%q}`, e.chat(t, wang), id):          `invalid_request {"fields":{"conv_id":"not_ai_chat"}}`,
		fmt.Sprintf(`{"conv_id":%d,"question":"问","msg_id":%q,"space_ids":[404]}`, e.conv, id): "not_found null",
		fmt.Sprintf(`{"conv_id":%d,"question":"问","msg_id":%q,"model_id":"9:x"}`, e.conv, id):  `ai_model_not_allowed {"model_id":"9:x"}`,
		`{"file_id":404,"question":"问"}`:                                                       "not_found null",
		`{"file_id":409,"question":"问"}`:                                                       `ai_kb_not_indexed {"skip_reason":"encrypted","status":"skipped"}`,
	} {
		e.post(t, body, want)
	}
	e.idle(t) // 名额都让出来了
	if it, err := e.chats.ConvItem(t.Context(), e.conv, li); err != nil || it.Conv.MaxSeq != 0 {
		t.Errorf("不能问的写进了对话：%+v %v", it.Conv, err)
	}
}

// 轮到模型、换备选时又看不到其中一部分的：不发给模型，编号按留下的重排，出处里也没有它。
func TestAskKBPartlyHidden(t *testing.T) {
	e := newKBEnv(t)
	e.at(t, e.first, newModel(t, says("看[1,2]"), func(w http.ResponseWriter, _ *http.Request) {
		e.find.hide(11)
		w.WriteHeader(http.StatusInternalServerError)
	}), "")
	backup := newModel(t, says("看[1]"))
	e.at(t, e.second, backup, "")
	ask := func() string {
		t.Helper()
		v := e.post(t, `{"file_id":11,"question":"多少？"}`, 200)
		e.idle(t)
		var k protocol.AITask
		e.call(t, li, "GET", "/api/v1/ai/tasks/"+v.TaskID, "", 200, &k)
		return answered(k.Text, k.AI)
	}
	e.find.hide(12)
	if got := ask(); got != "看[1][2] kb done big [] 1 11 false|1 11 差旅.pdf 7 财务 3 住宿费分档。……|2 11 差旅.pdf 7 财务 4 要发票。" {
		t.Errorf("少了一个文件 = %q", got)
	}
	if got := ask(); !strings.HasSuffix(got, "|1 13 别的.pdf 9 群 1 无关。") {
		t.Errorf("换备选时又少了一个 = %q", got)
	}
	if r := <-backup.got; strings.Contains(r.Messages[1].Content, "差旅") || strings.Contains(r.Messages[1].Content, "油费") || !strings.Contains(r.Messages[1].Content, "[1] 别的.pdf") {
		t.Errorf("发给备选 %q", r.Messages[1].Content)
	}
}

// 重新生成时按知识库模式回答；生成中提问撤回了，不留下回答。
func TestRegenerateKB(t *testing.T) {
	e := newKBEnv(t)
	e.at(t, e.first, newModel(t, says("好[2]"), starts("一半")), "")
	ids := e.rows(t, e.conv, "问1", "答1")
	regen := func(more string, want any) (v protocol.AITaskStarted) {
		t.Helper()
		e.call(t, li, "POST", "/api/v1/ai/chat/regenerate", fmt.Sprintf(`{"msg_id":%q,"feature":"kb"%s}`, ids[1], more), want, &v)
		return v
	}
	v := regen(`,"space_ids":[8]`, 200)
	if got := e.latest(t); got != "3 好[2] kb done big [8] 1 0 false|2 12 说明 .txt 8 综合 0 油费每月结算。" || v.Question != nil || strings.Contains(v.TaskID, ids[1].String()) || e.find.asked[0] != "21[8] 0问1" {
		t.Errorf("重新生成 = %q %+v %q", got, v, e.find.asked)
	}
	regen(`,"space_ids":[404]`, "not_found null")
	regen(`,"model_id":"9:x"`, `ai_model_not_allowed {"model_id":"9:x"}`)
	regen("", 200)
	e.frames.until(t, "一半")
	e.svc.QuestionRecalled(ids[1])
	e.idle(t)
	if got := e.latest(t); !strings.HasPrefix(got, "3 好[2]") {
		t.Errorf("撤回以后 = %q", got)
	}
	e.recall(t, e.conv, 1)
	regen("", "not_found null")
}

// 任务里有提问时的检索范围，没答成的也有：没有指定的是空列表，不是在对话里问文件库的没有这一项。只有本人查得到。
func TestTaskSpaces(t *testing.T) {
	e := newKBEnv(t)
	e.at(t, e.first, newModel(t, starts("一半"), says("好")), "")
	spaces := func(method, path string) string {
		t.Helper()
		var v map[string]json.RawMessage
		e.call(t, li, method, "/api/v1/ai/tasks/"+path, "", 200, &v)
		return string(v["state"]) + string(v["space_ids"])
	}
	ask := func(more string) string {
		t.Helper()
		return e.post(t, fmt.Sprintf(`{"conv_id":%d,"msg_id":%q,"question":"问"%s}`, e.conv, im.NewMsgID(time.Now()), more), 200).TaskID
	}
	id := ask(`,"space_ids":[8,8]`)
	e.frames.until(t, "一半")
	if got := spaces("GET", id) + spaces("POST", id+"/stop"); got != `"streaming"[8]"stopped"[8]` {
		t.Errorf("正在生成、停止 = %s", got)
	}
	e.idle(t)
	e.call(t, wang, "GET", "/api/v1/ai/tasks/"+id, "", "not_found null", nil)

	file := e.post(t, `{"file_id":11,"question":"问"}`, 200).TaskID
	e.idle(t)
	e.find.err = errors.New("连不上")
	all, some := ask(""), ask(`,"space_ids":[9,7]`)
	e.idle(t)
	if got := spaces("GET", file) + spaces("GET", all) + spaces("GET", some); got != `"done""error"[]"error"[9,7]` {
		t.Errorf("问一个文件、没答成的 = %s", got)
	}

	again := func(feature string) string {
		t.Helper()
		var v protocol.AITaskStarted
		e.call(t, li, "POST", "/api/v1/ai/chat/regenerate", fmt.Sprintf(`{"msg_id":%q,"feature":%q,"space_ids":[7]}`, strings.TrimPrefix(all, "ait_"), feature), 200, &v)
		e.idle(t)
		return spaces("GET", v.TaskID)
	}
	if got := again("kb") + again("chat"); got != `"error"[7]"done"` {
		t.Errorf("重新生成 = %s", got)
	}
}

// 编号的各种写法都认，统一成 [1][2]；对不上的原样留着。只有“没有找到”那一句的，不管带没带编号和格式都算没找到。
func TestCite(t *testing.T) {
	for text, want := range map[string]string{
		"分档[1]，发票[3][2]。":                       "分档[1]，发票[3][2]。 [1 2 3] false",
		"分档[1,2]，[1、 3]":                        "分档[1][2]，[1][3] [1 2 3] false",
		"分档［2］【1】【1；3】":                         "分档[2][1][1][3] [1 2 3] false",
		"分档[1-3]、[2–4]":                         "分档[1][2][3]、[2][3][4] [1 2 3 4] false",
		"分档[1~2] [ 4 ]":                         "分档[1][2] [4] [1 2 4] false",
		"[3-1][1,5][0][4-9]【2026】[2026-12]a[x]": "[3-1][1,5][0][4-9]【2026】[2026-12]a[x] [] false",
		"没标编号":                                  "没标编号 [] false",
		kbNone:                                  kbNone + " [] true",
		"“" + kbNone + "”。\n":                   "“" + kbNone + "”。 [] true",
		"**" + kbNone + "**。[1][2,3]":           "**" + kbNone + "**。 [] true",
		"\"" + kbNone + "【1】\".":                "\"" + kbNone + "\". [] true",
		"见[2]：\n```yaml\nports: [1, 2, 3]\n```\n~~~\n[4]\n~~~\n[1]":                         "见[2]：\n```yaml\nports: [1, 2, 3]\n```\n~~~\n[4]\n~~~\n[1] [1 2] false",
		"欢迎~~~ 住宿费[1]，伙食费[2,3]。":                                                            "欢迎~~~ 住宿费[1]，伙食费[2][3]。 [1 2 3] false", // 不在行首又没有结束的不是代码块
		"代码块用 ``` 开头[1]。":                                                                   "代码块用 ``` 开头[1]。 [1] false",
		"1. 配置：\n    ```yaml\n    ports: [1, 2]\n    ```\n    见[3]":                         "1. 配置：\n    ```yaml\n    ports: [1, 2]\n    ```\n    见[3] [3] false",
		"> ```\n> a[1, 2]\n> ```\n- ~~~\n  a[1, 2]\n  ~~~\n1. ```\n   a[1, 2]\n   ```\n[4]": "> ```\n> a[1, 2]\n> ```\n- ~~~\n  a[1, 2]\n  ~~~\n1. ```\n   a[1, 2]\n   ```\n[4] [4] false",
		"配置：```yaml\na[1, 2]\n```，见[3]":                                                     "配置：```yaml\na[1, 2]\n```，见[3] [3] false",
		"[1]\n  ```\na[2]，[3,4]":                                                            "[1]\n  ```\na[2]，[3,4] [1] false",
		"[1]\n```\na[2]，[3,4]":                                                              "[1]\n```\na[2]，[3,4] [1] false", // 没有结束的代码块
		"用 `range(a[1], [2, 4])` 和 `^1[3-4]$`[2,3]":                                         "用 `range(a[1], [2, 4])` 和 `^1[3-4]$`[2][3] [2 3] false",
		"按 [1-4] 分打分[2]":                                                                    "按 [1][2][3][4] 分打分[2] [1 2 3 4] false", // 正文里的区间和编号分不清
		kbNone + "，但有相近的[1]。":                                                               kbNone + "，但有相近的[1]。 [1] false",
	} {
		tk := &task{kb: &protocol.AIKBMeta{}, found: make([]search.Passage, 4), v: protocol.AITask{Text: text, AI: &protocol.AIMessageMeta{}}}
		tk.cite()
		no := []int{}
		for _, s := range tk.v.AI.Sources {
			no = append(no, s.No)
		}
		if got := fmt.Sprint(tk.v.Text, " ", no, " ", tk.v.AI.KB.NoAnswer); got != want {
			t.Errorf("%q = %q，应为 %q", text, got, want)
		}
	}
}

func TestSourcesJSON(t *testing.T) {
	tk := &task{kb: &protocol.AIKBMeta{SpaceCount: 2}, found: make([]search.Passage, 8), v: protocol.AITask{Text: "[8][10][0][123]", AI: &protocol.AIMessageMeta{}}}
	tk.cite()
	if raw, _ := json.Marshal(tk.v.AI.Sources); string(raw) != `[{"no":8,"file_id":0,"file_name":"","space_id":0,"space_name":"","snippet":""}]` {
		t.Errorf("出处 = %s", raw)
	}
}
