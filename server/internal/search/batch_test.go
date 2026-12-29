package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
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

// drain 一批一批处理，直到队列空了；返回处理了几批。
func (e *kbEnv) drain(t *testing.T, queue string) (rounds int) {
	t.Helper()
	handle := e.in.handle
	if queue == QueueKB {
		handle = e.in.handleKB
	}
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
		handle := e.in.handle
		if queue == QueueKB {
			handle = e.in.handleKB
		}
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
			handle := e.in.handle
			if queue == QueueKB {
				handle = e.in.handleKB
			}
			if errs, err := handle(t.Context(), tasks); err != nil || errors.Join(errs...) != nil {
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
		handle := e.in.handle
		if queue == QueueKB {
			handle = e.in.handleKB
		}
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
		if want := fmt.Sprintf(`{"entries": [%d]}`, files[2]); string(tasks[1].Payload) != want {
			t.Errorf("坏文件的任务 = %s，应为 %s", tasks[1].Payload, want)
		}
		if n := e.drain(t, queue); n != 1 {
			t.Errorf("最后一段做了 %d 批", n)
		}
		e.es.writes[entryKey(files[2])]--
		e.once(t, queue, files)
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
	if n := e.drain(t, QueueIndex); n < 5 || n > 7 {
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

	// 聊天文件写不进去：这一段还会再来，先不排后面的
	e.es.reject = `"scope":"chat"`
	if err := TextReady(t.Context(), db.New(e.conn), blob, true); err != nil {
		t.Fatal(err)
	}
	if errs, err := e.in.handle(t.Context(), e.take(t, QueueIndex)); err != nil || errs[0] == nil || len(e.take(t, QueueIndex)) != 0 {
		t.Errorf("写不进去时 = %v，%v", errs, err)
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
	_ = quota{files: 10, bytes: 100}.split(4, func(i int, left *quota) error {
		got = append(got, fmt.Sprint(left.files, " ", left.bytes))
		for range []int{1, 0, 9, 1}[i] { // 第三份用超了
			left.take(20)
		}
		return nil
	})
	if s := strings.Join(got, "，"); s != "2 25，3 26，4 40，1 1" {
		t.Errorf("每份的额度 = %s", s)
	}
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
