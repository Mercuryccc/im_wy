package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/mysql/mysqltest"
)

func TestSplit(t *testing.T) {
	long := strings.Repeat("甲", 420) + "。" + strings.Repeat("乙", 300)
	for _, c := range []struct {
		name, text string
		sheet      bool
		want       []chunk
	}{
		{"文本没有页码，换行留着", "一、 总则\r\n\r\n  二、\t值班\n", false, []chunk{{Text: "一、 总则\n二、 值班"}}},
		{"PDF 的换行：挨着中文的去掉，英文之间换成空格", "锅炉\n房每周\n巡检\nplan\nB\n\f\f第三页\f", false, []chunk{{1, "锅炉房每周巡检plan B"}, {3, "第三页"}}},
		{"表格的格子分开", "部门\n人数\n信息中心\n12\f", true, []chunk{{1, "部门 人数 信息中心 12"}}},
		{"在句子结尾断开，前后重叠", long, false, []chunk{{Text: strings.Repeat("甲", 420) + "。"}, {Text: strings.Repeat("甲", 49) + "。" + strings.Repeat("乙", 300)}}},
		{"没有句子结尾的按长度断", strings.Repeat("丙", 501), false, []chunk{{Text: strings.Repeat("丙", 500)}, {Text: strings.Repeat("丙", 51)}}},
		{"空的", " \n\f \f", false, nil},
	} {
		if got := split(c.text, c.sheet); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s = %q", c.name, got)
		}
	}
	if n := len(split(strings.Repeat("一\f", chunksMax+5), false)); n != chunksMax {
		t.Errorf("片段 %d 个，应封顶", n)
	}
}

// kbEnv 用真的 MySQL 和假的 Elasticsearch。
type kbEnv struct {
	*env
	es *fakeES
}

func newKBEnv(t *testing.T) *kbEnv {
	t.Helper()
	kek, err := file.NewKEK(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	disk, err := file.NewDisk(t.TempDir(), kek)
	if err != nil {
		t.Fatal(err)
	}
	conn := mysqltest.New(t)
	f, x := newFakeES(t)
	return &kbEnv{&env{conn: conn, disk: disk, x: x, in: NewIndexer(conn, x, file.New(file.Config{DB: conn, Disk: disk}), nil, nil)}, f}
}

// run 处理知识库任务，返回各任务的错误。
func (e *env) run(t *testing.T) error {
	t.Helper()
	errs, err := e.in.handleKB(context.Background(), e.take(t, QueueKB))
	return errors.Join(append(errs, err)...)
}

// job 是一个文件的索引状态：“状态 原因 片段数 说明”，没有的为空。
func (e *env) job(t *testing.T, entry int64) string {
	t.Helper()
	var n int
	var status, reason, why string
	err := e.conn.QueryRow("SELECT status, skip_reason, chunks, error FROM ai_index_jobs WHERE entry_id = ?", entry).Scan(&status, &reason, &n, &why)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(status, " ", reason, " ", n, " ", why))
}

// indexed 是知识库里一个文件的片段，没有的为空。
func (e *kbEnv) indexed(t *testing.T, entry int64) string {
	t.Helper()
	body, ok := e.es.live("im-kb")[entryKey(entry)]
	if !ok {
		return ""
	}
	var d struct {
		FileID int64 `json:"file_id"`
		Chunks []chunk
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(d.FileID, " ", d.Chunks)
}

func (e *env) fileOf(t *testing.T, entry int64) (id int64) {
	t.Helper()
	if err := e.conn.QueryRow("SELECT file_id FROM space_entries WHERE id = ?", entry).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// 验收：放进文件库、换版本、进回收站、恢复、彻底删除，知识库跟着变。
func TestKBFollowsFiles(t *testing.T) {
	e := newKBEnv(t)
	step := func(name string, entry int64, job, indexed string) {
		t.Helper()
		if err := e.run(t); err != nil {
			t.Errorf("%s：%v", name, err)
		}
		if got := e.job(t, entry); got != job {
			t.Errorf("%s：状态 = %q，应为 %q", name, got, job)
		}
		if got := e.indexed(t, entry); got != indexed {
			t.Errorf("%s：片段 = %q，应为 %q", name, got, indexed)
		}
	}
	dir := e.entry(t, 7, "/", "甲", nil)
	v1 := e.blob(t, "第一版")
	a := e.entry(t, 7, fmt.Sprintf("/%d/", dir), "巡检.pdf", &v1)
	e.entriesChanged(t, a)
	if got := e.job(t, a); got != "pending  0" {
		t.Errorf("刚放进来 = %q", got)
	}
	step("还没有正文", a, "pending  0", "")
	var status string
	if err := e.conn.QueryRow("SELECT text_status FROM blobs WHERE id = ?", v1[:]).Scan(&status); err != nil || status != file.TextPending {
		t.Errorf("没有补排正文抽取：%s，%v", status, err)
	}
	e.setText(t, v1, "每周\n一次\f每月\f")
	first := fmt.Sprint(e.fileOf(t, a), " [{1 每周一次} {2 每月}]")
	step("正文好了", a, "done  2", first)

	v2 := e.blob(t, "第二版")
	e.exec(t, "INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, space_id, created_at) VALUES (?, '巡检.pdf', '', 'user', 1, 'space', 7, ?)", v2[:], t0)
	e.exec(t, "UPDATE space_entries SET rev = rev + 1, version = 2, file_id = (SELECT MAX(id) FROM files) WHERE id = ?", a)
	e.exec(t, "INSERT INTO space_file_versions (entry_id, version, file_id, size, created_by, created_at) VALUES (?, 2, ?, 1, 1, ?)", a, e.fileOf(t, a), t0)
	e.entriesChanged(t, a)
	if got := e.job(t, a); got != "pending  0" {
		t.Errorf("刚换版本 = %q", got)
	}
	step("新版本还没有正文，旧的先留着", a, "pending  0", first)
	e.setText(t, v2, "每天\f")
	second := fmt.Sprint(e.fileOf(t, a), " [{1 每天}]")
	step("新版本", a, "done  1", second)
	e.exec(t, "UPDATE space_entries SET rev = rev + 1, name = '新名字.pdf' WHERE id = ?", a)
	e.entriesChanged(t, a)
	if got := e.job(t, a); got != "done  1" {
		t.Errorf("只改名不用重新排队 = %q", got)
	}
	step("改名", a, "done  1", second)
	if !strings.Contains(e.es.live("im-kb")[entryKey(a)], "新名字.pdf") {
		t.Error("名字没更新")
	}

	e.exec(t, "UPDATE space_entries SET rev = rev + 1, trash_id = ? WHERE id IN (?, ?)", dir, dir, a)
	e.entriesChanged(t, dir)
	step("目录进回收站", a, "", "")
	e.exec(t, "UPDATE space_entries SET rev = rev + 1, trash_id = NULL WHERE id IN (?, ?)", dir, a)
	e.entriesChanged(t, dir)
	step("恢复", a, "done  1", second)
	e.exec(t, "DELETE FROM space_entries WHERE id = ?", a)
	e.entriesChanged(t, a)
	step("彻底删除", a, "", "")
}

func TestKBSkips(t *testing.T) {
	e := newKBEnv(t)
	add := func(name, set string) int64 {
		b := e.blob(t, name)
		if set != "" {
			e.exec(t, "UPDATE blobs SET "+set+" WHERE id = ?", b[:])
		}
		id := e.entry(t, 7, "/", name, &b)
		e.entriesChanged(t, id)
		return id
	}
	want := map[int64]string{
		add("图纸.dwg", ""):                            "skipped unsupported 0",
		add("有密码.pdf", "text_status = 'locked'"):     "skipped encrypted 0",
		add("扫描件.pdf", "text_status = 'ready'"):      "skipped no_text 0",
		add("坏的.pdf", "text_status = 'failed'"):      "failed  0 读不出文字：文件损坏、太大，或处理超时",
		add("没转成.docx", "preview_status = 'failed'"): "failed  0 读不出文字：文件损坏、太大，或处理超时",
		add("转换中.docx", "preview_status = 'queued'"): "pending  0",
		add("没有转换服务.docx", ""):                       "failed  0 没有转换成 PDF：文件太大，或没有接上转换服务",
		add("抽取中.md", "text_status = 'pending'"):     "pending  0",
		add("还没排.txt", ""):                           "pending  0",
	}
	if err := e.run(t); err != nil {
		t.Fatal(err)
	}
	for id, job := range want {
		if got := e.job(t, id); got != job {
			t.Errorf("%d = %q，应为 %q", id, got, job)
		}
	}
	if n := len(e.take(t, "file.text")); n != 1 {
		t.Errorf("补排了 %d 个抽取任务，应只有 还没排.txt 的", n)
	}
	// 抽取有了结果，不管有没有文字都通知；聊天文件不进知识库
	chat := e.blob(t, "聊天里的")
	e.setText(t, chat, "聊天正文")
	if n := len(e.take(t, QueueKB)); n != 0 {
		t.Errorf("聊天文件排了 %d 个知识库任务", n)
	}
	var blob file.BlobID
	for id, job := range want {
		if job == "skipped encrypted 0" {
			var b []byte
			if err := e.conn.QueryRow("SELECT f.blob_id FROM files f JOIN space_entries e ON e.file_id = f.id WHERE e.id = ?", id).Scan(&b); err != nil {
				t.Fatal(err)
			}
			blob = file.BlobID(b)
		}
	}
	e.take(t, QueueIndex)
	if err := TextReady(context.Background(), db.New(e.conn), blob, false); err != nil || len(e.take(t, QueueIndex)) != 0 || len(e.take(t, QueueKB)) != 1 {
		t.Errorf("没有文字时应只更新知识库：%v", err)
	}
}
