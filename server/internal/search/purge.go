package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 保留期清理（docs/api/http/monitor.md「保留期清理」）删掉的消息和聊天文件，从索引里也删掉。

// purgeDocs 是一次请求最多删多少份文档：删得多时分几次，一次请求不会拖太久。
const purgeDocs = 20000

// PurgeTimeout 是一次 Purge 最多用多久，保留期清理和对账都用它；到时间的下次再清，不让后面的定时任务一直等。
const PurgeTimeout = 30 * time.Minute

// Purge 删除 before 以前的消息和其中的聊天文件，返回删掉的文档数和直接删掉的索引个数。按时间范围删，
// 上一次没删完的、中断的重建留下的，这一次一起删。
func (x *Index) Purge(ctx context.Context, before time.Time) (docs, indices int64, err error) {
	l, err := x.layout(ctx, messages)
	if err != nil {
		return 0, 0, err
	}
	names := l.orphans
	for _, m := range []map[string]string{l.live, l.building} {
		for _, name := range m {
			names = append(names, name)
		}
	}
	for _, name := range names {
		period, _, _ := x.parseName(messages, name)
		month, err := time.Parse("2006.01", period)
		if err != nil || !month.Before(before) {
			continue
		}
		var n int64
		if month.AddDate(0, 1, 0).After(before) { // 只有一部分到期
			n, err = x.purge(ctx, name, messages, before, nil)
		} else if n, err = x.size(ctx, name); err == nil {
			if err = x.drop(ctx, []string{name}); err == nil {
				indices++
			}
		}
		if docs += n; err != nil {
			return docs, indices, fmt.Errorf("清理索引 %s：%w", name, err)
		}
	}
	n, err := x.purge(ctx, x.alias(files), files, before, obj{"term": obj{"scope": protocol.SearchFileScopeChat}})
	if docs += n; err != nil {
		return docs, indices, fmt.Errorf("清理文件索引：%w", err)
	}
	return docs, indices, nil
}

// size 是索引里的文档数。
func (x *Index) size(ctx context.Context, name string) (int64, error) {
	var res struct {
		Count int64 `json:"count"`
	}
	err := x.es.Do(ctx, http.MethodGet, "/"+name+"/_count", nil, &res)
	return res.Count, err
}

// purge 删除索引 name 里 to 以前、又符合 also 的文档。
func (x *Index) purge(ctx context.Context, name string, f *family, to time.Time, also obj) (total int64, err error) {
	filter := []obj{before(f, time.Time{}, to)}
	if also != nil {
		filter = append(filter, also)
	}
	for {
		var res struct {
			Deleted int64 `json:"deleted"`
		}
		err := x.es.Do(ctx, http.MethodPost, "/"+name+"/_delete_by_query?conflicts=proceed&refresh=true&ignore_unavailable=true",
			obj{"max_docs": purgeDocs, "query": obj{"bool": obj{"filter": filter}}}, &res)
		if total += res.Deleted; err != nil || res.Deleted < purgeDocs {
			return total, err
		}
	}
}

// KindFilesGone 是把删掉的聊天文件从索引里删掉的任务。
var KindFilesGone = task.Kind{Name: "search.forget_files", Queue: QueueIndex, Summary: func(p []byte) string {
	var j filesGoneJob
	_ = json.Unmarshal(p, &j)
	return fmt.Sprintf("删掉的文件 %d 个", len(j.IDs))
}}

type filesGoneJob struct {
	IDs []int64 `json:"ids"`
}

// filesGoneBatch 是一个任务最多带几个文件。
const filesGoneBatch = 1000

// FilesGone 在删聊天文件记录的事务里安排把它们从索引里删掉。Elasticsearch 停着时任务等它恢复，不会漏。
func FilesGone(ctx context.Context, q *db.Queries, ids []int64) error {
	for len(ids) > 0 {
		n := min(len(ids), filesGoneBatch)
		if _, err := task.EnqueueTo(ctx, q, KindFilesGone, filesGoneJob{IDs: ids[:n]}, time.Now()); err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}

// loadGone 加上要删掉的文件。
func loadGone(b *batch) {
	for i, t := range b.tasks {
		if t.Kind != KindFilesGone.Name {
			continue
		}
		var j filesGoneJob
		if b.errs[i] = t.Decode(&j); b.errs[i] != nil {
			continue
		}
		for _, id := range j.IDs {
			b.add(i, document{family: files, id: strconv.FormatInt(id, 10), version: deleteVersion})
		}
	}
}
