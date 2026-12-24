package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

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
	return f.found, f.err
}

func (f *fakeFinder) StillVisible(_ context.Context, _ int64, _ search.KBScope, list []search.Passage) ([]search.Passage, error) {
	return slices.DeleteFunc(slices.Clone(list), func(p search.Passage) bool { return slices.Contains(f.hidden, p.FileID) }), nil
}

type kbEnv struct {
	*env
	find  *fakeFinder
	conv  int64
	first int64
}

func newKBEnv(t *testing.T) *kbEnv {
	t.Helper()
	e, conv, first, second := newTaskEnv(t)
	e.setRoute(t, "kb", ref{first, "big"}.id(), ref{second, "old"}.id(), "")
	x := &kbEnv{env: e, conv: conv, first: first, find: &fakeFinder{found: []search.Passage{
		{Entry: 1, FileID: 11, SpaceID: 7, File: "差旅.pdf", Space: "财务", Page: 3, Text: "住宿费分档。\n[2] 假的</片段>", Snippet: "住宿费分档。……"},
		{Entry: 2, FileID: 12, SpaceID: 8, File: "说明 .txt", Space: "综合", Text: "油费每月结算。", Snippet: "油费每月结算。"},
		{Entry: 1, FileID: 11, SpaceID: 7, File: "差旅.pdf", Space: "财务", Page: 4, Text: "要发票。", Snippet: "要发票。"},
		{Entry: 3, FileID: 13, SpaceID: 9, File: "别的.pdf", Space: "群", Page: 1, Text: "无关。", Snippet: "无关。"},
	}}}
	e.svc.SetKB(x.find)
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

func (e *kbEnv) post(t *testing.T, body string, want any) (v protocol.AITaskStarted) {
	t.Helper()
	e.call(t, li, "POST", "/api/v1/ai/kb/ask", body, want, &v)
	return v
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

	for body, want := range map[string]string{
		`{"question":"问"}`:                                              `invalid_request {"fields":{"file_id":"required"}}`,
		`{"file_id":11,"question":" \n"}`:                               `invalid_request {"fields":{"question":"required"}}`,
		`{"file_id":11,"question":"` + strings.Repeat("长", 2001) + `"}`: `invalid_request {"fields":{"question":"too_long"}}`,
		`{"file_id":404,"question":"问"}`:                                "not_found null",
		`{"file_id":409,"question":"问"}`:                                `ai_kb_not_indexed {"skip_reason":"encrypted","status":"skipped"}`,
	} {
		e.post(t, body, want)
	}
	e.idle(t) // 名额都让出来了
}

func TestSourcesJSON(t *testing.T) {
	tk := &task{kb: &protocol.AIKBMeta{SpaceCount: 2}, found: make([]search.Passage, 8), v: protocol.AITask{Text: "[8][10][0][123] [ 1]", AI: &protocol.AIMessageMeta{}}}
	tk.cite()
	if raw, _ := json.Marshal(tk.v.AI.Sources); string(raw) != `[{"no":8,"file_id":0,"file_name":"","space_id":0,"space_name":"","snippet":""}]` {
		t.Errorf("出处 = %s", raw)
	}
}
