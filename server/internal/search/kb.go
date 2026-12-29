package search

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/file"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// AI 知识库的索引（docs/api/http/ai.md「知识库索引」）：文件库里有正文的文件各一份文档，里面是切好的片段（nested），所以一个文件的
// 片段总是一起换掉、一起删除。每个文件进没进知识库、为什么没进，记在 ai_index_jobs。

// QueueKB 是建知识库索引队列的短名。
const QueueKB = "ai.kb_index"

// KindKB 是更新知识库的任务：文件库的目录项有变化，或正文抽取有了结果。
var KindKB = task.Kind{Name: "ai.kb_index", Queue: QueueKB, Summary: func(p []byte) string {
	var j kbJob
	_ = json.Unmarshal(p, &j)
	switch {
	case j.Blob != "":
		return "blob " + j.Blob
	case len(j.Entries) == 1:
		return "目录项 " + strconv.FormatInt(j.Entries[0], 10)
	}
	return fmt.Sprintf("%d 个目录项", len(j.Entries))
}}

type kbJob struct {
	Entries []int64 `json:"entries,omitempty"`
	Blob    string  `json:"blob,omitempty"`    // 或者当前版本是这个 blob 的文件，32 位十六进制
	After   int64   `json:"after,omitempty"`   // 上一段做到这个文件
	Missing bool    `json:"missing,omitempty"` // 目录里只补还没有状态的、上次没进去的文件
	Since   int64   `json:"since,omitempty"`   // 重新排队的：最早那次的时间，见 task.Since
}

var kb = &family{name: "im-kb", timeField: "at", tieField: "entry_id", mappings: properties(obj{
	"entry_id": long, "file_id": long, "space_id": long, "at": date, "name": kbText,
	"chunks": obj{"type": "nested", "dynamic": "strict", "properties": obj{"page": long, "text": kbText}},
})}

// kbText 是知识库的文字：提问是一句话，按词匹配任意几个，再按相关程度排；只有“什么”“怎么”这类词的不算匹配。
var kbText = obj{"type": "text", "analyzer": "kb"}

var kbStop = strings.Fields(`的 了 是 在 有 和 与 或 及 把 被 对 从 到 为 吗 呢 吧 啊 呀 么 我 你 您 他 她 它 我们 你们 他们 这 那 这个 那个 哪 哪个 哪些 哪里 哪儿
	谁 几 多少 多久 什么 什么时候 怎么 怎么办 怎么样 怎样 如何 为什么 为何 是否 是不是 有没有 能不能 可不可以 可以 能 能否 要 需要 应该 应当 会 就 都 也 还 请 请问 告诉 一下`)

// chunk 是一个片段。
type chunk struct {
	Page int    `json:"page,omitempty"` // 从 1 开始；没有页码的（文本文件）为 0
	Text string `json:"text"`
}

const (
	chunkSize    = 500   // 每段大约这么多字
	chunkSlack   = 100   // 最后这么多字里有句子结尾的，在那里断开
	chunkOverlap = 50    // 相邻两段大约重叠这么多字
	chunksMax    = 10000 // Elasticsearch 一份文档里 nested 的默认上限
	kbBatch      = 20
)

// split 把正文切成片段，不跨页。sheet 表示是表格。
func split(text string, sheet bool) []chunk {
	var out []chunk
	paged := strings.ContainsRune(text, file.PageEnd)
	for i, page := range strings.Split(text, string(file.PageEnd)) {
		for r := []rune(squeeze(page, paged, sheet)); len(r) > 0 && len(out) < chunksMax; {
			n := cutAt(r)
			c := chunk{Text: strings.TrimSpace(string(r[:n]))}
			if paged {
				c.Page = i + 1
			}
			out = append(out, c)
			if n == len(r) {
				break
			}
			r = r[WholeCut(r, n-chunkOverlap):]
		}
	}
	return out
}

func cutAt(r []rune) int {
	if len(r) <= chunkSize {
		return len(r)
	}
	for n := chunkSize; n > chunkSize-chunkSlack; n-- {
		if strings.ContainsRune("。！？；\n", r[n-1]) || r[n-1] == '.' && unicode.IsSpace(r[n]) {
			return n
		}
	}
	return WholeCut(r, chunkSize)
}

// runMax 是号码、邮箱、单词的长度上限，更长的一串按长度切断。
const runMax = 60

// WholeCut 是把 r 截到不超过 n 个字的位置，不切断数字、号码、邮箱、地址和单词：切断的金额是错的，切断的号码脱敏时认不出来。
// 依次放宽：先是分开写的号码也不切断；一排号码连成一串的，只在和号码自己的间隔不一样的地方断；满是数字的表格做不到，
// 就只不切断一个数，千分位也算；再做不到就只不切断一串字母数字，免得“100,200,300,…”这样整行都像千分位的切在数字中间。
func WholeCut(r []rune, n int) int {
	if n >= len(r) {
		return len(r)
	}
	own := ownGap(r, n)
	amount := func(i int) bool { return thousand(r, i) && (i < 4 || !unicode.IsDigit(r[i-4])) } // “…1111,138 …”是两个号码
	for _, whole := range []func(i int) bool{
		func(i int) bool { return gapAt(r, i) != "" },
		func(i int) bool { return own != "" && gapAt(r, i) == own || amount(i) || amount(i-1) },
		func(i int) bool { return thousand(r, i) || thousand(r, i-1) },
		func(int) bool { return false },
	} {
		for i := n; i >= 0 && i > n-runMax; i-- {
			if i == 0 || !whole(i) && !(inWord(r[i-1]) && inWord(r[i])) {
				return i
			}
		}
	}
	return n
}

func inWord(c rune) bool {
	return unicode.IsDigit(c) || c < unicode.MaxASCII && unicode.IsLetter(c) || strings.ContainsRune(".@-_+%:", c)
}

// thousand 报告 r[i] 是不是千分位的逗号。
func thousand(r []rune, i int) bool {
	digit := func(k int) bool { return k >= 0 && k < len(r) && unicode.IsDigit(r[k]) }
	return i >= 0 && r[i] == ',' && digit(i-1) && digit(i+1) && digit(i+2) && digit(i+3) && !digit(i+4)
}

const gapMax = 3

// isGap 报告 c 能不能隔开一个号码里的数字，和脱敏认的一样，多认逗号；换行不算。
func isGap(c rune) bool {
	return c == ',' || c == '\u2212' || unicode.IsSpace(c) && c != '\n' && c != '\r' || unicode.In(c, unicode.Pd, unicode.Cf)
}

// gapAt 返回从 r[i] 前面切开时碰到的间隔：两边都是数字，最多 3 个字，如 138 0000 0000、138 - 0000 - 0000、12,000；
// 身份证号末尾隔开的 X 也算数字。不是这样的返回空。
func gapAt(r []rune, i int) string {
	a, b := i, i
	for a > max(1, i-gapMax) && isGap(r[a-1]) {
		a--
	}
	for b < min(len(r)-1, i+gapMax) && isGap(r[b]) {
		b++
	}
	last := strings.ContainsRune("xXｘＸ", r[b]) && (b+1 == len(r) || !unicode.IsDigit(r[b+1]) && (r[b+1] >= unicode.MaxASCII || !unicode.IsLetter(r[b+1])))
	if a == b || b-a > gapMax || !unicode.IsDigit(r[a-1]) || !unicode.IsDigit(r[b]) && !last {
		return ""
	}
	return string(r[a:b])
}

// ownGap 返回 r[n] 前面一段里最多的那种间隔，当成是号码自己的；一样多时取短的。
func ownGap(r []rune, n int) string {
	own, count := "", map[string]int{}
	for i := max(1, n-runMax); i <= n; i++ {
		if g := gapAt(r, i); g != "" && !isGap(r[i-1]) {
			if count[g]++; own == "" || count[g] > count[own] || count[g] == count[own] && len(g) < len(own) {
				own = g
			}
		}
	}
	return own
}

// squeeze 合并一页里的空白。PDF 每换一行、换一次字体都有一个换行：挨着中文的去掉，免得把词断开；表格的格子之间也只有换行，换成空格。
func squeeze(s string, paged, sheet bool) string {
	wide := func(r rune) bool { return r >= 0x2E80 }
	var b strings.Builder
	var prev, gap rune
	for _, r := range s {
		if unicode.IsSpace(r) {
			if r == '\n' || gap == 0 {
				gap = r
			}
			continue
		}
		switch {
		case gap == 0 || prev == 0:
		case gap != '\n' || paged && (sheet || !wide(prev) && !wide(r)):
			b.WriteByte(' ')
		case !paged:
			b.WriteByte('\n')
		}
		b.WriteRune(r)
		prev, gap = r, 0
	}
	return b.String()
}

func (s *Indexer) handleKB(ctx context.Context, tasks []*task.Task) ([]error, error) {
	b := &batch{tasks: tasks, errs: make([]error, len(tasks))}
	type blobJob struct {
		kbJob
		id    []byte
		owner int
	}
	var jobs []blobJob
	n, missing := newNeed(), newNeed()
	for i, t := range tasks {
		var j kbJob
		if b.errs[i] = t.Decode(&j); b.errs[i] != nil {
			continue
		}
		blob, err := hex.DecodeString(j.Blob)
		if err != nil || j.Blob != "" && len(blob) != len(file.BlobID{}) || len(j.Entries) == 0 && j.Blob == "" {
			b.errs[i] = task.Permanent(errors.New("search: 知识库任务的内容不对"))
			continue
		}
		if len(blob) > 0 {
			jobs = append(jobs, blobJob{j, blob, i})
			continue
		}
		if j.Missing {
			missing.add(i, j.Entries, j.After)
			continue
		}
		n.add(i, j.Entries, j.After)
	}
	w := s.kbEntries(ctx, b)
	if err := s.addEntries(ctx, b, n, s.quota, w); err != nil {
		return nil, err
	}
	some := w
	some.missing = true
	if err := s.addEntries(ctx, b, missing, s.quota, some); err != nil {
		return nil, err
	}
	if err := s.quota.split(len(jobs), 1, func(k int, left *quota) error {
		j := jobs[k]
		after, done, err := s.entriesOfBlob(ctx, j.id, j.After, left, w, j.owner)
		if err == nil && !done {
			b.later(KindKB, kbJob{Blob: j.Blob, After: after}, []int{j.owner})
		}
		return err
	}); err != nil {
		return nil, err
	}
	return s.finish(ctx, b)
}

// kbEntries 写进知识库的索引。正文还没抽取好的，上一个版本的片段也删掉；抽取好以后会再来一次。
func (s *Indexer) kbEntries(ctx context.Context, b *batch) entryWriter {
	texts := &textCache{texts: s.texts}
	return entryWriter{kind: KindKB, file: func(r db.EntriesToIndexRow, owners []int) (int64, error) {
		d := document{family: kb, id: entryKey(r.ID)}
		if _, ok := b.at[d.key()]; ok {
			b.add(d, owners...)
			return 0, nil
		}
		d, job, err := s.kbDocument(ctx, r, texts)
		if err != nil {
			return 0, err
		}
		d.after = func(ctx context.Context, err error) error { return s.saveKB(ctx, r.ID, job, err) }
		b.add(d, owners...)
		if d.load == nil { // 在回收站里的、还没有正文的
			return 0, nil
		}
		return r.TextSize.Int64, nil
	}, gone: func(id int64) document {
		return document{family: kb, id: entryKey(id), version: deleteVersion, after: func(ctx context.Context, err error) error { return s.saveKB(ctx, id, nil, err) }}
	}}
}

// repairEntries 是对账要补写的目录项，不限额度。
func (s *Indexer) repairEntries(ctx context.Context, b *batch, ids []int64, w entryWriter) error {
	n := newNeed()
	n.add(0, ids, 0)
	return s.addEntries(ctx, b, n, noQuota, w)
}

// kbDocument 是一个文件在知识库里该有的文档（没有 body 的要删掉）和状态；在回收站里的没有状态。片段数在写文档时才算出来。
func (s *Indexer) kbDocument(ctx context.Context, r db.EntriesToIndexRow, texts *textCache) (document, *db.SaveIndexJobParams, error) {
	d := document{family: kb, at: r.UpdatedAt, id: entryKey(r.ID), version: entryVersion(r.Rev, r.TextID.Valid)}
	if r.TrashID.Valid {
		return d, nil, nil
	}
	now := time.Now().UTC()
	job := &db.SaveIndexJobParams{EntryID: r.ID, SpaceID: r.SpaceID, FileID: r.FileID.Int64, Version: d.version, Status: protocol.AIKBDone, QueuedAt: now, UpdatedAt: now}
	if !r.TextID.Valid {
		return d, job, s.kbMissing(ctx, r, job)
	}
	d.body = obj{"entry_id": r.ID, "file_id": r.FileID.Int64, "space_id": r.SpaceID, "at": r.UpdatedAt.UnixMilli(), "name": clean(r.Name)}
	d.load = func() (obj, error) {
		t, err := texts.get(file.BlobID([]byte(r.TextID.String)), []byte(r.TextDek.String), r.TextSize.Int64)
		list := split(t, slices.Contains([]string{"xls", "xlsx", "et"}, file.Ext(r.Name)))
		job.Chunks = int32(len(list)) //nolint:gosec // 不超过 chunksMax
		return obj{"chunks": list}, err
	}
	return d, job, nil
}

// kbMissing 说明没有正文的文件为什么没有；还没安排过抽取的在这里补排。
func (s *Indexer) kbMissing(ctx context.Context, r db.EntriesToIndexRow, job *db.SaveIndexJobParams) error {
	skip := func(reason string) { job.Status, job.SkipReason = protocol.AIKBSkipped, reason }
	fail := func(why string) { job.Status, job.Error = protocol.AIKBFailed, why }
	switch preview := r.PreviewStatus.String; {
	case !file.HasText(r.Name):
		skip(protocol.AIKBSkipUnsupported)
	case r.TextStatus.String == file.TextLocked:
		skip(protocol.AIKBSkipEncrypted)
	case r.TextStatus.String == file.TextReady:
		skip(protocol.AIKBSkipNoText)
	case r.TextStatus.String == file.TextPending, preview == protocol.FilePreviewStatusQueued, preview == protocol.FilePreviewStatusConverting:
		job.Status = protocol.AIKBPending
	case r.TextStatus.String == file.TextFailed:
		fail("读不出文字：文件损坏、太大，或处理超时")
	default:
		job.Status = protocol.AIKBPending
		coming, err := s.texts.QueueText(ctx, file.BlobID([]byte(r.BlobID.String)), r.Name)
		if err != nil {
			return err
		}
		if !coming {
			fail("没有转换成 PDF：文件太大、转换失败或超时，或没有接上转换服务")
		}
	}
	return nil
}

// saveKB 在写好文档以后记下状态；job 为 nil 是删掉了。err 是写文档的结果。
func (s *Indexer) saveKB(ctx context.Context, entry int64, job *db.SaveIndexJobParams, err error) error {
	if errors.Is(err, es.ErrUnavailable) {
		return nil // 整批还会再来
	}
	if job == nil {
		if err != nil {
			return nil
		}
		return s.q.DeleteIndexJob(ctx, entry)
	}
	row := *job
	if err != nil {
		row.Status, row.SkipReason, row.Chunks, row.Error = protocol.AIKBFailed, "", 0, "写入索引时出错，原因见 im-worker 的日志"
	}
	return s.q.SaveIndexJob(ctx, row)
}

// allKB 读全部文件。没有正文的当场记下状态；有正文的加到 jobs，等新索引换上去以后再记。
func (s *Indexer) allKB(p *progress, jobs *[]*db.SaveIndexJobParams) func(context.Context) ([]document, bool, error) {
	var after int64
	return func(ctx context.Context) ([]document, bool, error) {
		rows, err := s.q.EntriesToReindex(ctx, db.EntriesToReindexParams{AfterID: after, Limit: filePage})
		if err != nil || len(rows) == 0 {
			return nil, false, err
		}
		after = rows[len(rows)-1].ID
		p.add(len(rows))
		texts := &textCache{texts: s.texts}
		var docs []document
		for _, r := range rows {
			d, job, err := s.kbDocument(ctx, db.EntriesToIndexRow(r), texts)
			if err == nil && job != nil && d.body == nil {
				err = s.saveKB(ctx, r.ID, job, nil)
			}
			if err != nil {
				return nil, false, err
			}
			if d.body != nil {
				d.after = func(_ context.Context, err error) error { // 整批重试时会再来，按最后一次的结果记
					if job.Status, job.Error = protocol.AIKBDone, ""; err != nil && !errors.Is(err, es.ErrUnavailable) {
						job.Status, job.Chunks, job.Error = protocol.AIKBFailed, 0, "重建时没写进索引，原因见 im-worker 的日志"
					}
					return nil
				}
				docs, *jobs = append(docs, d), append(*jobs, job)
			}
		}
		return docs, true, nil
	}
}
