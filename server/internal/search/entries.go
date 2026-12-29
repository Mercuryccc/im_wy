package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
	"im/server/internal/space"
	"im/server/internal/task"
)

// 文件库的文件（docs/api/http/search.md「GET /api/v1/search/files」，scope 为 space）：和聊天文件在同一类索引里，每个文件一份文档，
// 内容是当前版本的，版本按目录项的修订号（space_entries.rev）。进回收站时标记，彻底删除后删掉文档。

// KindEntry 是更新文件库文件索引的任务：目录项有变化之后，是目录时更新它下面的全部文件。
var KindEntry = task.Kind{Name: "search.index_entry", Queue: QueueIndex, Summary: func(p []byte) string {
	var j entryJob
	_ = json.Unmarshal(p, &j)
	if len(j.Entries) == 1 {
		return "目录项 " + strconv.FormatInt(j.Entries[0], 10)
	}
	return fmt.Sprintf("%d 个目录项", len(j.Entries))
}}

type entryJob struct {
	Entries []int64 `json:"entries"`
	After   int64   `json:"after,omitempty"` // 只有一个目录时：上一段做到这个文件
	Since   int64   `json:"since,omitempty"` // 重新排队的：最早那次的时间，见 task.Since
}

const entryBatch = 500 // 一个任务最多几个目录项

// EntriesChanged 在改文件库的事务里安排更新索引和知识库，接在 space.Config.OnChange 上。
func EntriesChanged(ctx context.Context, q *db.Queries, entries []int64) error {
	now := time.Now().UTC()
	for part := range slices.Chunk(entries, entryBatch) {
		if _, err := task.EnqueueTo(ctx, q, KindEntry, entryJob{Entries: part}, time.Now()); err != nil {
			return err
		}
		if _, err := task.EnqueueTo(ctx, q, KindKB, kbJob{Entries: part}, time.Now()); err != nil {
			return err
		}
		if err := q.QueueIndexJobs(ctx, db.QueueIndexJobsParams{Now: now, Now_2: now, Ids: part}); err != nil {
			return err
		}
	}
	return nil
}

// DirMoved 在移动目录的事务里安排更新索引，接在 space.Config.OnMoveDir 上。知识库里没有位置，已经进去的不用动；没有状态的、上次没进去的
// 要补：上级目录刚从回收站恢复，还没做到这里，或者有文件没写进去、等着重试时，移走以后就不在它下面了。
func DirMoved(ctx context.Context, q *db.Queries, dir int64) error {
	if _, err := task.EnqueueTo(ctx, q, KindEntry, entryJob{Entries: []int64{dir}}, time.Now()); err != nil {
		return err
	}
	_, err := task.EnqueueTo(ctx, q, KindKB, kbJob{Entries: []int64{dir}, Missing: true}, time.Now())
	return err
}

// entryPrefix 加目录项 ID 是文件库文件的文档 ID，不和聊天文件的（文件记录 ID）重复。
const entryPrefix = "space-"

func entryKey(id int64) string { return entryPrefix + strconv.FormatInt(id, 10) }

// loadEntries 加上目录项任务涉及的文件。
func (s *Indexer) loadEntries(ctx context.Context, b *batch) error {
	n := newNeed()
	for i, t := range b.tasks {
		if t.Kind != KindEntry.Name {
			continue
		}
		var j entryJob
		if b.errs[i] = t.Decode(&j); b.errs[i] != nil {
			continue
		}
		if len(j.Entries) == 0 {
			b.errs[i] = task.Permanent(errors.New("search: 没有目录项 ID"))
			continue
		}
		n.add(i, j.Entries, j.After)
	}
	return s.addEntries(ctx, b, n, s.quota, fileEntries(b, nil))
}

// fileEntries 写进文件搜索的索引；texts 为 nil 时不带正文。
func fileEntries(b *batch, texts *textCache) entryWriter {
	return entryWriter{kind: KindEntry, file: func(r db.EntriesToIndexRow, owners []int) (int64, error) {
		if d := entryDocument(r, texts); b.add(d, owners...) && d.load != nil {
			return r.TextSize.Int64, nil
		}
		return 0, nil
	}, gone: func(id int64) document { return document{family: files, id: entryKey(id), version: deleteVersion} }}
}

// entryVersion 是文件库文件的文档版本：修订号变了一定变大，同一修订号里有了正文加 1。
func entryVersion(rev int64, text bool) int64 {
	v := 2*rev + 1
	if text {
		v++
	}
	return v
}

// entryRev 是这个版本的文档写的是哪个修订号。
func entryRev(version int64) int64 { return (version - 1) / 2 }

// entryDocument 是一个文件库文件的索引文档；texts 为 nil 时不带正文。
func entryDocument(r db.EntriesToIndexRow, texts *textCache) document {
	full := r.TextID.Valid && texts != nil
	d := document{family: files, at: r.UpdatedAt, id: entryKey(r.ID), version: entryVersion(r.Rev, full), bare: r.TextID.Valid && !full, body: obj{
		"scope": protocol.SearchFileScopeSpace, "file_id": r.FileID.Int64, "space_id": r.SpaceID, "dirs": space.PathIDs(r.Path),
		"at": r.UpdatedAt.UnixMilli(), "recalled": r.TrashID.Valid, "name": clean(r.Name),
	}}
	if full {
		d.load = texts.field(r.TextID.String, r.TextDek.String, r.TextSize.Int64)
	}
	return d
}

func (s *Indexer) allEntries() func(context.Context) ([]document, bool, error) {
	var after int64
	return func(ctx context.Context) ([]document, bool, error) {
		rows, err := s.q.EntriesToReindex(ctx, db.EntriesToReindexParams{AfterID: after, Limit: filePage})
		if err != nil || len(rows) == 0 {
			return nil, false, err
		}
		after = rows[len(rows)-1].ID
		texts := &textCache{texts: s.texts}
		docs := make([]document, len(rows))
		for i, r := range rows {
			docs[i] = entryDocument(db.EntriesToIndexRow(r), texts)
		}
		return docs, true, nil
	}
}

// splitKeys 分开对账要补写的键：聊天文件是所在消息的 ID，文件库文件是文档 ID。
func splitKeys(keys [][]byte) (msgs [][]byte, entries []int64) {
	for _, k := range keys {
		if id, ok := strings.CutPrefix(string(k), entryPrefix); ok {
			n, _ := strconv.ParseInt(id, 10, 64) // 不是数字的查不到，按彻底删除处理
			entries = append(entries, n)
			continue
		}
		msgs = append(msgs, k)
	}
	return msgs, entries
}

// Spaces 判断本人能搜文件库的哪些地方，由 space.Service 实现。
type Spaces interface {
	SearchScope(ctx context.Context, userID, spaceID int64) (*space.Scope, error)
	SearchResults(ctx context.Context, userID, spaceID int64, ids []int64) (map[int64]space.Found, error)
	Names(ctx context.Context, ids []int64) (map[int64]string, error)
}

// SetSpaces 接上文件库；不设时搜不了文件库的文件。
func (s *Service) SetSpaces(sp Spaces) { s.spaces = sp }

// SpaceFiles 搜本人能看到的文件库文件：能访问的空间，和别人共享给本人的文件夹；spaceID 不为 0 时只搜这个空间。
func (s *Service) SpaceFiles(ctx context.Context, userID, spaceID int64, c condition) (*protocol.SearchFilesResponse, error) {
	resp := &protocol.SearchFilesResponse{Items: []protocol.SearchFileHit{}}
	if s.spaces == nil {
		return nil, fail(http.StatusServiceUnavailable, protocol.CodeUnavailable, "搜索服务暂不可用", nil)
	}
	scope, err := s.spaces.SearchScope(ctx, userID, spaceID)
	if err != nil || len(scope.Spaces)+len(scope.Folders) == 0 {
		return resp, err
	}
	r := request{condition: c, family: files, scope: []any{protocol.SearchFileScopeSpace, spaceID}, highlight: highlight("name", "text"),
		filter: []obj{{"term": obj{"scope": protocol.SearchFileScopeSpace}}, {"term": obj{"recalled": false}}, spaceFilter(scope)}}
	for _, w := range strings.Fields(c.q) {
		r.must = append(r.must, matchText(w, files.fields...))
	}
	suggest := []string{"time"}
	if spaceID == 0 {
		suggest = []string{"space_id", "time"}
	}
	p, err := s.query(ctx, r, suggest...)
	if err != nil {
		return nil, err
	}
	resp.NextCursor, resp.Total, resp.TotalCapped = p.next, p.total, p.more
	if len(p.hits) == 0 {
		return resp, nil
	}
	keys := make([][]byte, len(p.hits))
	for i, h := range p.hits {
		keys[i] = []byte(h.ID)
	}
	_, ids := splitKeys(keys)
	found, err := s.spaces.SearchResults(ctx, userID, spaceID, ids)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]space.Found, len(found))
	for id, f := range found {
		byKey[entryKey(id)] = f
	}
	for _, h := range p.hits {
		f, ok := byKey[h.ID]
		if !ok { // 索引还没跟上：刚删除、移走或取消了共享
			continue
		}
		at := f.UpdatedAt.UTC()
		item := protocol.SearchFileHit{File: protocol.FileRef{ID: f.FileID.Int64, Name: f.Name, Size: f.Size, Mime: file.MimeOf(f.Name)},
			NameHighlight: clean(f.Name), ContentHighlights: h.fragments("text", c.q), SpaceID: f.SpaceID, EntryID: f.ID, Path: f.Path,
			ModifiedBy: f.UpdatedBy, ModifiedAt: &at}
		if fs := h.fragments("name", c.q); len(fs) > 0 {
			item.NameHighlight = fs[0]
		}
		resp.Items = append(resp.Items, item)
	}
	return resp, nil
}

// spaceFilter 是文件库的权限过滤：在能访问的空间里，或在共享给本人的文件夹（含下级目录）里。
func spaceFilter(scope *space.Scope) obj {
	var should []obj
	if len(scope.Spaces) > 0 {
		should = append(should, obj{"terms": obj{"space_id": scope.Spaces}})
	}
	if len(scope.Folders) > 0 {
		should = append(should, obj{"terms": obj{"dirs": scope.Folders}})
	}
	return obj{"bool": obj{"should": should, "minimum_should_match": 1}}
}
