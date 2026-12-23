package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/notice"
	"im/server/internal/task"
)

// 公告索引（docs/api/http/search.md「GET /api/v1/search/notices」）：发布时建，撤回后标记。接收人发布后不变，和发布人一起存在
// readers 里，查询时按它过滤。

// KindNotice 是建公告索引的任务：公告发布或撤回之后。
var KindNotice = task.Kind{Name: "search.index_notice", Queue: QueueIndex, Summary: func(p []byte) string {
	var j noticeJob
	_ = json.Unmarshal(p, &j)
	return "公告 " + strconv.FormatInt(j.Notice, 10)
}}

type noticeJob struct {
	Notice int64 `json:"notice"`
}

const noticePage = 50 // 重建时一批几条公告，每条都带着全部接收人

// NoticeChanged 在发布、撤回公告的事务里安排建索引，接在 notice.Config.OnChange 上。
func NoticeChanged(ctx context.Context, q *db.Queries, id int64) error {
	_, err := task.EnqueueTo(ctx, q, KindNotice, noticeJob{Notice: id}, time.Now())
	return err
}

// noticeTasks 解出这批里的公告任务：公告 ID（十进制）→ 第几个任务，和不重复的 ID。
func noticeTasks(b *batch) (want map[string][]int, ids []int64) {
	want = map[string][]int{}
	for i, t := range b.tasks {
		if t.Kind != KindNotice.Name {
			continue
		}
		var j noticeJob
		if b.errs[i] = t.Decode(&j); b.errs[i] != nil {
			continue
		}
		if j.Notice <= 0 {
			b.errs[i] = task.Permanent(errors.New("search: 公告 ID 不对"))
			continue
		}
		key := strconv.FormatInt(j.Notice, 10)
		if want[key] == nil {
			ids = append(ids, j.Notice)
		}
		want[key] = append(want[key], i)
	}
	return want, ids
}

func (s *Indexer) loadNotices(ctx context.Context, b *batch, want map[string][]int, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.q.NoticesToIndex(ctx, ids)
	if err != nil {
		return fmt.Errorf("读要建索引的公告：%w", err)
	}
	for _, r := range rows {
		d, err := s.noticeDocument(ctx, r)
		if err != nil {
			return err
		}
		for _, i := range want[d.id] {
			b.add(i, d)
		}
	}
	return nil
}

// noticeDocument 是一条公告的索引文档；版本同消息，1 是没撤回的，2 是撤回后的。
func (s *Indexer) noticeDocument(ctx context.Context, r db.NoticesToIndexRow) (document, error) {
	readers, err := s.q.NoticeRecipientIDs(ctx, r.ID)
	if err != nil {
		return document{}, fmt.Errorf("读公告的接收人：%w", err)
	}
	return document{family: notices, at: r.PublishedAt, id: strconv.FormatInt(r.ID, 10), version: messageVersion(r.RecalledAt.Valid), body: obj{
		"notice_id": r.ID, "at": r.PublishedAt.UnixMilli(), "recalled": r.RecalledAt.Valid, "readers": append(readers, r.PublisherID),
		"title": clean(r.Title), "text": clean(notice.Text(r.Body)),
	}}, nil
}

func (s *Indexer) allNotices() func(context.Context) ([]document, bool, error) {
	var after int64
	return func(ctx context.Context) ([]document, bool, error) {
		rows, err := s.q.NoticesToReindex(ctx, db.NoticesToReindexParams{AfterID: after, Limit: noticePage})
		if err != nil || len(rows) == 0 {
			return nil, false, err
		}
		after = rows[len(rows)-1].ID
		docs := make([]document, len(rows))
		for i, r := range rows {
			if docs[i], err = s.noticeDocument(ctx, db.NoticesToIndexRow(r)); err != nil {
				return nil, false, err
			}
		}
		return docs, true, nil
	}
}
