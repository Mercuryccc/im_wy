package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
}

const entryBatch = 500 // 一个任务最多几个目录项

// EntriesChanged 在改文件库的事务里安排更新索引，接在 space.Config.OnChange 上。
func EntriesChanged(ctx context.Context, q *db.Queries, entries []int64) error {
	for part := range slices.Chunk(entries, entryBatch) {
		if _, err := task.EnqueueTo(ctx, q, KindEntry, entryJob{Entries: part}, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// entryPrefix 加目录项 ID 是文件库文件的文档 ID，不和聊天文件的（文件记录 ID）重复。
const entryPrefix = "space-"

func entryKey(id int64) string { return entryPrefix + strconv.FormatInt(id, 10) }

// loadEntries 加上目录项任务涉及的文件。
func (s *Indexer) loadEntries(ctx context.Context, b *batch) error {
	texts := &textCache{texts: s.texts}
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
		if err := s.addEntries(ctx, b, i, j.Entries, texts); err != nil {
			return err
		}
	}
	return nil
}

// addEntries 把这些目录项里的文件加给第 i 个任务；已经彻底删除的加一条删除。
func (s *Indexer) addEntries(ctx context.Context, b *batch, i int, ids []int64, texts *textCache) error {
	rows, err := s.q.EntriesToIndex(ctx, ids)
	if err != nil {
		return fmt.Errorf("读要建索引的目录项：%w", err)
	}
	found := map[int64]bool{}
	for _, r := range rows {
		found[r.ID] = true
		if !r.IsDir {
			b.add(i, entryDocument(r, texts))
			continue
		}
		under := space.ChildPath(r.Path, r.ID) + "%"
		if err := pages(func(after int64) ([]db.EntriesToIndexRow, error) {
			got, err := s.q.EntriesUnder(ctx, db.EntriesUnderParams{SpaceID: r.SpaceID, Under: under, AfterID: after, Limit: filePage})
			return entryRows(got), err
		}, func(f db.EntriesToIndexRow) { b.add(i, entryDocument(f, texts)) }); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if !found[id] {
			b.add(i, document{family: files, id: entryKey(id), version: deleteVersion})
		}
	}
	return nil
}

// entriesOfBlob 把当前版本是 blob 的文件加给第 i 个任务。
func (s *Indexer) entriesOfBlob(ctx context.Context, b *batch, i int, blob []byte, texts *textCache) error {
	return pages(func(after int64) ([]db.EntriesToIndexRow, error) {
		got, err := s.q.EntriesByBlob(ctx, db.EntriesByBlobParams{BlobID: blob, AfterID: after, Limit: filePage})
		return entryRows(got), err
	}, func(f db.EntriesToIndexRow) { b.add(i, entryDocument(f, texts)) })
}

// pages 按 ID 一页一页取完，逐条交给 each。
func pages(next func(after int64) ([]db.EntriesToIndexRow, error), each func(db.EntriesToIndexRow)) error {
	for after := int64(0); ; {
		rows, err := next(after)
		if err != nil {
			return fmt.Errorf("读要建索引的目录项：%w", err)
		}
		for _, r := range rows {
			each(r)
			after = r.ID
		}
		if len(rows) < filePage {
			return nil
		}
	}
}

// entryRows 统一几条查询的结果类型，它们的列相同。
func entryRows[T db.EntriesUnderRow | db.EntriesByBlobRow | db.EntriesToReindexRow](rows []T) []db.EntriesToIndexRow {
	out := make([]db.EntriesToIndexRow, len(rows))
	for i, r := range rows {
		out[i] = db.EntriesToIndexRow(r)
	}
	return out
}

// entryVersion 是文件库文件的文档版本：修订号变了一定变大，同一修订号里有了正文加 1。
func entryVersion(rev int64, text bool) int64 {
	v := 2*rev + 1
	if text {
		v++
	}
	return v
}

func entryDocument(r db.EntriesToIndexRow, texts *textCache) document {
	d := document{family: files, at: r.UpdatedAt, id: entryKey(r.ID), version: entryVersion(r.Rev, r.TextID.Valid), body: obj{
		"scope": protocol.SearchFileScopeSpace, "file_id": r.FileID.Int64, "space_id": r.SpaceID, "dirs": space.PathIDs(r.Path),
		"at": r.UpdatedAt.UnixMilli(), "recalled": r.TrashID.Valid, "name": clean(r.Name),
	}}
	if r.TextID.Valid {
		d.text = func() (string, error) {
			return texts.get(file.BlobID([]byte(r.TextID.String)), []byte(r.TextDek.String), r.TextSize.Int64)
		}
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
