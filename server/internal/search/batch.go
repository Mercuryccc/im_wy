package search

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/space"
	"im/server/internal/task"
)

// 一批任务展开成要写的文档：同一份只写一次；目录很大、同一内容存了很多份时只做一段，剩下的重新排到队尾。
// 这样一批总能在时限里写完，后面的任务不用一直等，重做时也不用从头来。

// quota 是还能更新多少个文件、多少字节正文。
type quota struct {
	files int
	bytes int64
}

var (
	// batchQuota 按整批算，不按任务：一批最多 200 个任务，每个都给这么多就又太多了。
	batchQuota = quota{files: 2000, bytes: 32 << 20}
	noQuota    = quota{files: math.MaxInt, bytes: math.MaxInt64}
)

func (q *quota) used() bool { return q.files <= 0 || q.bytes <= 0 }

func (q *quota) take(size int64) { q.files, q.bytes = q.files-1, q.bytes-size }

// split 把额度平分给 n 份工作，前面没用完的留给后面，大的挡不住小的。每一份至少能做 least 个文件；是 0 时，用完以后的分不到。
func (q quota) split(n, least int, do func(i int, left *quota) error) error {
	for i := range n {
		share := quota{least, int64(least)}
		if !q.used() {
			share = quota{(q.files-1)/(n-i) + 1, (q.bytes-1)/int64(n-i) + 1}
		}
		left := share
		if err := do(i, &left); err != nil {
			return err
		}
		q.files, q.bytes = q.files-share.files+left.files, q.bytes-share.bytes+left.bytes
	}
	return nil
}

// pages 从 after 之后按 ID 一页一页取，逐条交给 each（返回它的 ID 和正文大小），到取完或额度用完；返回做到哪一条、做完了没有。
func pages[T any](after int64, left *quota, next func(after int64) ([]T, error), each func(T) (id, size int64, err error)) (last int64, done bool, err error) {
	for {
		rows, err := next(after)
		if err != nil {
			return after, false, fmt.Errorf("读要建索引的文件：%w", err)
		}
		for _, r := range rows {
			if left.used() {
				return after, false, nil
			}
			id, size, err := each(r)
			if err != nil {
				return after, false, err
			}
			left.take(size)
			after = id
		}
		if len(rows) < filePage {
			return after, true, nil
		}
	}
}

// batch 是一批任务和它们要写的文档；owner[i] 是 docs[i] 属于哪几个任务。
type batch struct {
	tasks []*task.Task
	errs  []error
	docs  []document
	owner [][]int
	at    map[string]int // 文档在 docs 里的位置
	rest  []rest
	cut   map[int]bool // 只做了一段的任务
	many  map[int]bool // 点名了几个文件、各补各的正文的任务
	texts bool         // 是正文队列的
}

// rest 是没做完、要重新排队的一段，属于 owners 这些任务。
type rest struct {
	kind    task.Kind
	payload any
	owners  []int
	always  bool // 任务失败、还会再来，也照样排
}

func (d document) key() string { return d.family.name + " " + d.id }

// add 加一份文档，返回是不是新加的。已经有了的只记下任务，版本更大时换成新的。
func (b *batch) add(d document, owners ...int) bool {
	i, ok := b.at[d.key()]
	if !ok {
		if b.at == nil {
			b.at = map[string]int{}
		}
		b.at[d.key()] = len(b.docs)
		b.docs, b.owner = append(b.docs, d), append(b.owner, owners)
		return true
	}
	if d.version > b.docs[i].version {
		b.docs[i] = d
	}
	b.owner[i] = merge(b.owner[i], owners)
	return false
}

func merge(a, b []int) []int {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// later 把没做完的一段排成新任务，带上 owners 里最早那次的时间。
func (b *batch) later(kind task.Kind, payload any, owners []int) {
	if b.cut == nil {
		b.cut = map[int]bool{}
	}
	var since int64
	for _, o := range owners {
		b.cut[o] = true
		if at := b.tasks[o].Since.UnixMilli(); since == 0 || at < since {
			since = at
		}
	}
	switch j := payload.(type) {
	case fileJob:
		j.Since = since
		payload = j
	case entryJob:
		j.Since = since
		payload = j
	case kbJob:
		j.Since = since
		payload = j
	}
	b.rest = append(b.rest, rest{kind: kind, payload: payload, owners: owners})
}

// settle 把写每份文档的结果记给它的任务。只做了一段的任务不因为里面的文件重来（那样剩下的又要排一遍），写不进去的文件自己排一个任务重试；
// 补正文的任务点名了几个不相干的文件，也只重试写不进去的，全都写不进去才算它失败。
func (b *batch) settle(errs []error) {
	fine := map[int]bool{}
	for i, err := range errs {
		if err == nil {
			for _, o := range b.owner[i] {
				fine[o] = true
			}
		}
	}
	var again [2]names // 文件搜索的、知识库的
	var owners [2][]int
	for i, err := range errs {
		if err == nil {
			continue
		}
		var handed []int
		for _, o := range b.owner[i] {
			if b.cut[o] || b.many[o] && fine[o] {
				handed = append(handed, o)
				continue
			}
			b.errs[o] = errors.Join(b.errs[o], err)
		}
		if len(handed) == 0 {
			continue
		}
		k := 0
		if b.docs[i].family == kb {
			k = 1
		}
		again[k].add(b.docs[i])
		owners[k] = merge(owners[k], handed)
	}
	if b.texts {
		b.fill(again[0], owners[0])
		return
	}
	for k, kind := range []task.Kind{KindEntry, KindKB} { // 分段的都是文件库的目录
		for part := range slices.Chunk(again[k].entries, entryBatch) {
			b.later(kind, entryJob{Entries: part}, owners[k])
		}
	}
}

// names 是文件索引里的一些文档：聊天的文件记录 ID，和文件库的目录项 ID、它们的修订号。
type names struct{ files, entries, revs []int64 }

func (n *names) add(d document) {
	key, entry := strings.CutPrefix(d.id, entryPrefix)
	id, _ := strconv.ParseInt(key, 10, 64)
	if entry {
		n.entries, n.revs = append(n.entries, id), append(n.revs, entryRev(d.version))
		return
	}
	n.files = append(n.files, id)
}

// fill 排好补这些文件正文的任务。
func (b *batch) fill(n names, owners []int) {
	for part := range slices.Chunk(n.files, entryBatch) {
		b.later(KindFile, fileJob{Files: part}, owners)
	}
	for i := 0; i < len(n.entries); i += entryBatch {
		end := min(i+entryBatch, len(n.entries))
		b.later(KindFile, fileJob{Entries: n.entries[i:end], Revs: n.revs[i:end]}, owners)
	}
}

// fillBare 给写好了、但这次没带正文的文件排补正文的任务。同一个任务里别的文件没写进去也照排：它要是一直写不进去，不能连累这些。
func (b *batch) fillBare(errs []error) {
	var n names
	var owners []int
	for i, d := range b.docs {
		if d.bare && errs[i] == nil {
			n.add(d)
			owners = append(owners, b.owner[i]...)
		}
	}
	from := len(b.rest)
	b.fill(n, merge(owners, nil))
	for i := range b.rest[from:] {
		b.rest[from+i].always = true
	}
}

// finish 写好一批文档，给没做完的排好后续任务，返回各任务的结果。
func (s *Indexer) finish(ctx context.Context, b *batch) ([]error, error) {
	if len(b.docs) == 0 {
		return b.errs, nil
	}
	errs, err := s.x.write(ctx, b.docs)
	if err := errors.Join(append(errs, err)...); errors.Is(err, es.ErrUnavailable) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) { // 是这一批太多、太慢，还是它一直不回应
			if _, err := within(context.WithoutCancel(ctx), s.probeMax, s.probe); err == nil {
				return nil, fmt.Errorf("%d 份文档没有在时限内写完：%w", len(b.docs), context.DeadlineExceeded)
			}
		}
		return nil, task.Hold(err) // Elasticsearch 停了或太忙：整批等它恢复，不进死信
	}
	if err != nil {
		return nil, err
	}
	b.settle(errs)
	b.fillBare(errs)
	for _, r := range b.rest { // 写好这一段以后才排，不然每重试一次就多排一个
		if !r.always && !slices.ContainsFunc(r.owners, func(o int) bool { return b.errs[o] == nil }) {
			continue // 任务还会再来
		}
		if _, err := task.EnqueueTo(ctx, s.q, r.kind, r.payload, time.Now()); err != nil {
			for _, o := range r.owners {
				b.errs[o] = errors.Join(b.errs[o], err)
			}
		}
	}
	return b.errs, nil
}

// need 是一批任务要更新的目录项，几个任务指向同一个时只展开一次。
type need struct {
	ids    []int64
	after  map[int64]int64 // 目录从哪个文件之后接着做，取最靠前的
	alone  map[int64]bool  // 有任务只带这一个
	owners map[int64][]int
}

func newNeed() *need {
	return &need{after: map[int64]int64{}, alone: map[int64]bool{}, owners: map[int64][]int{}}
}

func (n *need) add(i int, ids []int64, after int64) {
	for _, id := range ids {
		if n.owners[id] == nil {
			n.ids, n.after[id] = append(n.ids, id), after
		}
		n.after[id] = min(n.after[id], after)
		n.alone[id] = n.alone[id] || len(ids) == 1
		n.owners[id] = append(n.owners[id], i)
	}
}

// entryWriter 说明文件库的文件在一类索引里怎么写。
type entryWriter struct {
	kind task.Kind
	file func(r db.EntriesToIndexRow, owners []int) (size int64, err error) // size 是要写多少字节正文
	gone func(id int64) document                                            // 已经彻底删除的

	missing bool // 目录里只做还没有知识库状态的、上次没进去的文件
}

// under 取目录下各级的文件，w.missing 时只要还没有知识库状态的、上次没进去的。
func (s *Indexer) under(ctx context.Context, p db.EntriesUnderParams, w entryWriter) ([]db.EntriesUnderRow, error) {
	if !w.missing {
		return s.q.EntriesUnder(ctx, p)
	}
	rows, err := s.q.EntriesUnindexed(ctx, db.EntriesUnindexedParams(p))
	out := make([]db.EntriesUnderRow, len(rows))
	for i, r := range rows {
		out[i] = db.EntriesUnderRow(r)
	}
	return out, err
}

// addEntries 加上这些目录项里的文件，含目录下各级的。直接点名的文件和目录各有一份额度；只带一个文件的任务总是当批做完。
func (s *Indexer) addEntries(ctx context.Context, b *batch, n *need, q quota, w entryWriter) error {
	var dirs []db.EntriesToIndexRow
	var wait []int64
	left := q
	for ids := range slices.Chunk(n.ids, entryBatch) {
		rows, err := s.q.EntriesToIndex(ctx, ids)
		if err != nil {
			return fmt.Errorf("读要建索引的目录项：%w", err)
		}
		found := map[int64]bool{}
		for _, r := range rows {
			found[r.ID] = true
			switch {
			case r.IsDir:
				dirs = append(dirs, r)
			case left.used() && !n.alone[r.ID]:
				wait = append(wait, r.ID)
			default:
				size, err := w.file(r, n.owners[r.ID])
				if err != nil {
					return err
				}
				left.take(size)
			}
		}
		for _, id := range ids {
			if !found[id] {
				b.add(w.gone(id), n.owners[id]...)
			}
		}
	}
	for ids := range slices.Chunk(wait, entryBatch) {
		var owners []int
		for _, id := range ids {
			owners = merge(owners, n.owners[id])
		}
		b.later(w.kind, entryJob{Entries: ids}, owners)
	}
	return q.split(len(dirs), 1, func(i int, left *quota) error {
		dir := dirs[i]
		owners, under := n.owners[dir.ID], space.ChildPath(dir.Path, dir.ID)+"%"
		after, done, err := pages(n.after[dir.ID], left, func(after int64) ([]db.EntriesUnderRow, error) {
			return s.under(ctx, db.EntriesUnderParams{SpaceID: dir.SpaceID, Under: under, AfterID: after, Limit: filePage}, w)
		}, func(r db.EntriesUnderRow) (int64, int64, error) {
			if r.TrashID.Valid && r.TrashID != dir.TrashID {
				return r.ID, 0, nil // 单独删除的，这个目录怎么变都和它无关；它自己删除、恢复时另有任务
			}
			size, err := w.file(db.EntriesToIndexRow(r), owners)
			return r.ID, size, err
		})
		if err == nil && !done {
			var next any = entryJob{Entries: []int64{dir.ID}, After: after}
			if w.missing {
				next = kbJob{Entries: []int64{dir.ID}, After: after, Missing: true}
			}
			b.later(w.kind, next, owners)
		}
		return err
	})
}

// entriesOfBlob 加上文件库里当前版本是 blob 的文件，从 after 之后做起。
func (s *Indexer) entriesOfBlob(ctx context.Context, blob []byte, after int64, left *quota, w entryWriter, owner int) (last int64, done bool, err error) {
	return pages(after, left, func(after int64) ([]db.EntriesByBlobRow, error) {
		return s.q.EntriesByBlob(ctx, db.EntriesByBlobParams{BlobID: blob, AfterID: after, Limit: filePage})
	}, func(r db.EntriesByBlobRow) (int64, int64, error) {
		size, err := w.file(db.EntriesToIndexRow(r), []int{owner})
		return r.ID, size, err
	})
}
