package search

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/org"
)

// 人员索引（docs/api/http/admin.md「GET /api/v1/admin/user-search」）：后台按姓名、全拼、首字母、工号、部门名找人。
// 人不多，部门改名、调整又会影响很多人，所以组织数据一变就整份重写，不逐人算。

const (
	peopleCheck   = 30 * time.Second // 隔多久看一次组织数据变了没有
	peopleRefresh = 24 * time.Hour   // 没变也重写一遍，补上丢掉的
)

// Directory 提供组织快照（org.Cache、org.Service 实现）。
type Directory interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

func personDocument(p org.Person, seq int64) document {
	return document{family: people, id: strconv.FormatInt(p.ID, 10), version: seq + 1, body: obj{
		"id": p.ID, "username": strings.ToLower(p.Username), "name": clean(p.Name), "pinyin": strings.ToLower(p.Pinyin),
		"initials": strings.ToLower(p.Initials), "depts": p.Depts, "dept_ids": p.DeptIDs}}
}

// allPeople 给重建用：全部人员作为一批。没有接上组织数据时是空的。
func (s *Indexer) allPeople() func(context.Context) ([]document, bool, error) {
	done := s.people == nil
	return func(ctx context.Context) ([]document, bool, error) {
		if done {
			return nil, false, nil
		}
		done = true
		docs, _, err := s.peopleDocuments(ctx)
		return docs, true, err
	}
}

func (s *Indexer) peopleDocuments(ctx context.Context) ([]document, int64, error) {
	snap, err := s.people.Snapshot(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("读组织数据：%w", err)
	}
	var docs []document
	for _, p := range snap.People() {
		docs = append(docs, personDocument(p, snap.State.Seq))
	}
	return docs, snap.State.Seq, nil
}

// RunPeople 让人员索引跟上组织数据，直到 ctx 结束。在 im-worker 里运行；多个进程同时运行也无害。
func (s *Indexer) RunPeople(ctx context.Context) {
	last, at, failing := int64(-1), time.Time{}, false
	tick := time.NewTicker(peopleCheck)
	defer tick.Stop()
	for {
		force := time.Since(at) > peopleRefresh
		seq, err := s.syncPeople(ctx, last, force)
		switch {
		case err == nil:
			if force || seq != last {
				at = time.Now()
			}
			last, failing = seq, false
		case ctx.Err() == nil && !failing: // 一直不行时只记一次
			failing = true
			s.log.WarnContext(ctx, "人员索引没更新，过一会儿再试", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// syncPeople 在组织数据的变更序号不是 last（或 force）时重写全部人员，返回写进去的序号。
func (s *Indexer) syncPeople(ctx context.Context, last int64, force bool) (int64, error) {
	snap, err := s.people.Snapshot(ctx)
	if err != nil || snap.State.Seq == last && !force {
		return last, err
	}
	docs, seq, err := s.peopleDocuments(ctx)
	if err != nil {
		return last, err
	}
	errs, err := s.x.write(ctx, docs)
	if err := errors.Join(append(errs, err)...); err != nil {
		return last, err
	}
	return seq, nil
}

var escapeWildcard = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`)

const peopleWords = 10 // 找人时最多看几个词，每个词要好几个查询条件

// People 按姓名、全拼、首字母、工号、部门名找人，返回用户 ID，按相关度排列；空格分开的词都要符合，不重复的前 10 个以后的不看。
// depts 不为 nil 时只找这些部门（含下级）里的人。索引可能稍晚于组织数据，调用方取资料时按 MySQL 里现在的为准。
func (x *Index) People(ctx context.Context, q string, depts []int64, limit int) ([]int64, error) {
	var must []obj
	var words []string
	for _, w := range strings.Fields(strings.ToLower(clean(q))) {
		if len(words) == peopleWords {
			break
		}
		if slices.Contains(words, w) {
			continue
		}
		words = append(words, w)
		should := []obj{
			{"match": obj{"name": obj{"query": w, "operator": "and", "boost": 3}}},
			{"match": obj{"name.ngram": obj{"query": w, "operator": "and"}}},
			{"match": obj{"depts": obj{"query": w, "operator": "and", "boost": 0.5}}},
			{"match": obj{"depts.ngram": obj{"query": w, "operator": "and", "boost": 0.2}}},
		}
		for _, f := range []string{"username", "pinyin", "initials"} { // 整个相同的最前，其次开头相同，再次包含
			should = append(should, obj{"term": obj{f: obj{"value": w, "boost": 10}}}, obj{"prefix": obj{f: obj{"value": w, "boost": 3}}},
				obj{"wildcard": obj{f: obj{"value": "*" + escapeWildcard.Replace(w) + "*"}}})
		}
		must = append(must, obj{"bool": obj{"should": should, "minimum_should_match": 1}})
	}
	if len(must) == 0 {
		return nil, nil
	}
	query := obj{"must": must}
	if depts != nil {
		query["filter"] = obj{"terms": obj{"dept_ids": depts}}
	}
	var res struct {
		Hits struct {
			Hits []struct {
				ID string `json:"_id"`
			} `json:"hits"`
		} `json:"hits"`
	}
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	err := x.es.Do(ctx, http.MethodPost, "/"+x.alias(people)+"/_search?ignore_unavailable=true", obj{"size": limit, "_source": false,
		"query": obj{"bool": query}, "sort": []obj{{"_score": "desc"}, {"id": "asc"}}}, &res)
	var ids []int64
	for _, h := range res.Hits.Hits {
		if id, err := strconv.ParseInt(h.ID, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, err
}
