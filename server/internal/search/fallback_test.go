package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/es"
	"im/server/internal/im"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

// 验收：Elasticsearch 停了时，会话内搜索退回 MySQL 最近 1 万条，翻页接得上；全局搜索提示搜索服务暂不可用。
func TestDegradedSearch(t *testing.T) {
	conn := mysqltest.New(t)
	e := &env{conn: conn, store: im.NewStore(conn), x: NewIndex(es.New("http://127.0.0.1:1", "", ""), "")}
	a := e.group(t, 1, 2)
	conv := "&conv_id=" + strconv.FormatInt(a, 10)
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, status, joined_seq, joined_at) VALUES (?, 4, 'active', 2, ?)", a, t0)
	e.send(t, a, 1, protocol.MsgKindText, "第一次 Review 评审")
	second := e.send(t, a, 2, protocol.MsgKindText, "第二次评审")
	third := e.send(t, a, 1, protocol.MsgKindText, "第三次评审")
	e.send(t, a, 1, protocol.MsgKindText, "无关的话 100% _")
	e.recall(t, second) // 另写一条 system 消息，序号 5
	e.send(t, a, 2, protocol.MsgKindFile, "评审意见.docx")
	e.quote(t, third, second)

	res, fail := e.search(t, 1, "q=评审"+conv)
	if fail != "" || !res.Degraded || res.Scanned != 6 || res.Total != 3 || res.TotalCapped {
		t.Fatalf("退回 MySQL = %+v，%s", res, fail)
	}
	wantSeqs(t, "不含撤回的", e.found(t, 1, "q=评审"+conv), 6, 3, 1)
	wantSeqs(t, "入群之后的", e.found(t, 4, "q=评审"+conv), 6, 3)
	wantSeqs(t, "不分大小写，多个词都要有", e.found(t, 1, "q=review+第一次"+conv), 1)
	wantSeqs(t, "通配符按字面", e.found(t, 1, "q="+url.QueryEscape("100% _")+conv), 4)
	wantSeqs(t, "百分号不是通配符", e.found(t, 1, "q="+url.QueryEscape("第%评审")+conv))
	wantSeqs(t, "按发送人", e.found(t, 1, "q=评审&sender_id=1"+conv), 3, 1)
	wantSeqs(t, "按时间", e.found(t, 1, "q=评审&to="+url.QueryEscape(third.CreatedAt.Format(time.RFC3339Nano))+conv), 1)
	wantSeqs(t, "相关度排序被忽略", e.found(t, 1, "q=评审&sort=relevance"+conv), 6, 3, 1)
	noSummary(t, res.Items[1])
	if h := show(res.Items[2].Highlight); h != "第一次 Review [评审]" {
		t.Errorf("片段 = %s", h)
	}

	var got []int64
	cursor := ""
	for range 4 {
		res, fail := e.search(t, 1, "limit=1&q=评审"+conv+"&cursor="+cursor)
		if fail != "" || len(res.Items) != 1 || res.Total != 3 {
			t.Fatalf("翻页 = %+v，%s", res, fail)
		}
		got = append(got, res.Items[0].Message.Seq)
		if cursor = res.NextCursor; cursor == "" {
			break
		}
	}
	wantSeqs(t, "翻页", got, 6, 3, 1)

	// 首页是 Elasticsearch 给的，翻页时它停了：按时间排序的接着往前，按相关度的接不上
	for sort, want := range map[string]string{"time": "", "relevance": "503 unavailable"} {
		r := request{condition: condition{q: "评审", sort: sort}, family: messages, scope: []int64{a, 0}}
		c := cursorOf(r, `1799635332348`, `"`+third.ID.String()+`"`)
		res, fail := e.search(t, 1, "q=评审&sort="+sort+conv+"&cursor="+c)
		if fail != want || fail == "" && (len(res.Items) != 1 || res.Items[0].Message.Seq != 1) {
			t.Errorf("接着 Elasticsearch 的游标，按 %s = %+v，%s", sort, res, fail)
		}
	}
	if _, fail := e.search(t, 1, "q=评审"); fail != "503 unavailable" {
		t.Errorf("全局搜索 = %s", fail)
	}
	if _, fail := e.search(t, 9, "q=评审"+conv); fail != "403 not_member" {
		t.Errorf("不是成员 = %s", fail)
	}
	// 刚启动时，存用户的索引还没恢复，返回 401：也算不可用
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	e.x = NewIndex(es.New(srv.URL, "", ""), "")
	if res, fail := e.search(t, 1, "q=评审"+conv); fail != "" || !res.Degraded || res.Total != 3 {
		t.Errorf("401 时会话内搜索 = %+v，%s", res, fail)
	}
	if _, fail := e.search(t, 1, "q=评审"); fail != "503 unavailable" {
		t.Errorf("401 时全局搜索 = %s", fail)
	}
	if st, _, err := e.x.Status(t.Context()); err != nil || st.Health != protocol.MonitorESUnavailable {
		t.Errorf("401 时监控页的状态 = %+v，%v", st, err)
	}
	e.x = nil // 没有设置 Elasticsearch 时会话内搜索也能用
	wantSeqs(t, "没有设置 Elasticsearch", e.found(t, 1, "q=评审"+conv), 6, 3, 1)
}

// quote 让消息 m 引用 q，摘要是 q 的正文。
func (e *env) quote(t *testing.T, m, q im.Message) {
	t.Helper()
	e.exec(t, "UPDATE messages SET content = JSON_SET(content, '$.quote', JSON_OBJECT('msg_id', ?, 'seq', ?, 'summary', ?)) WHERE id = ?",
		q.ID.String(), q.Seq, q.ContentText, m.ID[:])
}

// noSummary 检查 it 引用的消息撤回以后，摘要没有了，别的还在。
func noSummary(t *testing.T, it protocol.SearchMessageHit) {
	t.Helper()
	var c protocol.TextContent
	if err := json.Unmarshal(it.Message.Content, &c); err != nil || c.Text == "" || c.Quote == nil || c.Quote.Seq != 2 || c.Quote.Summary != "" {
		t.Errorf("引用 = %+v %v", c.Quote, err)
	}
}

// 从 Elasticsearch 搜到的，引用的消息撤回了也不带摘要。
func TestSearchRecalledQuote(t *testing.T) {
	conn := mysqltest.New(t)
	e := &env{conn: conn, store: im.NewStore(conn)}
	a := e.group(t, 1, 2)
	first, second := e.send(t, a, 1, protocol.MsgKindText, "评审一"), e.send(t, a, 2, protocol.MsgKindText, "评审二")
	e.quote(t, first, second)
	e.recall(t, second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"hits":{"total":{"value":2,"relation":"eq"},"hits":[{"_id":%q,"sort":[2]},{"_id":%q,"sort":[1]}]}}`, second.ID, first.ID)
	}))
	defer srv.Close()
	e.x = NewIndex(es.New(srv.URL, "", ""), "")
	res, fail := e.search(t, 1, "q=评审")
	if fail != "" || len(res.Items) != 1 || res.Items[0].Message.Seq != 1 || res.Items[0].Highlight != "评审一" && show(res.Items[0].Highlight) != "[评审]一" {
		t.Fatalf("搜到 %+v，%s", res, fail)
	}
	noSummary(t, res.Items[0])
}

func cursorOf(r request, after ...string) string {
	c := cursor{Digest: r.digest()}
	for _, a := range after {
		c.After = append(c.After, json.RawMessage(a))
	}
	return c.encode()
}

// 只扫最近 1 万条，分批读也不重不漏。
func TestScanLimit(t *testing.T) {
	conn := mysqltest.New(t)
	e := &env{conn: conn, store: im.NewStore(conn)}
	a := e.group(t, 1)
	const n = scanMax + 5
	for from := 1; from <= n; from += 1000 { // 直接写表，免得一条条发
		sql, args := "INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at) VALUES ", []any{}
		for seq := from; seq < from+1000 && seq <= n; seq++ {
			if seq > from {
				sql += ","
			}
			sql += "(?, ?, UNHEX(?), 'user', 1, 'text', '{}', ?, ?, ?)"
			text := "普通的话"
			if seq%1000 == 5 { // 5、1005 … 10005，其中 5 在 1 万条之外
				text = "评审"
			}
			args = append(args, a, seq, fmt.Sprintf("0193000000007000800000%010x", seq), text, seq, t0)
		}
		e.exec(t, sql, args...)
	}
	res, fail := e.search(t, 1, "q=评审&conv_id="+strconv.FormatInt(a, 10))
	if fail != "" || res.Scanned != scanMax || res.Total != 10 || res.Items[0].Message.Seq != n || res.Items[9].Message.Seq != 1005 {
		t.Errorf("扫描 = %+v，%s", res, fail)
	}
}

// 一直没有响应时和 2 秒没查完一样，提示缩小范围；会话内搜索据此退回 MySQL。
func TestSearchNoReply(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer srv.Close()
	defer close(stop)
	s := NewService(nil, NewIndex(es.New(srv.URL, "", ""), ""), nil, nil)
	start := time.Now()
	_, err := s.query(t.Context(), request{condition: condition{q: "a", limit: 1}, family: messages}, "time")
	var e *Error
	if !errors.As(err, &e) || e.Body.Code != protocol.CodeSearchTooBroad || !errors.Is(err, errNoReply) {
		t.Errorf("err = %v", err)
	}
	if d := time.Since(start); d > replyTimeout+2*time.Second {
		t.Errorf("等了 %s", d)
	}
}

func (e *env) searchFiles(t *testing.T, user int64, params string) (*protocol.SearchFilesResponse, string) {
	t.Helper()
	svc := NewService(e.conn, e.x, e.store, nil)
	if e.spaces != nil {
		svc.SetSpaces(e.spaces)
	}
	h := NewHandler(svc, func(*gin.Context) {}, func(*gin.Context) int64 { return user })
	r := gin.New()
	h.Register(r)
	code, body := get(r, "/api/v1/search/files?"+params)
	if code != 200 {
		var f struct{ Err protocol.Error }
		_ = json.Unmarshal(body, &f)
		return nil, strconv.Itoa(code) + " " + f.Err.Code
	}
	var res protocol.SearchFilesResponse
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	return &res, ""
}

func TestFileParams(t *testing.T) {
	e := &env{spaces: fakeSpaces{}} // 什么空间都没有
	for params, want := range map[string]string{
		"q=a": "400 invalid_request", "q=a&scope=x": "400 invalid_request", "q=a&scope=chat&space_id=1": "400 invalid_request",
		"q=a&scope=space&conv_id=1": "400 invalid_request", "q=a&scope=space&space_id=1": "404 not_found", "q=a&scope=space": "",
	} {
		if _, fail := e.searchFiles(t, 1, params); fail != want {
			t.Errorf("%s = %q，应为 %q", params, fail, want)
		}
	}
}

// 验收：按文件名、PDF 正文都能搜到聊天文件；入群前、退群后、撤回的搜不到。
func TestSearchFiles(t *testing.T) {
	e := newEnv(t)
	a := e.group(t, 1, 2)
	pdf := e.blob(t, "PDF 原文")
	e.setText(t, pdf, "一、锅炉房每周巡检。二、欧阳春晓负责记录。")
	m1, f1 := e.sendFile(t, a, 1, protocol.MsgKindFile, "季度报告.pdf", pdf)
	_, f2 := e.sendFile(t, a, 2, protocol.MsgKindImage, "锅炉照片.png", e.blob(t, "图"))
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, status, joined_seq, joined_at) VALUES (?, 4, 'active', 1, ?)", a, t0)
	e.index(t)

	ids := func(user int64, q string) []int64 {
		t.Helper()
		res, fail := e.searchFiles(t, user, "scope=chat&q="+q)
		if fail != "" {
			t.Fatalf("搜 %s：%s", q, fail)
		}
		out := []int64{}
		for _, it := range res.Items {
			out = append(out, it.File.ID)
		}
		return out
	}
	wantSeqs(t, "文件名和正文", ids(1, "锅炉"), f2, f1)
	wantSeqs(t, "两个词分别在文件名和正文里", ids(1, "季度+巡检"), f1)
	wantSeqs(t, "按发送人", ids(1, "锅炉&sender_id=2"), f2)
	wantSeqs(t, "中途入群的人", ids(4, "锅炉"), f2)
	wantSeqs(t, "不在会话里的人", ids(9, "锅炉"))
	res, fail := e.searchFiles(t, 1, "scope=chat&q=春晓")
	if fail != "" || len(res.Items) != 1 || res.Total != 1 {
		t.Fatalf("按正文搜 = %+v，%s", res, fail)
	}
	it := res.Items[0]
	if it.File.Size != int64(len("PDF 原文")) || it.NameHighlight != "季度报告.pdf" || len(it.ContentHighlights) == 0 ||
		it.MsgID != m1.ID.String() || it.Seq != m1.Seq || it.SenderID != 1 || !it.SentAt.Equal(m1.CreatedAt) {
		t.Errorf("命中 = %+v", it)
	}
	if res, _ := e.searchFiles(t, 1, "scope=chat&q=季度"); show(res.Items[0].NameHighlight) != "[季度]报告.pdf" || len(res.Items[0].ContentHighlights) != 0 {
		t.Errorf("只命中文件名 = %+v", res.Items[0])
	}
	e.recall(t, m1) // 索引还没跟上
	wantSeqs(t, "撤回后", ids(1, "巡检"))
	e.x = NewIndex(es.New("http://127.0.0.1:1", "", ""), "")
	if _, fail := e.searchFiles(t, 1, "scope=chat&q=锅炉&conv_id="+strconv.FormatInt(a, 10)); fail != "503 unavailable" {
		t.Errorf("Elasticsearch 停了 = %s；文件搜索没有 MySQL 退路", fail)
	}
}
