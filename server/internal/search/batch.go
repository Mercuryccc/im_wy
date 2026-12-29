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

// split 把额度平分给 n 份工作，前面没用完的留给后面。每一份至少能做一个文件，所以都在往前走，大的挡不住小的。
func (q quota) split(n int, do func(i int, left *quota) error) error {
	for i := range n {
		share := quota{max(1, q.files/(n-i)), max(1, q.bytes/int64(n-i))}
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
}

// rest 是没做完、要重新排队的一段，属于 owners 这些任务。
type rest struct {
	kind    task.Kind
	payload any
	owners  []int
}

func (d document) key() string { return d.family.name + " " + d.id }

// add 加一份文档。已经有了的只记下任务，版本更大时换成新的。
func (b *batch) add(d document, owners ...int) {
	i, ok := b.at[d.key()]
	if !ok {
		if b.at == nil {
			b.at = map[string]int{}
		}
		b.at[d.key()] = len(b.docs)
		b.docs, b.owner = append(b.docs, d), append(b.owner, owners)
		return
	}
	if d.version > b.docs[i].version {
		b.docs[i] = d
	}
	b.owner[i] = merge(b.owner[i], owners)
}

func merge(a, b []int) []int {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

func (b *batch) later(kind task.Kind, payload any, owners []int) {
	if b.cut == nil {
		b.cut = map[int]bool{}
	}
	for _, o := range owners {
		b.cut[o] = true
	}
	b.rest = append(b.rest, rest{kind, payload, owners})
}

// settle 把写每份文档的结果记给它的任务。只做了一段的任务不因为里面的文件重来（那样剩下的又要排一遍），写不进去的文件自己排一个任务重试。
func (b *batch) settle(errs []error) {
	again := map[*family]*rest{}
	ids := map[*family][]int64{}
	for i, err := range errs {
		if err == nil {
			continue
		}
		key, entry := strings.CutPrefix(b.docs[i].id, entryPrefix)
		var handed []int
		for _, o := range b.owner[i] {
			if entry && b.cut[o] {
				handed = append(handed, o)
				continue
			}
			b.errs[o] = errors.Join(b.errs[o], err)
		}
		if len(handed) == 0 {
			continue
		}
		f := b.docs[i].family
		if again[f] == nil {
			again[f] = &rest{}
		}
		again[f].owners = merge(again[f].owners, handed)
		id, _ := strconv.ParseInt(key, 10, 64)
		ids[f] = append(ids[f], id)
	}
	for f, r := range again {
		kind := KindEntry
		if f == kb {
			kind = KindKB
		}
		for part := range slices.Chunk(ids[f], entryBatch) {
			b.later(kind, entryJob{Entries: part}, r.owners)
		}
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
	for _, r := range b.rest { // 写好这一段以后才排，不然每重试一次就多排一个
		if !slices.ContainsFunc(r.owners, func(o int) bool { return b.errs[o] == nil }) {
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
	file func(r db.EntriesToIndexRow, owners []int) error
	gone func(id int64) document // 已经彻底删除的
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
				left.take(r.TextSize.Int64)
				if err := w.file(r, n.owners[r.ID]); err != nil {
					return err
				}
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
	return q.split(len(dirs), func(i int, left *quota) error {
		dir := dirs[i]
		owners, under := n.owners[dir.ID], space.ChildPath(dir.Path, dir.ID)+"%"
		after, done, err := pages(n.after[dir.ID], left, func(after int64) ([]db.EntriesUnderRow, error) {
			return s.q.EntriesUnder(ctx, db.EntriesUnderParams{SpaceID: dir.SpaceID, Under: under, AfterID: after, Limit: filePage})
		}, func(r db.EntriesUnderRow) (int64, int64, error) {
			return r.ID, r.TextSize.Int64, w.file(db.EntriesToIndexRow(r), owners)
		})
		if err == nil && !done {
			b.later(w.kind, entryJob{Entries: []int64{dir.ID}, After: after}, owners)
		}
		return err
	})
}

// entriesOfBlob 加上文件库里当前版本是 blob 的文件，从 after 之后做起。
func (s *Indexer) entriesOfBlob(ctx context.Context, blob []byte, after int64, left *quota, w entryWriter, owner int) (last int64, done bool, err error) {
	return pages(after, left, func(after int64) ([]db.EntriesByBlobRow, error) {
		return s.q.EntriesByBlob(ctx, db.EntriesByBlobParams{BlobID: blob, AfterID: after, Limit: filePage})
	}, func(r db.EntriesByBlobRow) (int64, int64, error) {
		return r.ID, r.TextSize.Int64, w.file(db.EntriesToIndexRow(r), []int{owner})
	})
}
