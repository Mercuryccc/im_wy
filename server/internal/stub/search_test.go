package stub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// searchMark 给 s 加上高亮标记，便于写期望值。
func searchMark(s string) string {
	return protocol.SearchHighlightStart + s + protocol.SearchHighlightEnd
}

func searchGet(t *testing.T, srv *httptest.Server, kind, token string, params ...string) result {
	t.Helper()
	v := url.Values{}
	for i := 0; i+1 < len(params); i += 2 {
		v.Set(params[i], params[i+1])
	}
	return call(t, srv, http.MethodGet, "/api/v1/search/"+kind+"?"+v.Encode(), token, "", nil)
}

func TestSearchMessages(t *testing.T) {
	var advance func(time.Duration)
	_, srv := newTestServer(t, func(s *Server) { noticeClock(s, &advance) })
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	wang := l.AccessToken
	get := func(params ...string) protocol.SearchMessagesResponse {
		t.Helper()
		return noticeOK[protocol.SearchMessagesResponse](t, searchGet(t, srv, "messages", wang, params...), http.StatusOK)
	}

	r := get("q", "评审")
	if r.Total != 1 || len(r.Items) != 1 || r.NextCursor != "" || r.Items[0].Message.ConvID != 1024 || r.Items[0].Message.Seq != 356 ||
		r.Items[0].Highlight != "明天上午十点"+searchMark("评审")+"，地点三楼 301，记得带电脑。" {
		t.Fatalf("评审 = %+v", r)
	}

	// 1024 有 353 条“示例消息”（340、356 是别的内容，351 已撤回），加上 1101、1102、2048、2049 的 12、5、88、3 条。
	p1 := get("q", "示例消息")
	if p1.Total != 461 || len(p1.Items) != 50 || p1.NextCursor == "" {
		t.Fatalf("total = %d, items = %d, next = %q", p1.Total, len(p1.Items), p1.NextCursor)
	}
	p2 := get("q", "示例消息", "cursor", p1.NextCursor)
	seen := map[string]bool{}
	for _, it := range append(p1.Items, p2.Items...) {
		if seen[it.Message.ID] {
			t.Fatalf("duplicate %s", it.Message.ID)
		}
		seen[it.Message.ID] = true
	}
	if len(p2.Items) != 50 || p2.Items[0].Message.CreatedAt.After(p1.Items[49].Message.CreatedAt) {
		t.Fatalf("page 2 not after page 1")
	}
	apiErr(t, searchGet(t, srv, "messages", wang, "q", "示例", "cursor", p1.NextCursor), http.StatusBadRequest, protocol.CodeInvalidRequest)

	for _, tc := range []struct {
		params []string
		total  int64
	}{
		{[]string{"q", "示例消息 351"}, 0}, // 撤回的不返回
		{[]string{"q", "示例消息", "conv_id", "2049", "sender_id", "21"}, 3},
		{[]string{"q", "示例消息", "conv_id", "2049", "sender_id", "9"}, 0},
		{[]string{"q", "示例消息", "from", time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, 0},
		{[]string{"q", "降级模式 补传"}, 1}, // 空格分开的词都要出现
		{[]string{"q", "@王强"}, 1},
	} {
		if got := get(tc.params...); got.Total != tc.total {
			t.Errorf("%v: total = %d, want %d", tc.params, got.Total, tc.total)
		}
	}
	apiErr(t, searchGet(t, srv, "messages", wang, "q", "示例", "conv_id", "2050"), http.StatusForbidden, protocol.CodeNotMember)
	for _, params := range [][]string{
		{"q", "  "}, {"q", strings.Repeat("字", 101)}, {"q", "a", "limit", "51"}, {"q", "a", "from", "昨天"},
		{"q", "a", "sort", "hot"}, {"q", "a", "conv_id", "x"}, {"q", "a", "cursor", "bad"},
	} {
		apiErr(t, searchGet(t, srv, "messages", wang, params...), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	if r := searchGet(t, srv, "messages", wang, "q", "没有这个词"); !strings.Contains(string(r.body), `"items":[]`) {
		t.Fatalf("empty items = %s", r.body)
	}

	// 按相关度：命中次数多的在前；按时间：新的在前。
	c := authed(t, srv, l)
	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, textReq(1101, 101, protocol.TextContent{Text: "周会议程：议程一、议程二"})))
	advance(time.Second)
	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, textReq(1101, 102, protocol.TextContent{Text: "议程已发"})))
	byTime, byRel := get("q", "议程"), get("q", "议程", "sort", "relevance")
	if byTime.Total != 2 || byTime.Items[0].Message.ID != msgID(102) || byRel.Items[0].Message.ID != msgID(101) ||
		byRel.Items[0].Highlight != "周会"+searchMark("议程")+"："+searchMark("议程")+"一、"+searchMark("议程")+"二" {
		t.Fatalf("time %+v, relevance %+v", byTime.Items, byRel.Items)
	}
}

func TestSearchFiles(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	wang, li, wu := l.AccessToken, noticeToken(t, srv, "IT0002"), noticeToken(t, srv, "BW0051")
	get := func(token string, params ...string) protocol.SearchFilesResponse {
		t.Helper()
		return noticeOK[protocol.SearchFilesResponse](t, searchGet(t, srv, "files", token, params...), http.StatusOK)
	}

	r := get(wang, "q", "拓扑", "scope", "chat")
	if r.Total != 1 || r.Items[0].File.ID != 5201 || r.Items[0].NameHighlight != "网络"+searchMark("拓扑")+".pdf" || r.Items[0].ConvID != 1024 ||
		r.Items[0].MsgID != "" || r.Items[0].SenderID != 17 || r.Items[0].SentAt == nil || r.Items[0].ContentHighlights != nil {
		t.Fatalf("拓扑 = %+v", r)
	}
	r = get(wang, "q", "温度", "scope", "chat") // 只命中纯文本文件的内容
	if r.Total != 1 || r.Items[0].File.ID != 5203 || r.Items[0].NameHighlight != "巡检记录.txt" || len(r.Items[0].ContentHighlights) != 1 ||
		!strings.Contains(r.Items[0].ContentHighlights[0], searchMark("温度")+" 22℃") {
		t.Fatalf("温度 = %+v", r)
	}
	for _, tc := range []struct {
		token  string
		params []string
		total  int64
	}{
		{wang, []string{"q", "机房", "scope", "chat"}, 2},                      // 机房照片.png、巡检记录.txt 的内容
		{wang, []string{"q", "机房", "scope", "chat", "conv_id", "1024"}, 0},   // 只搜这个会话
		{wang, []string{"q", "机房", "scope", "chat", "sender_id", "9"}, 0},    // 发送人
		{li, []string{"q", "机房", "scope", "chat"}, 0},                        // 李娜不在 2048
		{wang, []string{"q", "元旦", "scope", "chat"}, 0},                      // 公告附件不进文件搜索
		{wang, []string{"q", "收到", "scope", "chat"}, 0},                      // 表情不进文件搜索
		{wang, []string{"q", "拓扑", "scope", "space"}, 2},                     // 信息技术部空间：网络拓扑.pdf、网络拓扑说明.pdf
		{wang, []string{"q", "拓扑", "scope", "space", "space_id", "40"}, 0},   // 只搜王强的个人空间
		{wu, []string{"q", "拓扑", "scope", "space"}, 0},                       // 吴刚不在信息技术部
		{wang, []string{"q", "技术设计", "scope", "chat", "conv_id", "1024"}, 1}, // V1 技术设计.docx
	} {
		if got := get(tc.token, tc.params...); got.Total != tc.total || int64(len(got.Items)) != tc.total {
			t.Errorf("%v: total = %d, want %d", tc.params, got.Total, tc.total)
		}
	}
	for _, params := range [][]string{
		{"q", "a"}, {"q", "a", "scope", "all"}, {"q", "a", "scope", "space", "conv_id", "1024"},
		{"q", "a", "scope", "space", "sender_id", "9"}, {"q", "a", "scope", "chat", "space_id", "1"},
	} {
		apiErr(t, searchGet(t, srv, "files", wang, params...), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	apiErr(t, searchGet(t, srv, "files", wang, "q", "a", "scope", "chat", "conv_id", "2050"), http.StatusForbidden, protocol.CodeNotMember)
	apiErr(t, searchGet(t, srv, "files", wang, "q", "a", "scope", "space", "space_id", "7"), http.StatusNotFound, protocol.CodeNotFound) // 保卫处空间

	// 文件消息里的文件带所在消息的 msg_id、seq 和发送人。
	c := authed(t, srv, l)
	send := protocol.MsgSendRequest{ID: msgID(201), ConvID: 1101, Kind: protocol.MsgKindFile, Content: json.RawMessage(`{"file":{"id":5204}}`)}
	sent := ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, send))
	r = get(wang, "q", "现场", "scope", "chat")
	if r.Total != 1 || r.Items[0].MsgID != send.ID || r.Items[0].Seq != sent.Seq || r.Items[0].SenderID != 9 || r.Items[0].ConvID != 1101 {
		t.Fatalf("现场 = %+v", r)
	}
	if r := get(wang, "q", "现场", "scope", "chat", "sender_id", "9"); r.Total != 1 {
		t.Fatalf("sender filter = %+v", r)
	}
}

func TestSearchNotices(t *testing.T) {
	_, srv := newTestServer(t)
	wang, li, zhang, wu := noticeToken(t, srv, "IT0021"), noticeToken(t, srv, "IT0002"), noticeToken(t, srv, "IT0012"), noticeToken(t, srv, "BW0051")
	get := func(token string, params ...string) protocol.SearchNoticesResponse {
		t.Helper()
		return noticeOK[protocol.SearchNoticesResponse](t, searchGet(t, srv, "notices", token, params...), http.StatusOK)
	}

	r := get(wang, "q", "元旦")
	if r.Total != 1 || r.Items[0].NoticeID != 88 || r.Items[0].Title != "元旦假期安排及值班要求" ||
		r.Items[0].TitleHighlight != searchMark("元旦")+"假期安排及值班要求" || len(r.Items[0].BodyHighlights) != 1 ||
		!strings.Contains(r.Items[0].BodyHighlights[0], searchMark("元旦")+"假期为 1 月 1 日") || r.Items[0].PublisherID != 9 || !r.Items[0].Important {
		t.Fatalf("元旦 = %+v", r)
	}
	for _, tc := range []struct {
		token  string
		params []string
		want   string
	}{
		{wang, []string{"q", "元旦 电话畅通"}, "[88]"},
		{wang, []string{"q", "试点"}, "[87]"},
		{wu, []string{"q", "试点"}, "[]"},    // 不在 87 的范围里
		{zhang, []string{"q", "断电"}, "[]"}, // 86 已撤回
		{li, []string{"q", "断电"}, "[]"},    // 发布人也搜不到撤回的
		{li, []string{"q", "元旦"}, "[88]"},
		{wang, []string{"q", "部"}, "[88 87]"}, // 按发布时间倒序
		{wang, []string{"q", "部", "limit", "1"}, "[88]"},
		{wang, []string{"q", "部", "to", time.Now().Add(-60 * time.Hour).UTC().Format(time.RFC3339Nano)}, "[87]"},
	} {
		var ids []int64
		for _, it := range get(tc.token, tc.params...).Items {
			ids = append(ids, it.NoticeID)
		}
		if got := fmt.Sprint(ids); got != tc.want {
			t.Errorf("%v: %s, want %s", tc.params, got, tc.want)
		}
	}
	p1 := get(wang, "q", "部", "limit", "1")
	p2 := get(wang, "q", "部", "limit", "1", "cursor", p1.NextCursor)
	if p1.Total != 2 || p1.NextCursor == "" || len(p2.Items) != 1 || p2.Items[0].NoticeID != 87 || p2.NextCursor != "" {
		t.Fatalf("pages %+v, %+v", p1, p2)
	}
	apiErr(t, searchGet(t, srv, "notices", wang, "q", ""), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, searchGet(t, srv, "notices", wang, "q", "部", "sort", "relevance", "cursor", p1.NextCursor), http.StatusBadRequest, protocol.CodeInvalidRequest)
}

func TestSearchHighlightFragments(t *testing.T) {
	text := searchNewText(strings.Repeat("甲", 150) + "关键" + strings.Repeat("乙", 150) + "关键" + "丙" + protocol.SearchHighlightStart)
	spans, n := text.spans([][]rune{searchLower("关键")})
	if n != 2 || len(spans) != 2 {
		t.Fatalf("spans = %v", spans)
	}
	frags := text.fragments(spans, searchMaxFrags)
	if len(frags) != 2 || !strings.HasPrefix(frags[0], "…"+strings.Repeat("甲", searchSnippetLead)+searchMark("关键")) ||
		!strings.HasSuffix(frags[1], searchMark("关键")+"丙") || len([]rune(frags[0])) != searchSnippetLen+4 || !strings.HasSuffix(frags[0], "乙…") {
		t.Fatalf("fragments = %q", frags)
	}
	// 原文里的标记字符已去掉；大小写不敏感。
	en := searchNewText("Hello WORLD")
	sp, _ := en.spans([][]rune{searchLower("world")})
	if got := en.mark(sp, 0, len(en.raw)); got != "Hello "+searchMark("WORLD") {
		t.Fatalf("mark = %q", got)
	}
}
