package search

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"im/server/internal/es"
	"im/server/internal/protocol"
)

// 知识库问答的检索（docs/api/http/ai.md「知识库问答」）：在提问人能打开的空间里找最相关的几段，只按关键词（BM25）。

const (
	passagesMax = 8
	kbFilesMax  = 3 * passagesMax // 先取这么多个文件，复核权限以后还够
	snippetMax  = 120
)

// KBScope 是一次提问的检索范围。
type KBScope struct {
	Spaces []int64
	Entry  int64 // 只问这一个文件时有
}

// Passage 是一个片段。
type Passage struct {
	Entry, FileID, SpaceID int64
	File, Space            string // 文件名和空间名称
	Page                   int    // 从 1 开始，没有页码的为 0
	Text                   string
	Snippet                string // 给人看的摘录
	score                  float64
}

// KBScope 是 userID 现在能问的范围：spaceIDs 为空时是他能打开的全部空间，共享给他的文件夹不算；fileID 不为 0 时只问这个文件，共享给他的也可以。
func (s *Service) KBScope(ctx context.Context, userID int64, spaceIDs []int64, fileID int64) (KBScope, error) {
	if s.x == nil {
		return KBScope{}, fail(http.StatusServiceUnavailable, protocol.CodeUnavailable, "没有接上搜索服务，知识库不可用", nil)
	}
	if fileID != 0 {
		return s.kbFile(ctx, userID, fileID)
	}
	scope, err := s.spaces.SearchScope(ctx, userID, 0)
	if err != nil {
		return KBScope{}, err
	}
	if len(spaceIDs) == 0 {
		return KBScope{Spaces: scope.Spaces}, nil
	}
	out := KBScope{}
	for _, id := range spaceIDs {
		if !slices.Contains(scope.Spaces, id) {
			return KBScope{}, fail(http.StatusNotFound, protocol.CodeNotFound, "空间不存在或你没有权限", nil)
		}
		if !slices.Contains(out.Spaces, id) {
			out.Spaces = append(out.Spaces, id)
		}
	}
	return out, nil
}

func (s *Service) kbFile(ctx context.Context, userID, fileID int64) (KBScope, error) {
	missing := fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在或你没有权限", nil)
	e, err := s.q.KBFile(ctx, fileID)
	if errors.Is(err, sql.ErrNoRows) {
		return KBScope{}, missing
	} else if err != nil {
		return KBScope{}, err
	}
	found, err := s.spaces.SearchResults(ctx, userID, 0, []int64{e.ID})
	if err != nil {
		return KBScope{}, err
	}
	if _, ok := found[e.ID]; !ok {
		return KBScope{}, missing
	}
	if e.FileID.Int64 != fileID {
		return KBScope{}, fail(http.StatusConflict, protocol.CodeAIKBNotIndexed, "只能就文件的最新版本提问", map[string]any{"status": protocol.AIKBSkipped})
	}
	status := cmp.Or(e.Status.String, protocol.AIKBPending)
	if status == protocol.AIKBDone {
		return KBScope{Entry: e.ID}, nil
	}
	details := map[string]any{"status": status}
	if e.SkipReason.String != "" {
		details["skip_reason"] = e.SkipReason.String
	}
	return KBScope{}, fail(http.StatusConflict, protocol.CodeAIKBNotIndexed, map[string]string{protocol.AIKBPending: "这个文件还在进入知识库，请稍后再问",
		protocol.AIKBFailed: "这个文件没能进入知识库，请联系管理员", protocol.AIKBSkipped: "这类文件不进入知识库，无法提问"}[status], details)
}

// Passages 找和问题最相关的几段，按相关程度排；userID 现在看不到的、不是当前版本的不在里面。
func (s *Service) Passages(ctx context.Context, userID int64, scope KBScope, question string) ([]Passage, error) {
	if scope.Entry == 0 && len(scope.Spaces) == 0 {
		return nil, nil
	}
	list, err := s.x.passages(ctx, scope, question)
	if err != nil {
		s.log.WarnContext(ctx, "知识库检索没有成功", "err", err)
		return nil, fmt.Errorf("%w：%w", fail(http.StatusServiceUnavailable, protocol.CodeUnavailable, "文件检索暂时不可用，请稍后再试", nil), err)
	}
	list, err = s.StillVisible(ctx, userID, scope, list)
	return list[:min(len(list), passagesMax)], err
}

// StillVisible 按现在的权限和版本复核，去掉不能给 userID 看的；文件改了名的换成新名字。
func (s *Service) StillVisible(ctx context.Context, userID int64, scope KBScope, list []Passage) ([]Passage, error) {
	var ids, spaces []int64
	for _, p := range list {
		if !slices.Contains(ids, p.Entry) {
			ids = append(ids, p.Entry)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	found, err := s.spaces.SearchResults(ctx, userID, 0, ids)
	if err != nil {
		return nil, err
	}
	var out []Passage
	for _, p := range list {
		f, ok := found[p.Entry]
		if !ok || f.FileID.Int64 != p.FileID || scope.Entry == 0 && !slices.Contains(scope.Spaces, f.SpaceID) {
			continue
		}
		p.File, p.SpaceID = f.Name, f.SpaceID
		out, spaces = append(out, p), append(spaces, p.SpaceID)
	}
	names, err := s.spaces.Names(ctx, spaces)
	for i := range out {
		out[i].Space = names[out[i].SpaceID]
	}
	return out, err
}

// kbQuery 是发给 Elasticsearch 的查询：片段命中几个词都算，文件名命中的靠前一些。
func kbQuery(scope KBScope, question string) obj {
	filter := obj{"terms": obj{"space_id": scope.Spaces}}
	if scope.Entry != 0 {
		filter = obj{"term": obj{"entry_id": scope.Entry}}
	}
	return obj{
		"size": kbFilesMax, "timeout": fmt.Sprintf("%dms", queryTimeout.Milliseconds()), "_source": []string{"entry_id", "file_id"}, "track_total_hits": false,
		"query": obj{"bool": obj{
			"filter": filter,
			"must": obj{"nested": obj{"path": "chunks", "score_mode": "max", "query": obj{"match": obj{"chunks.text": question}}, "inner_hits": obj{
				"size": passagesMax, "highlight": obj{"pre_tags": []string{""}, "post_tags": []string{""},
					"fields": obj{"chunks.text": obj{"fragment_size": snippetLen, "number_of_fragments": 1}}}}}},
			"should": obj{"match": obj{"name": obj{"query": question, "boost": 0.5}}},
		}},
	}
}

func (x *Index) passages(ctx context.Context, scope KBScope, question string) ([]Passage, error) {
	var res struct {
		TimedOut bool `json:"timed_out"`
		Shards   struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
		Hits struct {
			Hits []struct {
				Score  float64 `json:"_score"`
				Source struct {
					Entry  int64 `json:"entry_id"`
					FileID int64 `json:"file_id"`
				} `json:"_source"`
				Inner struct {
					Chunks struct {
						Hits struct {
							Max  float64 `json:"max_score"`
							Hits []struct {
								Score     float64 `json:"_score"`
								Source    chunk   `json:"_source"`
								Highlight map[string][]string
							}
						}
					}
				} `json:"inner_hits"`
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	// ignore_unavailable：一个文件都还没有时没有索引，按没有结果处理
	err := x.es.Do(ctx, http.MethodPost, "/"+x.alias(kb)+"/_search?ignore_unavailable=true", kbQuery(scope, question), &res)
	if err != nil {
		return nil, err
	} else if res.TimedOut || res.Shards.Failed > 0 {
		return nil, fmt.Errorf("%w：没有查完", es.ErrUnavailable)
	}
	var out []Passage
	for _, f := range res.Hits.Hits {
		for _, c := range f.Inner.Chunks.Hits.Hits {
			p := Passage{Entry: f.Source.Entry, FileID: f.Source.FileID, Page: c.Source.Page, Text: c.Source.Text, score: c.Score + f.Score - f.Inner.Chunks.Hits.Max}
			p.Snippet = excerpt(c.Source.Text, c.Highlight["chunks.text"])
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b Passage) int { return cmp.Compare(b.score, a.score) })
	return out, nil
}

// excerpt 是片段的摘录：best 是 Elasticsearch 给出的最相关的一句，没有时从头取；没有到头、到尾的加省略号。
func excerpt(text string, best []string) string {
	s := text
	if len(best) > 0 && strings.Contains(text, strings.TrimSpace(best[0])) {
		s = cmp.Or(strings.TrimSpace(best[0]), text)
	}
	r := []rune(s)
	s = strings.TrimSpace(string(r[:WholeCut(r, snippetMax-4)]))
	before, after, _ := strings.Cut(text, s)
	if before != "" {
		s = "……" + s
	}
	if after != "" {
		s += "……"
	}
	return s
}
