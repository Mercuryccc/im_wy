package search

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/im"
)

// 对账要比的两边：MySQL 里应有的（want…）和索引里现在的（days、states）。

const statePage = 5000 // 一次从索引里取几份文档的版本

// tally 是一天里的数量：总数、撤回的（或在回收站里的）、有正文的（只有文件用）。
type tally struct{ total, recalled, text int64 }

// diff 是两边差几条。
func (a tally) diff(b tally) int64 {
	return max(abs(a.total-b.total), abs(a.recalled-b.recalled), abs(a.text-b.text))
}

func abs(n int64) int64 { return max(n, -n) }

// state 是一份文档应有的（或索引里现在的）版本。
type state struct {
	version int64
	at      time.Time
	key     []byte // 补写时按它读：消息和聊天文件是所在消息的 ID，公告、文件库的文件是文档 ID
}

func monthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// span 是月份 period 的起止时间，不超过 cutoff。
func span(period string, cutoff time.Time) (from, to time.Time) {
	if period == allPeriod {
		return time.Time{}, cutoff
	}
	from, _ = time.Parse("2006.01", period) // 来自索引名或 family.period，格式都对
	to = from.AddDate(0, 1, 0)
	if to.After(cutoff) {
		to = cutoff
	}
	return from, to
}

// wantDays 是 MySQL 里每天应有的数量。
func (s *Indexer) wantDays(ctx context.Context, f *family, from, to time.Time) (map[string]tally, error) {
	out := map[string]tally{}
	if f == files {
		rows, err := s.q.FileDays(ctx, to)
		for _, r := range rows {
			out[r.Day.Format(time.DateOnly)] = tally{r.Total, r.Recalled, r.WithText}
		}
		if err != nil {
			return out, err
		}
		entries, err := s.q.EntryDays(ctx, to)
		for _, r := range entries {
			day := r.Day.Format(time.DateOnly)
			c := out[day]
			out[day] = tally{c.total + r.Total, c.recalled + r.Trashed, c.text + r.WithText}
		}
		return out, err
	}
	if f == kb {
		rows, err := s.q.KBDays(ctx, to)
		for _, r := range rows {
			out[r.Day.Format(time.DateOnly)] = tally{total: r.Total}
		}
		return out, err
	}
	if f == notices {
		rows, err := s.q.NoticeDays(ctx, to)
		for _, r := range rows {
			out[r.Day.Format(time.DateOnly)] = tally{total: r.Total, recalled: r.Recalled}
		}
		return out, err
	}
	rows, err := s.q.MessageDays(ctx, db.MessageDaysParams{FromTime: from, ToTime: to})
	for _, r := range rows {
		out[r.Day.Format(time.DateOnly)] = tally{total: r.Total, recalled: r.Recalled}
	}
	return out, err
}

// wantStates 是 MySQL 里这段时间应有的文档和版本。
func (s *Indexer) wantStates(ctx context.Context, f *family, from, to time.Time) (map[string]state, error) {
	out := map[string]state{}
	if f == files {
		rows, err := s.q.FileStates(ctx, db.FileStatesParams{FromTime: from, ToTime: to})
		for _, r := range rows {
			out[strconv.FormatInt(r.ID, 10)] = state{fileVersion(r.RecalledAt.Valid, r.TextBlobID.Valid), r.CreatedAt, []byte(r.MsgID.String)}
		}
		if err != nil {
			return out, err
		}
		entries, err := s.q.EntryStates(ctx, db.EntryStatesParams{FromTime: from, ToTime: to})
		for _, r := range entries {
			out[entryKey(r.ID)] = state{entryVersion(r.Rev, r.TextBlobID.Valid), r.UpdatedAt, []byte(entryKey(r.ID))}
		}
		return out, err
	}
	if f == kb {
		rows, err := s.q.KBStates(ctx, db.KBStatesParams{FromTime: from, ToTime: to})
		for _, r := range rows {
			out[entryKey(r.ID)] = state{entryVersion(r.Rev, true), r.UpdatedAt, []byte(entryKey(r.ID))}
		}
		return out, err
	}
	if f == notices {
		rows, err := s.q.NoticeStates(ctx, db.NoticeStatesParams{FromTime: from, ToTime: to})
		for _, r := range rows {
			id := strconv.FormatInt(r.ID, 10)
			out[id] = state{messageVersion(r.RecalledAt.Valid), r.PublishedAt, []byte(id)}
		}
		return out, err
	}
	rows, err := s.q.MessageStates(ctx, db.MessageStatesParams{FromTime: from, ToTime: to})
	for _, r := range rows {
		out[im.MsgID(r.ID).String()] = state{messageVersion(r.RecalledAt.Valid), r.CreatedAt, r.ID}
	}
	return out, err
}

// days 是索引里 to 之前每天的数量。
func (x *Index) days(ctx context.Context, f *family, name string, to time.Time) (map[string]tally, error) {
	var res struct {
		Aggregations struct {
			Days struct {
				Buckets []struct {
					Day      string `json:"key_as_string"`
					Total    int64  `json:"doc_count"`
					Recalled struct {
						N int64 `json:"doc_count"`
					} `json:"recalled"`
					Text struct {
						N int64 `json:"doc_count"`
					} `json:"text"`
				} `json:"buckets"`
			} `json:"days"`
		} `json:"aggregations"`
	}
	aggs := obj{"recalled": obj{"filter": obj{"term": obj{"recalled": true}}}}
	if f == files {
		aggs["text"] = obj{"filter": obj{"exists": obj{"field": "text"}}}
	}
	err := x.es.Do(ctx, http.MethodPost, "/"+name+"/_search", obj{"size": 0, "query": before(f, time.Time{}, to), "aggs": obj{"days": obj{
		"date_histogram": obj{"field": f.timeField, "calendar_interval": "day", "format": "yyyy-MM-dd", "min_doc_count": 1}, "aggs": aggs}}}, &res)
	out := map[string]tally{}
	for _, b := range res.Aggregations.Days.Buckets {
		out[b.Day] = tally{b.Total, b.Recalled.N, b.Text.N}
	}
	return out, err
}

func before(f *family, from, to time.Time) obj {
	return obj{"bool": obj{"filter": obj{"range": obj{f.timeField: obj{"gte": max(from.UnixMilli(), 0), "lt": to.UnixMilli(), "format": "epoch_millis"}}}}}
}

// states 是索引里这段时间的文档和版本。
func (x *Index) states(ctx context.Context, f *family, name string, from, to time.Time) (map[string]state, error) {
	out := map[string]state{}
	var after []json.RawMessage
	for {
		var res struct {
			Hits struct {
				Hits []struct {
					ID      string            `json:"_id"`
					Version int64             `json:"_version"`
					Sort    []json.RawMessage `json:"sort"`
				} `json:"hits"`
			} `json:"hits"`
		}
		q := obj{"size": statePage, "_source": false, "version": true, "track_total_hits": false, "query": before(f, from, to),
			"sort": []obj{{f.timeField: "asc"}, {f.tieField: "asc"}}}
		if after != nil {
			q["search_after"] = after
		}
		if err := x.es.Do(ctx, http.MethodPost, "/"+name+"/_search", q, &res); err != nil {
			return nil, err
		}
		for _, h := range res.Hits.Hits {
			var ms int64
			if len(h.Sort) == 0 || json.Unmarshal(h.Sort[0], &ms) != nil {
				return nil, errors.New("search: 索引里的时间不对")
			}
			out[h.ID] = state{version: h.Version, at: time.UnixMilli(ms).UTC()}
			after = h.Sort
		}
		if len(res.Hits.Hits) < statePage {
			return out, nil
		}
	}
}
