package stub

// 搜索：docs/api/http/search.md 的接口桩。不连 Elasticsearch，在内存里做不区分大小写的子串匹配，空格分开的词都要出现：
// 消息搜本人所在会话里看得到的消息；聊天文件按文件名和纯文本文件的内容匹配；公告搜本人收到或发布的、没有撤回的公告。
// 文件库文件（scope=space）的权限按文件库模块的 spaceFileAccess 判断。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	searchQueryMax    = 100     // 关键词去掉首尾空白后最多 100 字
	searchLimitMax    = 50      // 每页默认 50 条，最多 50 条
	searchTotalCap    = 10000   // total 的上限
	searchSnippetLen  = 100     // 片段最长 100 字
	searchSnippetLead = 20      // 片段里第一个命中之前保留的字数
	searchMaxFrags    = 2       // 文件正文、公告正文最多 2 个片段
	searchContentMax  = 1 << 20 // 文件正文最多取前 1 MB
	searchSeedIDMax   = 100000  // newID 从 100001 起分配，ID 不超过它的文件是公共示例文件
)

func init() {
	registerModule(module{name: "search", routes: func(s *Server, _, authed *gin.RouterGroup) {
		authed.GET("/api/v1/search/messages", s.searchHandleMessages)
		authed.GET("/api/v1/search/files", s.searchHandleFiles)
		authed.GET("/api/v1/search/notices", s.searchHandleNotices)
	}})
}

// ---- 查询参数 ----

// searchCommon 是三个搜索接口共用的条件。
type searchCommon struct {
	q      string
	terms  [][]rune // 小写的关键词，按空白分开，都要出现
	from   *time.Time
	to     *time.Time
	sort   string
	limit  int
	cursor string
}

// searchParse 读共用的查询参数，出错的字段写进 fields。
func searchParse(c *gin.Context, fields map[string]any) searchCommon {
	sc := searchCommon{q: strings.TrimSpace(c.Query("q")), sort: c.Query("sort"), limit: searchLimitMax, cursor: c.Query("cursor")}
	for _, w := range strings.Fields(searchClean(sc.q)) {
		sc.terms = append(sc.terms, searchLower(w))
	}
	switch {
	case utf8.RuneCountInString(sc.q) > searchQueryMax:
		fields["q"] = "too_long"
	case len(sc.terms) == 0:
		fields["q"] = "required"
	}
	sc.from = searchTime(c, "from", fields)
	sc.to = searchTime(c, "to", fields)
	switch sc.sort {
	case "":
		sc.sort = protocol.SearchSortTime
	case protocol.SearchSortTime, protocol.SearchSortRelevance:
	default:
		fields["sort"] = "invalid"
	}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > searchLimitMax {
			fields["limit"] = "out_of_range"
		}
		sc.limit = n
	}
	return sc
}

func searchTime(c *gin.Context, name string, fields map[string]any) *time.Time {
	v := c.Query(name)
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		fields[name] = "invalid"
		return nil
	}
	t = t.UTC()
	return &t
}

func searchID(c *gin.Context, name string, fields map[string]any) int64 {
	v := c.Query(name)
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		fields[name] = "invalid"
		return 0
	}
	return n
}

func (sc searchCommon) inRange(t time.Time) bool {
	return (sc.from == nil || !t.Before(*sc.from)) && (sc.to == nil || t.Before(*sc.to))
}

// score 是相关度：按 relevance 排序时为命中次数，按时间排序时为 0。
func (sc searchCommon) score(hits int) int {
	if sc.sort == protocol.SearchSortRelevance {
		return hits
	}
	return 0
}

// ---- 排序与翻页 ----

// searchHit 是一条命中。排序：score 降序、时间降序、key 升序（key 唯一）。
type searchHit[T any] struct {
	score int
	at    int64 // 毫秒
	key   string
	item  T
}

// searchCursor 是接口桩的游标内容：上一页最后一条的排序值（相当于 Elasticsearch 的 search_after）和查询条件的摘要。
type searchCursor struct {
	H string `json:"h"`
	S int    `json:"s"`
	T int64  `json:"t"`
	K string `json:"k"`
}

func searchBefore(as int, at int64, ak string, bs int, bt int64, bk string) bool {
	if as != bs {
		return as > bs
	}
	if at != bt {
		return at > bt
	}
	return ak < bk
}

// searchHash 是查询条件（不含 limit、cursor）的摘要；换了条件再用旧游标时返回 invalid_request。
func searchHash(kind string, cond any) string {
	sum := sha256.Sum256(append([]byte(kind+"\n"), mustJSON(cond)...))
	return hex.EncodeToString(sum[:8])
}

// searchPage 排序并从游标之后取一页，返回这一页、下一页游标和命中总数。
func searchPage[T any](hits []searchHit[T], sc searchCommon, hash string) ([]T, string, int, *apiError) {
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		return searchBefore(a.score, a.at, a.key, b.score, b.at, b.key)
	})
	start := 0
	if sc.cursor != "" {
		var cur searchCursor
		raw, err := base64.RawURLEncoding.DecodeString(sc.cursor)
		if err != nil || json.Unmarshal(raw, &cur) != nil || cur.H != hash {
			return nil, "", 0, badField("cursor", "invalid")
		}
		start = sort.Search(len(hits), func(i int) bool {
			return searchBefore(cur.S, cur.T, cur.K, hits[i].score, hits[i].at, hits[i].key)
		})
	}
	end := min(start+sc.limit, len(hits))
	items := make([]T, 0, end-start)
	for _, h := range hits[start:end] {
		items = append(items, h.item)
	}
	next := ""
	if end < len(hits) {
		last := hits[end-1]
		next = base64.RawURLEncoding.EncodeToString(mustJSON(searchCursor{H: hash, S: last.score, T: last.at, K: last.key}))
	}
	return items, next, len(hits), nil
}

func searchTotal(n int) (int64, bool) {
	if n > searchTotalCap {
		return searchTotalCap, true
	}
	return int64(n), false
}

// ---- 匹配与高亮 ----

var searchCleaner = strings.NewReplacer(protocol.SearchHighlightStart, "", protocol.SearchHighlightEnd, "")

// searchClean 去掉原文里本来就有的高亮标记字符。
func searchClean(s string) string {
	return searchCleaner.Replace(s)
}

// searchLower 逐字符转小写，字符数不变，便于和原文对齐。
func searchLower(s string) []rune {
	r := []rune(s)
	for i, c := range r {
		r[i] = unicode.ToLower(c)
	}
	return r
}

// searchText 是一段待搜索的文字：原文和逐字符对齐的小写形式。
type searchText struct {
	raw   []rune
	lower []rune
}

func searchNewText(s string) searchText {
	s = searchClean(s)
	return searchText{raw: []rune(s), lower: searchLower(s)}
}

func (t searchText) has(term []rune) bool {
	for i := 0; i+len(term) <= len(t.lower); i++ {
		if slices.Equal(t.lower[i:i+len(term)], term) {
			return true
		}
	}
	return false
}

// spans 返回全部命中的位置 [起, 止)（按字符），按起点排序并合并重叠的；第二个返回值是命中次数。
func (t searchText) spans(terms [][]rune) ([][2]int, int) {
	var all [][2]int
	for _, term := range terms {
		for i := 0; i+len(term) <= len(t.lower); i++ {
			if slices.Equal(t.lower[i:i+len(term)], term) {
				all = append(all, [2]int{i, i + len(term)})
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i][0] < all[j][0] })
	var merged [][2]int
	for _, sp := range all {
		if n := len(merged); n > 0 && sp[0] <= merged[n-1][1] {
			merged[n-1][1] = max(merged[n-1][1], sp[1])
			continue
		}
		merged = append(merged, sp)
	}
	return merged, len(all)
}

// mark 返回 raw[from:to]，命中处用 SearchHighlightStart、SearchHighlightEnd 标出，前后截掉了的加“…”。
func (t searchText) mark(spans [][2]int, from, to int) string {
	var b strings.Builder
	if from > 0 {
		b.WriteString("…")
	}
	pos := from
	for _, sp := range spans {
		s, e := max(sp[0], pos), min(sp[1], to)
		if s >= e {
			continue
		}
		b.WriteString(string(t.raw[pos:s]))
		b.WriteString(protocol.SearchHighlightStart)
		b.WriteString(string(t.raw[s:e]))
		b.WriteString(protocol.SearchHighlightEnd)
		pos = e
	}
	b.WriteString(string(t.raw[pos:to]))
	if to < len(t.raw) {
		b.WriteString("…")
	}
	return b.String()
}

// window 返回围绕位置 at 的片段范围：之前保留 searchSnippetLead 字，总长不超过 searchSnippetLen 字。
func (t searchText) window(at int) (int, int) {
	from := max(at-searchSnippetLead, 0)
	to := min(from+searchSnippetLen, len(t.raw))
	return max(to-searchSnippetLen, 0), to
}

// fragments 返回最多 n 个互不重叠的片段，每个围绕一处还没被前面的片段包含的命中。
func (t searchText) fragments(spans [][2]int, n int) []string {
	var out []string
	end := 0
	for _, sp := range spans {
		if len(out) == n {
			break
		}
		if len(out) > 0 && sp[0] < end {
			continue
		}
		from, to := t.window(sp[0])
		from = max(from, end)
		out = append(out, t.mark(spans, from, to))
		end = to
	}
	return out
}

// searchAll 判断每个词是否都至少出现在 texts 的一段里。
func searchAll(terms [][]rune, texts ...searchText) bool {
	for _, term := range terms {
		found := false
		for _, t := range texts {
			if t.has(term) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ---- 消息 ----

// searchMsgText 是消息的检索文本：文字正文、文件和图片的文件名、Markdown 的标题和正文、链接的标题和描述、
// 卡片的标题、聊天记录的标题和其中文字消息的正文；表情和系统事件没有。
func (s *Server) searchMsgText(m protocol.Message) string {
	switch m.Kind {
	case protocol.MsgKindText:
		var v protocol.TextContent
		_ = json.Unmarshal(m.Content, &v)
		return v.Text
	case protocol.MsgKindFile, protocol.MsgKindImage:
		var v struct {
			File protocol.FileRef `json:"file"`
		}
		_ = json.Unmarshal(m.Content, &v)
		if f := s.files[v.File.ID]; v.File.Name == "" && f != nil {
			return f.info.Name
		}
		return v.File.Name
	case protocol.MsgKindMarkdown:
		var v protocol.MarkdownContent
		_ = json.Unmarshal(m.Content, &v)
		return v.Title + "\n" + v.Text
	case protocol.MsgKindLink:
		var v protocol.LinkContent
		_ = json.Unmarshal(m.Content, &v)
		return v.Title + "\n" + v.Desc
	case protocol.MsgKindCard:
		var v protocol.CardContent
		_ = json.Unmarshal(m.Content, &v)
		return v.Title
	case protocol.MsgKindChatRecord:
		var v protocol.ChatRecordContent
		_ = json.Unmarshal(m.Content, &v)
		parts := []string{v.Title}
		for _, it := range v.Items {
			if it.Kind == protocol.MsgKindText {
				var t protocol.TextContent
				_ = json.Unmarshal(it.Content, &t)
				parts = append(parts, t.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func searchNotMember() *apiError {
	return fail(http.StatusForbidden, protocol.CodeNotMember, "你不在这个会话里，不能搜索", nil)
}

// searchVisible 返回 uid 在会话 c 里能看到的消息：序号大于本人的 joined_seq；不是成员时为空。
func searchVisible(c *conv, uid int64) []protocol.Message {
	mem := c.members[uid]
	if mem == nil {
		return nil
	}
	return c.msgs[min(mem.joinedSeq, int64(len(c.msgs))):]
}

func (s *Server) searchHandleMessages(c *gin.Context) {
	uid := s.curUser(c).id
	fields := map[string]any{}
	sc := searchParse(c, fields)
	q := protocol.SearchMessagesQuery{Q: sc.q, ConvID: searchID(c, "conv_id", fields), SenderID: searchID(c, "sender_id", fields),
		From: sc.from, To: sc.to, Sort: sc.sort}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if q.ConvID != 0 {
		if cv := s.convs[q.ConvID]; cv == nil || cv.members[uid] == nil {
			reply(c, 0, nil, searchNotMember())
			return
		}
	}
	var hits []searchHit[protocol.SearchMessageHit]
	for _, cv := range s.convs {
		if q.ConvID != 0 && cv.id != q.ConvID {
			continue
		}
		for _, m := range searchVisible(cv, uid) {
			if m.Recalled != nil || m.Kind == protocol.MsgKindSystem || !sc.inRange(m.CreatedAt) ||
				(q.SenderID != 0 && (m.SenderKind != protocol.SenderUser || m.SenderID != q.SenderID)) {
				continue
			}
			t := searchNewText(s.searchMsgText(m))
			if !searchAll(sc.terms, t) {
				continue
			}
			spans, n := t.spans(sc.terms)
			from, to := t.window(spans[0][0])
			if m.Kind != protocol.MsgKindText {
				m = *protocol.LastMsgOf(m)
			}
			hits = append(hits, searchHit[protocol.SearchMessageHit]{score: sc.score(n), at: m.CreatedAt.UnixMilli(), key: m.ID,
				item: protocol.SearchMessageHit{Message: m, Highlight: t.mark(spans, from, to)}})
		}
	}
	items, next, total, e := searchPage(hits, sc, searchHash("messages", q))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	resp := protocol.SearchMessagesResponse{Items: items, NextCursor: next}
	resp.Total, resp.TotalCapped = searchTotal(total)
	reply(c, http.StatusOK, resp, nil)
}

// ---- 文件 ----

func (s *Server) searchHandleFiles(c *gin.Context) {
	uid := s.curUser(c).id
	fields := map[string]any{}
	sc := searchParse(c, fields)
	q := protocol.SearchFilesQuery{Q: sc.q, Scope: c.Query("scope"), ConvID: searchID(c, "conv_id", fields),
		SpaceID: searchID(c, "space_id", fields), SenderID: searchID(c, "sender_id", fields), From: sc.from, To: sc.to, Sort: sc.sort}
	switch q.Scope {
	case protocol.SearchFileScopeChat:
		if q.SpaceID != 0 {
			fields["space_id"] = "not_allowed"
		}
	case protocol.SearchFileScopeSpace:
		if q.ConvID != 0 {
			fields["conv_id"] = "not_allowed"
		}
		if q.SenderID != 0 {
			fields["sender_id"] = "not_allowed"
		}
	case "":
		fields["scope"] = "required"
	default:
		fields["scope"] = "invalid"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if q.ConvID != 0 {
		if cv := s.convs[q.ConvID]; cv == nil || cv.members[uid] == nil {
			reply(c, 0, nil, searchNotMember())
			return
		}
	}
	if q.SpaceID != 0 && !s.searchSpaceVisible(uid, q.SpaceID) {
		reply(c, 0, nil, notFoundMsg("空间不存在"))
		return
	}
	var hits []searchHit[protocol.SearchFileHit]
	if q.Scope == protocol.SearchFileScopeChat {
		hits = s.searchChatFiles(uid, q, sc)
	} else {
		hits = s.searchSpaceFiles(uid, q, sc)
	}
	items, next, total, e := searchPage(hits, sc, searchHash("files", q))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	resp := protocol.SearchFilesResponse{Items: items, NextCursor: next}
	resp.Total, resp.TotalCapped = searchTotal(total)
	reply(c, http.StatusOK, resp, nil)
}

// searchChatFiles 搜 uid 能看到的聊天文件：本人所在会话里、看得到的、没撤回的文件和图片消息里的文件。
// 公共示例文件（5200～5204）没有对应的消息，按文件记录里的会话、上传人和上传时间返回，不带 msg_id 和 seq。
func (s *Server) searchChatFiles(uid int64, q protocol.SearchFilesQuery, sc searchCommon) []searchHit[protocol.SearchFileHit] {
	var hits []searchHit[protocol.SearchFileHit]
	inMsg := map[int64]bool{}
	add := func(f *fileRec, key string, item protocol.SearchFileHit) {
		if (q.SenderID != 0 && (item.SenderKind != protocol.SenderUser || item.SenderID != q.SenderID)) || !sc.inRange(*item.SentAt) {
			return
		}
		name := searchNewText(f.info.Name)
		body := searchNewText(searchFileContent(f))
		if !searchAll(sc.terms, name, body) {
			return
		}
		nameSpans, n1 := name.spans(sc.terms)
		bodySpans, n2 := body.spans(sc.terms)
		item.File = protocol.FileRef{ID: f.info.ID, Name: f.info.Name, Size: f.info.Size, Mime: f.info.Mime}
		item.NameHighlight = name.mark(nameSpans, 0, len(name.raw))
		item.ContentHighlights = body.fragments(bodySpans, searchMaxFrags)
		hits = append(hits, searchHit[protocol.SearchFileHit]{score: sc.score(2*n1 + n2), at: item.SentAt.UnixMilli(), key: key, item: item})
	}
	for _, cv := range s.convs {
		if q.ConvID != 0 && cv.id != q.ConvID {
			continue
		}
		for _, m := range searchVisible(cv, uid) {
			if m.Recalled != nil || (m.Kind != protocol.MsgKindFile && m.Kind != protocol.MsgKindImage) {
				continue
			}
			var v struct {
				File protocol.FileRef `json:"file"`
			}
			_ = json.Unmarshal(m.Content, &v)
			f := s.files[v.File.ID]
			if f == nil || f.info.Purpose != protocol.FilePurposeChat {
				continue
			}
			inMsg[f.info.ID] = true
			at := m.CreatedAt
			add(f, fmt.Sprintf("m%s/%d", m.ID, f.info.ID), protocol.SearchFileHit{ConvID: cv.id, MsgID: m.ID, Seq: m.Seq,
				SenderKind: m.SenderKind, SenderID: m.SenderID, SentAt: &at})
		}
	}
	for _, f := range s.files {
		cv := s.convs[f.info.ConvID]
		if f.info.ID > searchSeedIDMax || inMsg[f.info.ID] || f.info.Purpose != protocol.FilePurposeChat || cv == nil ||
			cv.members[uid] == nil || (q.ConvID != 0 && cv.id != q.ConvID) {
			continue
		}
		at := f.info.CreatedAt
		add(f, fmt.Sprintf("f%d", f.info.ID), protocol.SearchFileHit{ConvID: cv.id, SenderKind: f.info.UploaderKind,
			SenderID: f.info.UploaderID, SentAt: &at})
	}
	return hits
}

// searchSpaceVisible：空间存在，且本人能读整个空间，或其中有文件夹共享给本人。调用方持有 mu。
func (s *Server) searchSpaceVisible(uid, spaceID int64) bool {
	if s.spaceCanRead(uid, spaceID) {
		return true
	}
	for _, e := range s.spaceSt().entries {
		if e.spaceID == spaceID && spaceSharedTo(e, uid) {
			return true
		}
	}
	return false
}

// searchSpaceFiles 搜 uid 能访问的文件库文件（权限按文件库模块的 spaceFileAccess）：只搜目录项的当前版本，
// 不含回收站里的；匹配文件名，纯文本文件还匹配内容。调用方持有 mu。
func (s *Server) searchSpaceFiles(uid int64, q protocol.SearchFilesQuery, sc searchCommon) []searchHit[protocol.SearchFileHit] {
	s.spaceAdopt()
	var hits []searchHit[protocol.SearchFileHit]
	for _, e := range s.spaceSt().entries {
		f := s.spaceCurFile(e)
		if e.kind != protocol.SpaceEntryFile || f == nil || (q.SpaceID != 0 && e.spaceID != q.SpaceID) ||
			s.spaceInTrash(e) || !s.spaceFileAccess(uid, f.info.ID) || !sc.inRange(e.updatedAt) {
			continue
		}
		name := searchNewText(e.name)
		body := searchNewText(searchFileContent(f))
		if !searchAll(sc.terms, name, body) {
			continue
		}
		nameSpans, n1 := name.spans(sc.terms)
		bodySpans, n2 := body.spans(sc.terms)
		var dirs []string
		for _, p := range s.spacePath(s.spaceSt().entries[e.parentID], nil) {
			dirs = append(dirs, p.Name)
		}
		at := e.updatedAt
		hits = append(hits, searchHit[protocol.SearchFileHit]{score: sc.score(2*n1 + n2), at: at.UnixMilli(), key: fmt.Sprintf("e%d", e.id),
			item: protocol.SearchFileHit{
				File:              protocol.FileRef{ID: f.info.ID, Name: e.name, Size: f.info.Size, Mime: f.info.Mime},
				NameHighlight:     name.mark(nameSpans, 0, len(name.raw)),
				ContentHighlights: body.fragments(bodySpans, searchMaxFrags),
				SpaceID:           e.spaceID, EntryID: e.id, Path: strings.Join(dirs, "/"), ModifiedBy: e.updatedBy, ModifiedAt: &at,
			}})
	}
	return hits
}

// searchFileContent 是文件正文：只取纯文本文件（text/*）的前 1 MB；Office、PDF 等不抽取。
func searchFileContent(f *fileRec) string {
	if !strings.HasPrefix(f.info.Mime, "text/") {
		return ""
	}
	return string(f.data[:min(len(f.data), searchContentMax)])
}

// ---- 公告 ----

func (s *Server) searchHandleNotices(c *gin.Context) {
	uid := s.curUser(c).id
	fields := map[string]any{}
	sc := searchParse(c, fields)
	q := protocol.SearchNoticesQuery{Q: sc.q, From: sc.from, To: sc.to, Sort: sc.sort}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	var hits []searchHit[protocol.SearchNoticeHit]
	for _, n := range noticeStore(s).notices {
		if n.recalledAt != nil || (n.publisher != uid && n.rcpts[uid] == nil) || !sc.inRange(n.publishedAt) {
			continue
		}
		title, body := searchNewText(n.title), searchNewText(n.plain)
		if !searchAll(sc.terms, title, body) {
			continue
		}
		titleSpans, n1 := title.spans(sc.terms)
		bodySpans, n2 := body.spans(sc.terms)
		hits = append(hits, searchHit[protocol.SearchNoticeHit]{score: sc.score(2*n1 + n2), at: n.publishedAt.UnixMilli(),
			key: fmt.Sprintf("%020d", n.id), item: protocol.SearchNoticeHit{
				NoticeID: n.id, Title: n.title, TitleHighlight: title.mark(titleSpans, 0, len(title.raw)),
				BodyHighlights: body.fragments(bodySpans, searchMaxFrags), PublisherID: n.publisher,
				PublishedAt: n.publishedAt, Important: n.important,
			}})
	}
	items, next, total, e := searchPage(hits, sc, searchHash("notices", q))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	resp := protocol.SearchNoticesResponse{Items: items, NextCursor: next}
	resp.Total, resp.TotalCapped = searchTotal(total)
	reply(c, http.StatusOK, resp, nil)
}
