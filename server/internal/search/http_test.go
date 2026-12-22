package search

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/im"
	"im/server/internal/protocol"
)

// 参数校验在查数据库之前。
func TestParams(t *testing.T) {
	h := NewHandler(NewService(nil, nil, nil, nil), func(c *gin.Context) {}, func(*gin.Context) int64 { return 1 })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h.Register(r)
	for query, want := range map[string]map[string]string{
		"":                                       {"q": "required"},
		"q=%20%20":                               {"q": "required"},
		"q=" + strings.Repeat("a", 101):          {"q": "too_long"},
		"q=a&sort=x&limit=51&from=1&conv_id=-1":  {"sort": "invalid", "limit": "out_of_range", "from": "invalid", "conv_id": "invalid"},
		"q=a&limit=0&to=2027-01-01&sender_id=ab": {"limit": "out_of_range", "to": "invalid", "sender_id": "invalid"},
	} {
		code, body := get(r, "/api/v1/search/messages?"+query)
		var e struct {
			Err struct {
				Code    string
				Details struct{ Fields map[string]string }
			}
		}
		_ = json.Unmarshal(body, &e)
		if code != 400 || e.Err.Code != protocol.CodeInvalidRequest || len(e.Err.Details.Fields) != len(want) {
			t.Errorf("%s = %d %s", query, code, body)
			continue
		}
		for k, v := range want {
			if e.Err.Details.Fields[k] != v {
				t.Errorf("%s：%s = %q，应为 %q", query, k, e.Err.Details.Fields[k], v)
			}
		}
	}
}

func get(h http.Handler, path string) (int, []byte) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code, w.Body.Bytes()
}

// ---- 下面对着真实的 MySQL 和 Elasticsearch ----

func (e *env) search(t *testing.T, user int64, params string) (*protocol.SearchMessagesResponse, string) {
	t.Helper()
	h := NewHandler(NewService(e.conn, e.x, e.store, nil), func(*gin.Context) {}, func(*gin.Context) int64 { return user })
	r := gin.New()
	h.Register(r)
	code, body := get(r, "/api/v1/search/messages?"+params)
	if code != 200 {
		var f struct{ Err protocol.Error }
		_ = json.Unmarshal(body, &f)
		return nil, strconv.Itoa(code) + " " + f.Err.Code
	}
	var res protocol.SearchMessagesResponse
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	return &res, ""
}

// found 是搜到的消息的序号，按返回的顺序。
func (e *env) found(t *testing.T, user int64, params string) []int64 {
	t.Helper()
	res, fail := e.search(t, user, params)
	if fail != "" {
		t.Fatalf("搜 %s：%s", params, fail)
	}
	out := []int64{}
	for _, it := range res.Items {
		out = append(out, it.Message.Seq)
	}
	return out
}

func wantSeqs(t *testing.T, name string, got []int64, want ...int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s = %v，应为 %v", name, got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s = %v，应为 %v", name, got, want)
			return
		}
	}
}

// 验收：搜不到入群前、退群后和已撤回的消息；索引还没跟上时也搜不到。
func TestSearchPermission(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1, 2, 3)
	e.send(t, conv, 1, protocol.MsgKindText, "评审安排一")
	m2 := e.send(t, conv, 2, protocol.MsgKindText, "评审安排二")
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, status, joined_seq, joined_at) VALUES (?, 4, 'active', 1, ?)", conv, t0)
	e.send(t, e.group(t, 5), 5, protocol.MsgKindText, "别的群的评审")
	e.index(t)

	wantSeqs(t, "群成员", e.found(t, 1, "q=评审"), 2, 1)
	wantSeqs(t, "中途入群的人", e.found(t, 4, "q=评审"), 2)
	wantSeqs(t, "不在任何会话里的人", e.found(t, 9, "q=评审"))
	for _, conv := range []int64{conv, conv + 100} {
		if _, fail := e.search(t, 9, "q=评审&conv_id="+strconv.FormatInt(conv, 10)); fail != "403 not_member" {
			t.Errorf("不是成员 = %s", fail)
		}
	}

	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 2 WHERE conv_id = ? AND user_id = 3", conv)
	wantSeqs(t, "退群的人", e.found(t, 3, "q=评审"))
	e.recall(t, m2) // 还没更新索引
	wantSeqs(t, "刚撤回、索引还没跟上", e.found(t, 1, "q=评审"), 1)
	e.index(t)
	if res, _ := e.search(t, 1, "q=评审"); res.Total != 1 {
		t.Errorf("撤回的消息还算在总数里：%d", res.Total)
	}

	// 索引里的内容错了也不越权：把别的群的消息写成这个群的
	e.exec(t, "UPDATE messages SET recalled_at = NULL WHERE id = ?", m2.ID[:])
	e.exec(t, "UPDATE conversation_members SET joined_seq = 2 WHERE conv_id = ? AND user_id = 4", conv)
	got, err := e.store.SearchableMessages(context.Background(), 4, []im.MsgID{m2.ID})
	if err != nil || len(got) != 0 {
		t.Errorf("复核没挡住入群前的消息：%v，%v", got, err)
	}
}

func TestSearchMessages(t *testing.T) {
	e := newEnv(t)
	if res, fail := e.search(t, 1, "q=评审"); fail != "" || len(res.Items) != 0 || res.Total != 0 {
		t.Errorf("还没有任何消息时 = %v，%s", res, fail)
	}
	a, b := e.group(t, 1, 2), e.group(t, 1, 3)
	first := e.send(t, a, 1, protocol.MsgKindText, "明天在三楼会议室评审")
	e.send(t, a, 2, protocol.MsgKindText, "评审、评审，还是评审")
	e.send(t, b, 3, protocol.MsgKindText, "欧阳春晓说 C++ 的 [评审] 改期")
	e.index(t)
	conv := "&conv_id=" + strconv.FormatInt(a, 10)
	at := func(m time.Time) string { return url.QueryEscape(m.Format(time.RFC3339Nano)) }

	wantSeqs(t, "按时间", e.found(t, 1, "q=评审"), 1, 2, 1)
	wantSeqs(t, "按相关度，出现多次的在前", e.found(t, 1, "sort=relevance&q=评审"+conv), 2, 1)
	wantSeqs(t, "会话内", e.found(t, 1, "q=评审"+conv), 2, 1)
	wantSeqs(t, "按发送人", e.found(t, 1, "q=评审&sender_id=2"), 2)
	wantSeqs(t, "起始时间含", e.found(t, 1, "q=评审"+conv+"&from="+at(first.CreatedAt)), 2, 1)
	wantSeqs(t, "截止时间不含", e.found(t, 1, "q=评审"+conv+"&to="+at(first.CreatedAt.Add(time.Millisecond))), 1)
	wantSeqs(t, "多个词都要有", e.found(t, 1, "q=评审+三楼"), 1)
	wantSeqs(t, "没有的词", e.found(t, 1, "q=锅炉"))
	for _, q := range []string{`"`, `(`, `[评审`, `a:b`, `\`, `*`, `评审~2`, `评审 AND`, `/x/`, `{}^!`} { // 不当查询语法，不报错
		e.found(t, 1, "q="+url.QueryEscape(q))
	}

	for q, want := range map[string]string{"会议室": "明天在三楼[会议室]评审", "春晓": "欧阳[春晓]说 C++ 的 [评审] 改期", "楼": "明天在三[楼]会议室评审"} {
		res, fail := e.search(t, 1, "q="+url.QueryEscape(q))
		if fail != "" || len(res.Items) != 1 || show(res.Items[0].Highlight) != want {
			t.Errorf("搜 %s 的片段 = %+v，%s；应为 %s", q, res, fail, want)
		}
	}

	// 翻页：不重不漏；换了条件不能用旧游标
	for _, sort := range []string{"time", "relevance"} {
		var all []int64
		cursor := ""
		for range 4 {
			res, fail := e.search(t, 1, "limit=1&q=评审&sort="+sort+"&cursor="+cursor)
			if fail != "" || len(res.Items) != 1 || res.Total != 3 {
				t.Fatalf("翻页 = %+v，%s", res, fail)
			}
			all = append(all, res.Items[0].Message.ConvID*10+res.Items[0].Message.Seq)
			if cursor = res.NextCursor; cursor == "" {
				break
			}
			if _, fail := e.search(t, 1, "q=别的&cursor="+cursor); fail != "400 invalid_request" {
				t.Errorf("换了关键词还用旧游标 = %s", fail)
			}
		}
		if len(all) != 3 || all[0] == all[1] || all[1] == all[2] || all[0] == all[2] {
			t.Errorf("按 %s 翻页得到 %v", sort, all)
		}
	}

	e.x = nil // 没有设置 Elasticsearch
	if _, fail := e.search(t, 1, "q=评审"); fail != "503 unavailable" {
		t.Errorf("搜索关闭时 = %s", fail)
	}
}
