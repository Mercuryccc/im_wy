package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// folder 在空间 7 里建一个目录，里面有 n 个文件；返回目录和里面的文件。
func (e *env) folder(t *testing.T, name string, n int) (dir int64, files []int64) {
	t.Helper()
	blob := e.blob(t, name)
	e.setText(t, blob, name+"的内容") // 15 字节
	dir = e.entry(t, 7, "/", name, nil)
	for i := range n {
		files = append(files, e.entry(t, 7, fmt.Sprintf("/%d/", dir), fmt.Sprintf("%s-%d.txt", name, i), &blob))
	}
	e.exec(t, "DELETE FROM outbox")
	return dir, files
}

// once 核对这些文件都写过一次。
func (e *kbEnv) once(t *testing.T, name string, ids []int64) {
	t.Helper()
	for _, id := range ids {
		if n := e.es.writes[entryKey(id)]; n != 1 {
			t.Errorf("%s：文件 %d 写了 %d 次", name, id, n)
		}
	}
}

// handler 是这个队列的处理函数。
func (e *kbEnv) handler(queue string) task.BatchHandler {
	return map[string]task.BatchHandler{QueueIndex: e.in.handle, QueueText: e.in.handleTexts, QueueKB: e.in.handleKB}[queue]
}

// drain 一批一批处理，直到队列空了；返回处理了几批。
func (e *kbEnv) drain(t *testing.T, queue string) (rounds int) {
	t.Helper()
	handle := e.handler(queue)
	for tasks := e.take(t, queue); len(tasks) > 0; tasks = e.take(t, queue) {
		if rounds++; rounds > 50 {
			t.Fatal("一直做不完")
		}
		before := len(e.es.live("im-file")) + len(e.es.live("im-kb"))
		errs, err := handle(t.Context(), tasks)
		if err := errors.Join(append(errs, err)...); err != nil {
			t.Fatal(err)
		}
		if n := len(e.es.live("im-file")) + len(e.es.live("im-kb")) - before; n > 45 { // 直接点名的和目录里的各一份额度
			t.Errorf("一批写了 %d 份", n)
		}
	}
	return rounds
}

// 很多任务指向同一个目录，或者它的上级目录、里面的文件：每个文件只写一次，结果每个任务都有。
func TestBatchDedupe(t *testing.T) {
	for _, queue := range []string{QueueIndex, QueueKB} {
		e := newKBEnv(t)
		dir, files := e.folder(t, "甲", 30)
		handle := e.handler(queue)
		for range 50 {
			e.entriesChanged(t, dir)
		}
		e.entriesChanged(t, files[3], files[4])
		tasks := e.take(t, queue)
		if errs, err := handle(t.Context(), tasks); err != nil || len(errs) != 51 || errors.Join(errs...) != nil {
			t.Fatalf("结果 = %v，%v", errs, err)
		}
		e.once(t, queue, files)
		e.es.reject = "甲-4.txt"
		errs, err := handle(t.Context(), tasks)
		for i := range tasks {
			if err != nil || errs[i] == nil {
				t.Fatalf("%s 第 %d 个任务没有记下失败：%v", queue, i, err)
			}
		}
		if queue == QueueIndex { // 这些任务还会再来，写进去了的也先补上正文：坏文件一直写不进去时不连累它们
			e.take(t, QueueText)
			_, _ = handle(t.Context(), tasks)
			if fill := e.take(t, QueueText); len(fill) != 1 || KindFile.Summary(fill[0].Payload) != "29 个文件" {
				t.Errorf("补正文的任务有 %d 个", len(fill))
			}
		}
		e.es.reject = "甲-5.txt"
		if errs, err := handle(t.Context(), tasks); err != nil || errs[0] == nil || errs[50] != nil {
			t.Errorf("和坏文件无关的任务 = %v，%v", errs, err)
		}
	}
}

// 很大的目录一段一段做：同一批里别人的消息、小目录和单个文件都不用等它，做完时每个文件正好写了一次。
func TestBatchSegments(t *testing.T) {
	for _, q := range []quota{{files: 20, bytes: math.MaxInt64}, {files: math.MaxInt, bytes: 200}} {
		for _, queue := range []string{QueueIndex, QueueKB} {
			if queue == QueueIndex && q.bytes == 200 {
				continue // 不带正文，只按个数分段
			}
			e := newKBEnv(t)
			e.in.quota = q
			big, files := e.folder(t, "大", 90)
			small, few := e.folder(t, "小", 3)
			_, loose := e.folder(t, "散", 40)
			e.entriesChanged(t, big)
			e.entriesChanged(t, small)
			for _, id := range loose[:35] {
				e.entriesChanged(t, id)
			}
			var msg string
			if queue == QueueIndex {
				e.store = im.NewStore(e.conn)
				e.store.OnChange = MessageChanged
				msg = e.send(t, e.group(t, 1), 1, protocol.MsgKindText, "值班安排").ID.String()
			}
			tasks := e.take(t, queue)
			e.exec(t, "DELETE FROM outbox")
			if errs, err := e.handler(queue)(t.Context(), tasks); err != nil || errors.Join(errs...) != nil {
				t.Fatalf("第一批 = %v，%v", errs, err)
			}
			e.once(t, "第一批里的小目录和单个文件", append(few, loose[:35]...))
			if msg != "" && e.es.writes[msg] != 1 {
				t.Errorf("第一批里没有写消息")
			}
			if n := e.es.writes[entryKey(files[0])] + e.es.writes[entryKey(files[89])]; n != 1 {
				t.Errorf("第一批里大目录的头尾写了 %d 份，应当只有头", n)
			}
			if rounds := e.drain(t, queue); rounds < 3 || rounds > 9 {
				t.Errorf("%s %+v：又做了 %d 批", queue, q, rounds)
			}
			e.once(t, "大目录", files)
			// 一个任务点名很多文件的，也分段
			e.entriesChanged(t, loose...)
			clear(e.es.writes)
			if rounds := e.drain(t, queue); rounds < 2 {
				t.Errorf("点名 40 个文件的只做了 %d 批", rounds)
			}
			e.once(t, "点名的", loose)
		}
	}
}

// 分段做的目录里有写不进去的文件：它自己排一个任务重试，其余的照常做完，不会每失败一次就把剩下的再排一遍。
func TestBatchBadFile(t *testing.T) {
	for _, queue := range []string{QueueIndex, QueueKB} {
		e := newKBEnv(t)
		e.in.quota.files, e.es.reject = 10, "甲-2.txt"
		dir, files := e.folder(t, "甲", 25)
		e.entriesChanged(t, dir)
		handle := e.handler(queue)
		if errs, err := handle(t.Context(), e.take(t, queue)); err != nil || errs[0] != nil {
			t.Fatalf("分段的任务 = %v，%v", errs, err)
		}
		tasks := e.take(t, queue)
		if len(tasks) != 2 {
			t.Fatalf("排了 %d 个后续任务，应为剩下的和坏文件", len(tasks))
		}
		errs, err := handle(t.Context(), tasks)
		if err != nil || errs[0] != nil || errs[1] == nil {
			t.Errorf("后续任务 = %v，%v；应只有坏文件失败", errs, err)
		}
		if want := fmt.Sprintf(`"entries": [%d]}`, files[2]); !strings.HasSuffix(string(tasks[1].Payload), want) {
			t.Errorf("坏文件的任务 = %s，应为 %s", tasks[1].Payload, want)
		}
		if n := e.drain(t, queue); n != 1 {
			t.Errorf("最后一段做了 %d 批", n)
		}
		e.es.writes[entryKey(files[2])]--
		e.once(t, queue, files)
	}
}

// 从回收站恢复一个目录，还没做完就把里面的子目录移出去：子目录里的文件照样进知识库。已经都有状态的目录移动时不重写。
func TestMovedWhileRestoring(t *testing.T) {
	for segments := range 2 {
		e := newKBEnv(t)
		e.in.quota.files = 10
		blob := e.blob(t, "巡检")
		e.setText(t, blob, "巡检记录")
		dir := e.entry(t, 7, "/", "甲", nil)
		sub := e.entry(t, 7, fmt.Sprintf("/%d/", dir), "乙", nil)
		under := fmt.Sprintf("/%d/%d/", dir, sub)
		for i := range 15 {
			e.entry(t, 7, fmt.Sprintf("/%d/", dir), fmt.Sprintf("%d.txt", i), &blob)
		}
		var inSub []int64
		for i := range 25 {
			inSub = append(inSub, e.entry(t, 7, under, fmt.Sprintf("%d.txt", i), &blob))
		}
		change := func(trash any) {
			t.Helper()
			e.exec(t, "UPDATE space_entries SET trash_id = ?, rev = rev + 1 WHERE space_id = 7", trash)
			e.entriesChanged(t, dir)
		}
		change(dir)
		e.drain(t, QueueKB)
		change(nil)
		for range segments {
			if errs, err := e.in.handleKB(t.Context(), e.take(t, QueueKB)); err != nil || errors.Join(errs...) != nil {
				t.Fatalf("第一段 = %v，%v", errs, err)
			}
		}
		moved := func(from, to string) {
			t.Helper()
			e.exec(t, "UPDATE space_entries SET path = REPLACE(path, ?, ?), rev = rev + 1 WHERE id = ? OR path LIKE ?", from, to, sub, "%/"+fmt.Sprint(sub)+"/%")
			if err := DirMoved(t.Context(), db.New(e.conn), sub); err != nil {
				t.Fatal(err)
			}
		}
		moved(fmt.Sprintf("/%d/", dir), "/")
		e.drain(t, QueueKB)
		for _, id := range inSub {
			if e.indexed(t, id) == "" || !strings.HasPrefix(e.job(t, id), "done") {
				t.Errorf("做了 %d 段时移走：文件 %d = %q，状态 %q", segments, id, e.indexed(t, id), e.job(t, id))
			}
		}
		if n := len(e.es.live("im-kb")); n != 40 {
			t.Errorf("知识库里有 %d 个文件", n)
		}
		clear(e.es.writes)
		moved("/", fmt.Sprintf("/%d/", dir))
		if errs, err := e.in.handleKB(t.Context(), e.take(t, QueueKB)); err != nil || errors.Join(errs...) != nil || len(e.es.writes) != 0 {
			t.Errorf("都有状态的目录移动 = %v，%v，写了 %d 份", errs, err, len(e.es.writes))
		}
	}
}

// 恢复目录时有文件没写进去，等着重试时把里面的子目录移走，重试就碰不到它们了：由移动补上。
func TestMovedAfterFailure(t *testing.T) {
	for _, segments := range []bool{false, true} {
		e := newKBEnv(t)
		if segments {
			e.in.quota.files = 2
		}
		blob := e.blob(t, "巡检")
		e.setText(t, blob, "巡检记录")
		dir := e.entry(t, 7, "/", "甲", nil)
		sub := e.entry(t, 7, fmt.Sprintf("/%d/", dir), "乙", nil)
		var files []int64
		for i := range 5 {
			files = append(files, e.entry(t, 7, fmt.Sprintf("/%d/%d/", dir, sub), fmt.Sprintf("%d.txt", i), &blob))
		}
		e.exec(t, "DELETE FROM outbox")
		e.entriesChanged(t, dir)
		e.es.reject = `"1.txt"`
		tasks := e.take(t, QueueKB)
		if errs, err := e.in.handleKB(t.Context(), tasks); err != nil || (errs[0] != nil) == segments || !strings.HasPrefix(e.job(t, files[1]), "failed") {
			t.Fatalf("恢复目录 = %v，%v，状态 %q", errs, err, e.job(t, files[1]))
		}
		e.exec(t, "DELETE FROM outbox") // 没做完的一段、坏文件自己的重试，都还没轮到
		e.es.reject = ""
		e.exec(t, "UPDATE space_entries SET path = REPLACE(path, ?, '/'), rev = rev + 1 WHERE id <> ?", fmt.Sprintf("/%d/", dir), dir)
		if err := DirMoved(t.Context(), db.New(e.conn), sub); err != nil {
			t.Fatal(err)
		}
		e.drain(t, QueueKB)
		if errs, err := e.in.handleKB(t.Context(), tasks); err != nil || errors.Join(errs...) != nil {
			t.Fatalf("重试恢复目录 = %v，%v", errs, err)
		}
		for i, id := range files {
			if e.indexed(t, id) == "" || !strings.HasPrefix(e.job(t, id), "done") {
				t.Errorf("分段=%v：文件 %d = %q，状态 %q", segments, i, e.indexed(t, id), e.job(t, id))
			}
		}
	}
}

// 本来就进不去的文件：移动上级目录时只再试一次，不再排别的任务；有密码的、已经在里面的不动。
func TestMovedBadFiles(t *testing.T) {
	e := newKBEnv(t)
	dir := e.entry(t, 7, "/", "甲", nil)
	var ids []int64
	for name, status := range map[string]string{
		"坏的.pdf": "text_status = 'failed'", "加密.pdf": "text_status = 'locked'",
		"转不了.docx": "preview_status = 'failed'", "超时.docx": "preview_status = 'timeout'",
	} {
		blob := e.blob(t, name)
		e.exec(t, "UPDATE blobs SET "+status+" WHERE id = ?", blob[:])
		ids = append(ids, e.entry(t, 7, fmt.Sprintf("/%d/", dir), name, &blob))
	}
	good := e.blob(t, "好的")
	e.setText(t, good, "巡检记录")
	ids = append(ids, e.entry(t, 7, fmt.Sprintf("/%d/", dir), "好的.txt", &good))
	e.entriesChanged(t, ids...)
	e.drain(t, QueueKB)
	states := func() (out []string) {
		for _, id := range ids {
			out = append(out, e.job(t, id))
		}
		return out
	}
	before := states()
	e.exec(t, "DELETE FROM outbox")
	clear(e.es.writes)
	if err := DirMoved(t.Context(), db.New(e.conn), dir); err != nil {
		t.Fatal(err)
	}
	if n := e.drain(t, QueueKB); n != 1 {
		t.Errorf("做了 %d 批", n)
	}
	e.take(t, QueueIndex)
	var left, tried int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM outbox").Scan(&left); err != nil || left != 0 {
		t.Errorf("又排了 %d 个任务，%v", left, err)
	}
	for _, n := range e.es.writes {
		tried += n
	}
	if after := states(); tried != 3 || !slices.Equal(before, after) || !strings.Contains(strings.Join(after, "，"), "failed") {
		t.Errorf("试了 %d 次，状态 %q → %q", tried, before, after)
	}
}

// 回收站里的文件不写正文，不占正文的额度：删除大目录时按个数分段。
func TestTrashQuota(t *testing.T) {
	e := newKBEnv(t)
	e.in.quota.bytes = 32
	dir, files := e.folder(t, "甲", 40) // 每份 15 字节
	e.entriesChanged(t, dir)
	e.drain(t, QueueKB)
	e.exec(t, "UPDATE space_entries SET trash_id = ?, rev = 2", dir)
	e.entriesChanged(t, dir)
	if errs, err := e.in.handleKB(t.Context(), e.take(t, QueueKB)); err != nil || errors.Join(errs...) != nil || len(e.take(t, QueueKB)) != 0 {
		t.Errorf("= %v，%v，应当一段做完", errs, err)
	}
	if n := len(e.es.live("im-kb")); n != 0 || e.job(t, files[39]) != "" {
		t.Errorf("还剩 %d 份，状态 %q", n, e.job(t, files[39]))
	}
}

// 同一内容存了很多份、发了很多次：正文抽取好以后也一段一段做。
func TestBatchBlob(t *testing.T) {
	e := newKBEnv(t)
	e.in.quota.files = 10
	e.store = im.NewStore(e.conn)
	e.store.OnChange = MessageChanged
	blob := e.blob(t, "同一份")
	conv := e.group(t, 1)
	var chat []int64
	for range 24 {
		_, id := e.sendFile(t, conv, 1, protocol.MsgKindFile, "通知.txt", blob)
		chat = append(chat, id)
	}
	var files []int64
	for i := range 24 {
		files = append(files, e.entry(t, 7, "/", fmt.Sprintf("通知-%d.txt", i), &blob))
	}
	e.setText(t, blob, "正文")
	e.exec(t, "DELETE FROM outbox WHERE kind = ?", KindMessage.Name)
	if n := e.drain(t, QueueText); n < 5 || n > 7 {
		t.Errorf("做了 %d 批", n)
	}
	e.once(t, "文件搜索", files)
	for _, id := range chat {
		if n := e.es.writes[fmt.Sprint(id)]; n != 1 {
			t.Errorf("聊天文件 %d 写了 %d 次", id, n)
		}
	}
	clear(e.es.writes)
	if n := e.drain(t, QueueKB); n != 3 {
		t.Errorf("知识库做了 %d 批", n)
	}
	e.once(t, "知识库", files)

	// 聊天文件写不进去：和文件库的一样，自己排一个任务重试，后面的照常
	e.es.reject = `"scope":"chat"`
	if err := TextReady(t.Context(), db.New(e.conn), blob, true); err != nil {
		t.Fatal(err)
	}
	if errs, err := e.in.handleTexts(t.Context(), e.take(t, QueueText)); err != nil || errs[0] != nil {
		t.Errorf("写不进去时 = %v，%v", errs, err)
	}
	rest := e.take(t, QueueText)
	if len(rest) != 2 || KindFile.Summary(rest[1].Payload) != "10 个文件" {
		t.Fatalf("排了 %d 个后续任务", len(rest))
	}
	if errs, err := e.in.handleTexts(t.Context(), rest[1:]); err != nil || errs[0] == nil || len(e.take(t, QueueText)) != 0 {
		t.Errorf("一个都写不进去 = %v，%v；应按失败重试", errs, err)
	}
}

// withText 是文件搜索的索引里现在有多少份带正文。
func (e *kbEnv) withText() (n int) {
	for _, body := range e.es.live("im-file") {
		if strings.Contains(body, `"text":`) {
			n++
		}
	}
	return n
}

// 随消息、随改名写的文件文档都不带正文，正文在自己的队列里补：每批不超过一份额度，积压时新消息照样马上写。
func TestTextQueue(t *testing.T) {
	e := newKBEnv(t)
	const size = 1 << 10 // 正文按 1/1024 缩小
	e.in.quota.bytes = 32 * size
	e.store = im.NewStore(e.conn)
	e.store.OnChange = MessageChanged
	conv := e.group(t, 1)
	blob := e.blob(t, "很长的")
	e.setText(t, blob, strings.Repeat("a", size))
	for range 120 {
		e.sendFile(t, conv, 1, protocol.MsgKindFile, "转发的.txt", blob)
	}
	e.exec(t, "DELETE FROM outbox WHERE queue <> ?", QueueIndex)
	for i := range 80 {
		e.entriesChanged(t, e.entry(t, 7, "/", fmt.Sprintf("改名-%d.txt", i), &blob))
	}
	tasks := e.take(t, QueueIndex)
	if len(tasks) != 200 {
		t.Fatalf("有 %d 个任务", len(tasks))
	}
	e.handle(t, tasks)
	if n := e.withText(); n != 0 || len(e.es.live("im-file")) != 200 {
		t.Errorf("这一批写了 %d 份正文，%d 个文件", n, len(e.es.live("im-file")))
	}
	for done := 0; done < 200; {
		tasks := e.take(t, QueueText)
		if done == 0 && len(tasks) != 2 {
			t.Errorf("补正文的任务有 %d 个，同一批的应当合并", len(tasks))
		}
		if errs, err := e.in.handleTexts(t.Context(), tasks); err != nil || errors.Join(errs...) != nil {
			t.Fatalf("补正文 = %v，%v", errs, err)
		}
		n := e.withText()
		if n-done == 0 || n-done > 32 {
			t.Fatalf("一批补了 %d 份", n-done)
		}
		done = n
		m := e.send(t, conv, 1, protocol.MsgKindText, "新消息")
		e.handle(t, e.take(t, QueueIndex))
		if e.es.writes[m.ID.String()] != 1 {
			t.Fatal("正文积压时新消息没有写")
		}
	}
	if n := len(e.take(t, QueueText)); n != 0 {
		t.Errorf("做完还剩 %d 个任务", n)
	}
}

// 反复移动同一个大目录：以前排的补正文任务不再做，停手以后最多还要写一遍。
func TestTextQueueMoved(t *testing.T) {
	e := newKBEnv(t)
	const n = 100
	dir, ids := e.folder(t, "巡检", n)
	e.in.quota.bytes = 10 * 15 // 一批 10 份正文
	writes := func() (sum int) {
		for _, id := range ids {
			sum += e.es.writes[entryKey(id)]
		}
		return sum
	}
	texts := func(tasks []*task.Task) {
		if errs, err := e.in.handleTexts(t.Context(), tasks); err != nil || errors.Join(errs...) != nil {
			t.Fatalf("补正文 = %v，%v", errs, err)
		}
	}
	move := func() {
		e.exec(t, "UPDATE space_entries SET rev = rev + 1 WHERE path = ?", fmt.Sprintf("/%d/", dir))
		if err := DirMoved(t.Context(), db.New(e.conn), dir); err != nil {
			t.Fatal(err)
		}
		e.handle(t, e.take(t, QueueIndex))
	}
	for range 10 {
		move()
		texts(e.take(t, QueueText))
	}
	before := writes()
	for tasks := e.take(t, QueueText); len(tasks) > 0; tasks = e.take(t, QueueText) {
		texts(tasks)
	}
	if after := writes() - before; after > n || e.withText() != n {
		t.Errorf("停手以后又写了 %d 份，%d 个文件有正文", after, e.withText())
	}

	move()
	old := e.take(t, QueueText)
	move()
	before = writes()
	texts(old)
	if after := writes() - before; after != 0 || e.withText() != 0 {
		t.Errorf("移动以前排的任务写了 %d 份", after)
	}
	e.drain(t, QueueText)
	if e.withText() != n {
		t.Errorf("只有 %d 个文件有正文", e.withText())
	}
}

// 子文件夹先单独删除，再反复删除恢复、来回移动上级目录：里面的文件没有变，不重写，也不排补正文的任务。恢复这个子文件夹时再补。
func TestTextQueueTrashed(t *testing.T) {
	for _, op := range []string{"删除恢复", "来回移动"} {
		t.Run(op, func(t *testing.T) {
			e := newKBEnv(t)
			ctx, q, now := t.Context(), db.New(e.conn), time.Now().UTC()
			must := func(errs ...error) {
				t.Helper()
				if err := errors.Join(errs...); err != nil {
					t.Fatal(err)
				}
			}
			const n = 40
			other := e.entry(t, 7, "/", "别处", nil)
			dir, near := e.folder(t, "甲", 1)
			blob := e.blob(t, "巡检")
			e.setText(t, blob, "锅炉房巡检")
			sub := e.entry(t, 7, fmt.Sprintf("/%d/", dir), "丙", nil)
			for i := range n {
				e.entry(t, 7, fmt.Sprintf("/%d/%d/", dir, sub), fmt.Sprintf("%d.txt", i), &blob)
			}
			trash := func(id int64, under string) {
				must(q.TrashSpaceSubtree(ctx, db.TrashSpaceSubtreeParams{TrashID: sql.NullInt64{Int64: id, Valid: true}, SpaceID: 7, Under: under + "%"}),
					q.TrashSpaceEntry(ctx, db.TrashSpaceEntryParams{DeletedAt: sql.NullTime{Time: now, Valid: true}, DeletedBy: sql.NullInt64{Int64: 1, Valid: true}, OriginalPath: sql.NullString{String: "x", Valid: true}, ID: id}),
					EntriesChanged(ctx, q, []int64{id}))
			}
			restore := func(id, parent int64, path, name string) {
				must(q.RestoreSpaceEntry(ctx, db.RestoreSpaceEntryParams{ParentID: parent, Path: path, Name: name, NameKey: sql.NullString{String: name, Valid: true}, UpdatedBy: 1, UpdatedAt: now, ID: id}),
					q.RestoreSpaceSubtree(ctx, db.RestoreSpaceSubtreeParams{Prefix: path, Skip: len(path), TrashID: sql.NullInt64{Int64: id, Valid: true}}),
					EntriesChanged(ctx, q, []int64{id}))
			}
			at := "/"
			move := func(to string) {
				must(q.MoveSpaceEntry(ctx, db.MoveSpaceEntryParams{Path: to, UpdatedBy: 1, UpdatedAt: now, ID: dir}),
					q.MoveSpaceSubtree(ctx, db.MoveSpaceSubtreeParams{Prefix: to, Skip: len(at), SpaceID: 7, Under: fmt.Sprintf("%s%d/%%", at, dir)}),
					DirMoved(ctx, q, dir))
				at = to
			}
			all := func() {
				e.drain(t, QueueIndex)
				e.drain(t, QueueText)
			}
			must(EntriesChanged(ctx, q, []int64{dir}))
			all()
			if e.withText() != n+1 {
				t.Fatalf("开始时 %d 个文件有正文", e.withText())
			}
			trash(sub, fmt.Sprintf("/%d/%d/", dir, sub))
			all()
			before := maps.Clone(e.es.writes)
			for i := range 30 {
				switch {
				case op == "来回移动" && i%2 == 0:
					move(fmt.Sprintf("/%d/", other))
				case op == "来回移动":
					move("/")
				case i%2 == 0:
					trash(dir, fmt.Sprintf("/%d/", dir))
				default:
					restore(dir, 0, "/", "甲")
				}
				all()
			}
			for key, times := range e.es.writes {
				if more := times - before[key]; more != 0 && key != entryKey(near[0]) || more == 0 && key == entryKey(near[0]) {
					t.Errorf("%s 又写了 %d 次", key, more)
				}
			}
			restore(sub, dir, fmt.Sprintf("/%d/", dir), "丙")
			all()
			if e.withText() != n+1 {
				t.Errorf("恢复子文件夹以后只有 %d 个文件有正文", e.withText())
			}
		})
	}
}

// 分段、轮不到而重新排的，带着最早那次的时间；outbox 里的时间是当时的。
func TestRestSince(t *testing.T) {
	e := newKBEnv(t)
	dir, _ := e.folder(t, "巡检", 30)
	e.in.quota = quota{files: 12, bytes: 5 * 15}
	if err := DirMoved(t.Context(), db.New(e.conn), dir); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	e.exec(t, "UPDATE outbox SET created_at = ?", t0.UTC())
	for _, queue := range []string{QueueIndex, QueueText, QueueKB} {
		rounds := 0
		for tasks := e.take(t, queue); len(tasks) > 0; tasks = e.take(t, queue) {
			if errs, err := e.handler(queue)(t.Context(), tasks); err != nil || errors.Join(errs...) != nil {
				t.Fatalf("%s = %v，%v", queue, errs, err)
			}
			var n, bad int
			if err := e.conn.QueryRow(`SELECT COUNT(*), COUNT(CASE WHEN payload->'$.since' <> ? OR payload->'$.since' IS NULL OR created_at < ? THEN 1 END) FROM outbox
				WHERE queue = ? OR queue = ?`, t0.UnixMilli(), t0.Add(time.Minute).UTC(), queue, QueueText).Scan(&n, &bad); err != nil || bad != 0 {
				t.Errorf("%s 重新排的 %d 个任务里 %d 个时间不对，%v", queue, n, bad, err)
			}
			if rounds++; rounds == 1 && n == 0 {
				t.Errorf("%s 没有重新排队，没测到", queue)
			}
		}
	}
}

// 几份内容都存了很多处、正文又大：点名的和别的内容不会一直轮不到。
func TestTextQueueFair(t *testing.T) {
	e := newKBEnv(t)
	e.in.quota.bytes = 30 // 一批两份
	for i := range 4 {
		blob := e.blob(t, fmt.Sprint("多处 ", i))
		for j := range 20 {
			e.entry(t, 7, "/", fmt.Sprintf("多处-%d-%d.txt", i, j), &blob)
		}
		e.setText(t, blob, fmt.Sprint("四个正文", i, i, i)) // 15 字节
	}
	blob := e.blob(t, "一处")
	last := e.entry(t, 7, "/", "一处.txt", &blob)
	e.setText(t, blob, "五个字正文")
	named := e.entry(t, 7, "/", "点名.txt", &blob)
	if _, err := task.EnqueueTo(t.Context(), db.New(e.conn), KindFile, fileJob{Entries: []int64{named}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if errs, err := e.in.handleTexts(t.Context(), e.take(t, QueueText)); err != nil || errors.Join(errs...) != nil {
			t.Fatalf("= %v，%v", errs, err)
		}
	}
	if e.es.writes[entryKey(last)] == 0 || e.es.writes[entryKey(named)] == 0 || e.withText() > 6 {
		t.Errorf("三批以后：一处 %d、点名 %d，一共 %d 份", e.es.writes[entryKey(last)], e.es.writes[entryKey(named)], e.withText())
	}
}

// 自己的时限到了按失败重试；Elasticsearch 一直不回应的照旧留着等。
func TestBatchDeadline(t *testing.T) {
	e := newKBEnv(t)
	dir, _ := e.folder(t, "甲", 3)
	e.entriesChanged(t, dir)
	tasks := e.take(t, QueueIndex)
	e.handle(t, tasks) // 建好模板和索引
	e.es.lag = 300 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := e.in.handle(ctx, tasks); !errors.Is(err, context.DeadlineExceeded) || task.IsHold(err) {
		t.Errorf("写得慢 = %v", err)
	}

	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer srv.Close()
	defer close(stop)
	e.in.x, e.in.probeMax = NewIndex(es.New(srv.URL, "", ""), ""), 50*time.Millisecond
	ctx, cancel = context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, err := e.in.handle(ctx, tasks); !task.IsHold(err) {
		t.Errorf("不回应 = %v，应为 Hold", err)
	}
}

func TestQuotaSplit(t *testing.T) {
	var got []string
	for _, least := range []int{1, 0} {
		_ = quota{files: 10, bytes: 100}.split(4, least, func(i int, left *quota) error {
			got = append(got, fmt.Sprint(left.files, " ", left.bytes))
			for range []int{1, 0, 9, 1}[i] { // 第三份用超了
				left.take(20)
			}
			return nil
		})
	}
	if s := strings.Join(got, "，"); s != "3 25，3 27，5 40，1 1，3 25，3 27，5 40，0 0" {
		t.Errorf("每份的额度 = %s", s)
	}
	_ = noQuota.split(3, 1, func(_ int, left *quota) error {
		if left.used() {
			t.Error("不限额度的用完了")
		}
		return nil
	})
}

func TestBatchAdd(t *testing.T) {
	b := &batch{}
	d := func(version int64) document { return document{family: files, id: "5", version: version} }
	b.add(d(2), 0, 3)
	b.add(d(4), 1)
	b.add(d(3), 3, 2)
	b.add(document{family: kb, id: "5"}, 7)
	if out, _ := json.Marshal(b.owner); len(b.docs) != 2 || b.docs[0].version != 4 || string(out) != "[[0,1,2,3],[7]]" {
		t.Errorf("%d 份文档，版本 %d，任务 %s", len(b.docs), b.docs[0].version, out)
	}
}
