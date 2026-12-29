package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/file"
	"im/server/internal/im"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/pace"
	"im/server/internal/protocol"
	"im/server/internal/task"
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
			t.Errorf("%s = %+v", c.name, got)
		}
	}
	// 表格、英文、句号后面的重叠：每段首尾的数字和单词都是完整的，不过长，也不漏
	var table, wide, money, english strings.Builder
	for i := range 90 {
		fmt.Fprintf(&table, "%d\n阀门\nDN%d\n%d,%03d.%02d\n", i+1, 100+i, 1+i*37, i*11, i)
		fmt.Fprintf(&english, "The pressure shall not exceed %d.%d kPa for 120 minutes ", 100+i, i)
	}
	for i := range 40 { // 部门加 12 个月金额；分页以后没有行名、整页都是金额
		fmt.Fprintf(&wide, "第%d部\n", i+1)
		for j := range 12 {
			fmt.Fprintf(&wide, "%d,%03d,%03d.%02d\n", 1+i%9, (i*37+j*211)%1000, (i*101+j*13)%1000, (i+j)%100)
			fmt.Fprintf(&money, "%d,%03d.%02d\n", 10+i, (i*59+j*83)%1000, (i*7+j)%100)
		}
	}
	cn := strings.Repeat("甲", 370) + "预算为123456789012345678901234567890元，请照办" + strings.Repeat("乙", 40) + "。" + strings.Repeat("丙", 200)
	for name, text := range map[string]string{"表格": table.String() + "\f", "表格，每行 12 个金额": wide.String() + "\f", "表格，全是金额": money.String() + "\f", "英文": english.String(), "重叠": cn} {
		words := map[string]bool{}
		runs := regexp.MustCompile(`[A-Za-z0-9.,]+`)
		for _, w := range runs.FindAllString(text, -1) {
			words[w] = true
		}
		seen := map[string]bool{}
		list := split(text, strings.HasPrefix(name, "表格"))
		for i, c := range list {
			if n := utf8.RuneCountInString(c.Text); n > chunkSize || n < 200 && i < len(list)-1 {
				t.Errorf("%s第 %d 段有 %d 个字", name, i+1, n)
			}
			for _, w := range runs.FindAllString(c.Text, -1) {
				if seen[w] = true; !words[w] {
					t.Errorf("%s第 %d 段里有残缺的 %q", name, i+1, w)
				}
			}
		}
		if len(list) < 2 || len(seen) < len(words) {
			t.Errorf("%s切成 %d 段，%d 个词只剩 %d 个", name, len(list), len(words), len(seen))
		}
	}
	csv := strings.Repeat("100,200,300,", 100) // 整行都像千分位的，切在逗号旁边
	for i, c := range split(csv, false) {
		if s := strings.Trim(c.Text, ","); len(s)%4 != 3 || !strings.Contains(csv, ","+s[:3]+",") && i > 0 {
			t.Errorf("CSV 第 %d 段 = %q", i+1, c.Text)
		}
	}
	english.Reset()
	english.WriteString(strings.Repeat("word ", 90) + "end. " + strings.Repeat("next ", 60))
	if got := split(english.String(), false); len(got) != 2 || !strings.HasSuffix(got[0].Text, "end.") {
		t.Errorf("英文句子 = %+v", got)
	}
	pace.Linear(t, "一长串逗号", 1<<18, func(n int) {
		if got := len(split(strings.Repeat(",", n), false)); got < n/chunkSize {
			t.Errorf("%d 个逗号切成 %d 段", n, got)
		}
	})
	if n := len(split(strings.Repeat("一\f", chunksMax+5), false)); n != chunksMax {
		t.Errorf("片段 %d 个，应封顶", n)
	}
}

func TestWholeCut(t *testing.T) {
	for _, c := range []struct {
		text string
		n    int
		want string
	}{
		{"短的", 5, "短的"},
		{"没有数字的照长度截", 4, "没有数字"},
		{"手机13800000000", 13, "手机13800000000"},
		{"手机13800000000，谢谢", 12, "手机"},
		{"手机138 0000 0000", 7, "手机"},
		{"卡号6222 0000 0000 0000 000", 12, "卡号"},
		{"卡号6222, 0000", 7, "卡号"},
		{"手机138–0000–1111", 10, "手机"},
		{"手机138 - 0000 - 1111", 12, "手机"},
		{"手机138   0000   1111", 13, "手机"},
		{"手机138\u200b0000－1111", 10, "手机"},
		{"邮箱zhang-san@example.com吧", 8, "邮箱"},
		{"一、甲—乙", 4, "一、甲—"},
		{"身份证110105 20000307 002 X谢谢", 20, "身份证"},
		{"身份证110105 20000307 002 X.", 21, "身份证"},
		{"138 0000 1110 — 138 0000 1111 — 138 0000 1112 — 138 0000 1113 — 138 0000 1114 — 138 0000 1115", 73, "138 0000 1110 — 138 0000 1111 — 138 0000 1112 — 138 0000 1113 — "},
		{strings.Repeat("6222 0200 0000 0000\n", 5), 75, strings.Repeat("6222 0200 0000 0000\n", 3)},
		{strings.Repeat("138 0000 1111, ", 6), 82, strings.Repeat("138 0000 1111, ", 5)},
		{strings.Repeat("138 0000 1111,", 6), 77, strings.Repeat("138 0000 1111,", 5)},
		{strings.Repeat("138—0000—1111 ", 6), 80, strings.Repeat("138—0000—1111 ", 5)},
		{"价格100    200", 7, "价格100  "},
		{"邮箱zhang.san@example.com吧", 12, "邮箱"},
		{"地址10.0.0.12上", 7, "地址"},
		{"共12,000.50元", 5, "共"},
		{"1 2 3 4 5 6 7 8 9 10", 5, ""},
		{strings.Repeat("甲", 30) + strings.Repeat("123 ", 30), 92, strings.Repeat("甲", 30) + strings.Repeat("123 ", 15)},
		{strings.Repeat("1,853,670.58 ", 30), 203, strings.Repeat("1,853,670.58 ", 15)},
		{strings.Repeat("1234,306,100,", 12), 113, strings.Repeat("1234,306,100,", 8)},
		{"A" + strings.Repeat("9", 99), 80, "A" + strings.Repeat("9", 79)},
	} {
		r := []rune(c.text)
		if got := string(r[:WholeCut(r, c.n)]); got != c.want {
			t.Errorf("%s 截到 %d 字 = %q，应为 %q", c.text, c.n, got, c.want)
		}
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
	step("新版本还没有正文，旧的先删掉", a, "pending  0", "")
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
	const noPDF = "没有转换成 PDF：文件太大、转换失败或超时，或没有接上转换服务"
	want := map[int64]string{
		add("图纸.dwg", ""):                                                      "skipped unsupported 0",
		add("有密码.pdf", "text_status = 'locked'"):                               "skipped encrypted 0",
		add("扫描件.pdf", "text_status = 'ready'"):                                "skipped no_text 0",
		add("坏的.pdf", "text_status = 'failed'"):                                "failed  0 读不出文字：文件损坏、太大，或处理超时",
		add("没转成.docx", "preview_status = 'failed'"):                           "failed  0 " + noPDF,
		add("转换超时.docx", "preview_status = 'timeout'"):                         "failed  0 " + noPDF,
		add("转好没抽.docx", "preview_status = 'ready', preview_blob_id = id"):     "pending  0",
		add("改了扩展名.docx", "text_status = 'failed', preview_status = 'queued'"): "pending  0",
		add("转换中.docx", "preview_status = 'queued'"):                           "pending  0",
		add("没有转换服务.docx", ""):                                                 "failed  0 " + noPDF,
		add("抽取中.md", "text_status = 'pending'"):                               "pending  0",
		add("还没排.txt", ""):                                                     "pending  0",
	}
	if err := e.run(t); err != nil {
		t.Fatal(err)
	}
	for id, job := range want {
		if got := e.job(t, id); got != job {
			t.Errorf("%d = %q，应为 %q", id, got, job)
		}
	}
	if n := len(e.take(t, "file.text_slow")); n != 2 {
		t.Errorf("补排了 %d 个抽取任务，应只有 转好没抽.docx 和 还没排.txt 的", n)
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
	e.take(t, QueueText)
	if err := TextReady(context.Background(), db.New(e.conn), blob, false); err != nil || len(e.take(t, QueueText)) != 0 || len(e.take(t, QueueKB)) != 1 {
		t.Errorf("没有文字时应只更新知识库：%v", err)
	}
}

func TestKBFailures(t *testing.T) {
	ctx := context.Background()
	e := newKBEnv(t)
	good, bad := e.blob(t, "好的"), e.blob(t, "坏的")
	a, b := e.entry(t, 7, "/", "好的.txt", &good), e.entry(t, 7, "/", "坏的.txt", &bad)
	e.entriesChanged(t, a, b)
	e.setText(t, good, "照常")
	e.setText(t, bad, "写不进去")
	e.es.down = true
	tasks := e.take(t, QueueKB)
	if _, err := e.in.handleKB(ctx, tasks); !errors.Is(err, es.ErrUnavailable) || e.job(t, a) != "pending  0" {
		t.Errorf("Elasticsearch 停着时 = %v，%s", err, e.job(t, a))
	}
	e.es.down, e.es.reject = false, "写不进去"
	errs, err := e.in.handleKB(ctx, tasks)
	if err != nil || errs[0] == nil || errs[1] != nil || errs[2] == nil {
		t.Errorf("结果 = %v，%v；只有带坏文件的两个任务失败", errs, err)
	}
	if e.job(t, a) != "done  1" || e.job(t, b) != "failed  0 写入索引时出错，原因见 im-worker 的日志" {
		t.Errorf("状态 = %q、%q", e.job(t, a), e.job(t, b))
	}

	// 晚到的旧状态不会盖掉新的；同一状态再写一次，时间不变
	q := db.New(e.conn)
	at := func() (queued, updated time.Time) {
		if err := e.conn.QueryRow("SELECT queued_at, updated_at FROM ai_index_jobs WHERE entry_id = ?", a).Scan(&queued, &updated); err != nil {
			t.Fatal(err)
		}
		return queued, updated
	}
	queued, updated := at()
	row := db.SaveIndexJobParams{EntryID: a, SpaceID: 7, FileID: e.fileOf(t, a), Version: 1, Status: "pending", QueuedAt: t0, UpdatedAt: t0}
	if err := q.SaveIndexJob(ctx, row); err != nil || e.job(t, a) != "done  1" {
		t.Errorf("旧状态盖掉了新的：%s，%v", e.job(t, a), err)
	}
	row.Version, row.Status, row.Chunks = 2, "done", 3
	if err := q.SaveIndexJob(ctx, row); err != nil || e.job(t, a) != "done  3" {
		t.Errorf("再写一次 = %s，%v", e.job(t, a), err)
	}
	if q2, u2 := at(); !q2.Equal(queued) || !u2.Equal(updated) {
		t.Errorf("时间变了：%v %v → %v %v", queued, updated, q2, u2)
	}
	row.Status = "pending"
	if err := q.SaveIndexJob(ctx, row); err != nil {
		t.Fatal(err)
	}
	if q2, u2 := at(); !q2.Equal(t0) || !u2.Equal(t0) {
		t.Errorf("重新排队的时间 = %v %v", q2, u2)
	}

	for _, payload := range []string{`{}`, `{"blob":"xyz"}`, `{"blob":"0a"}`} {
		errs, err := e.in.handleKB(ctx, []*task.Task{{Kind: KindKB.Name, Payload: json.RawMessage(payload)}})
		if err != nil || errs[0] == nil {
			t.Errorf("%s = %v，%v；应记为失败", payload, errs, err)
		}
	}
	for payload, want := range map[string]string{`{"blob":"0a"}`: "blob 0a", `{"entries":[5]}`: "目录项 5", `{"entries":[5,6]}`: "2 个目录项"} {
		if got := KindKB.Summary([]byte(payload)); got != want {
			t.Errorf("任务说明 %s = %q", payload, got)
		}
	}
}

// 重建：片段和状态都补齐，新索引换上去；没有正文的也记下状态。
func TestKBReindex(t *testing.T) {
	e := newKBEnv(t)
	txt, none := e.blob(t, "txt"), e.blob(t, "dwg")
	a, b := e.entry(t, 7, "/", "a.txt", &txt), e.entry(t, 7, "/", "b.dwg", &none)
	bad := e.blob(t, "坏的")
	var last int64
	for range 120 { // 失败的不到 1% 才切换
		last = e.entry(t, 7, "/", "c.txt", &txt)
	}
	c := e.entry(t, 7, "/", "坏的.txt", &bad)
	e.setText(t, txt, "巡检安排")
	e.setText(t, bad, "写不进去")
	e.es.reject = "写不进去"
	gone := e.entry(t, 7, "/", "删了.txt", &txt)
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", gone)
	e.tasks(t) // 任务都丢了
	if res, err := e.runReindex(t); err != nil || !res.Partial {
		t.Fatalf("重建 = %+v，%v", res, err)
	}
	doc := fmt.Sprint(e.fileOf(t, last), " [{0 巡检安排}]")
	if got := e.indexed(t, last); got != doc || e.job(t, last) != "done  1" || e.job(t, a) != "done  1" {
		t.Errorf("重建后 = %q，%q", got, e.job(t, last))
	}
	if e.job(t, b) != "skipped unsupported 0" || e.job(t, c) != "failed  0 重建时没写进索引，原因见 im-worker 的日志" || e.job(t, gone) != "" || e.indexed(t, gone) != "" {
		t.Errorf("其余 = %q，%q，%q", e.job(t, b), e.job(t, c), e.job(t, gone))
	}
	if l := e.layout(t, kb); l.live[allPeriod] != "im-kb-all-r1" || len(l.building) != 0 {
		t.Errorf("重建后的索引 = %+v", l)
	}
}

// 重建途中删除、进回收站的文件，和以前残留的，都不留状态；有的没写成、又整批重试成功的，记为已入库；进度按文件数算。
func TestKBRebuildMeanwhile(t *testing.T) {
	e := newKBEnv(t)
	e.x.grace = 0
	txt := e.blob(t, "txt")
	e.setText(t, txt, "巡检安排")
	ids := make([]int64, 5)
	for i := range ids {
		ids[i] = e.entry(t, 7, "/", "a.txt", &txt)
	}
	e.entriesChanged(t, ids...)
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", ids[4])
	e.exec(t, "INSERT INTO job_runs (id, kind, `trigger`, status, started_at, stats) VALUES (1, 'ai_kb_rebuild', 'manual', 'running', NOW(3), '{}')")
	e.es.once = []int{500, 429}
	e.es.during = func() {
		e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", ids[2])
		e.exec(t, "DELETE FROM space_entries WHERE id = ?", ids[3])
	}
	res, err := e.in.rebuildKB(context.Background(), task.NewJobRun(e.conn, 1))
	if err != nil || res.Partial {
		t.Fatalf("重建 = %+v，%v", res, err)
	}
	for i, want := range []string{"done  1", "done  1", "", "", ""} {
		if got := e.job(t, ids[i]); got != want {
			t.Errorf("第 %d 个 = %q，应为 %q", i+1, got, want)
		}
	}
	var pct int
	if err := e.conn.QueryRow("SELECT progress FROM job_runs").Scan(&pct); err != nil || pct != 99 {
		t.Errorf("进度 = %d，%v", pct, err)
	}
}

// 对账也核对状态：任务丢了、被放弃了的按现在的样子补上；确实还在等正文的、刚排上的不动。
func TestKBReconcileStates(t *testing.T) {
	ctx := context.Background()
	e := newKBEnv(t)
	var all []int64
	add := func(name, set, text string) int64 {
		b := e.blob(t, name)
		if set != "" {
			e.exec(t, "UPDATE blobs SET "+set+" WHERE id = ?", b[:])
		} else if text != "" {
			e.setText(t, b, text)
		}
		all = append(all, e.entry(t, 7, "/", name, &b))
		return all[len(all)-1]
	}
	dwg, scan, txt := add("图纸.dwg", "", ""), add("扫描件.pdf", "text_status = 'ready'", ""), add("a.txt", "", "巡检")
	none, old, bad := add("没有状态.dwg", "", ""), add("旧版本.dwg", "", ""), add("b.txt", "", "写不进去")
	waiting, fresh := add("转换中.docx", "preview_status = 'queued'", ""), add("刚排上.dwg", "", "")
	e.entriesChanged(t, all...)
	e.tasks(t) // 任务都丢了
	e.exec(t, "UPDATE ai_index_jobs SET queued_at = ? WHERE entry_id <> ?", noticeT0, fresh)
	e.exec(t, "UPDATE ai_index_jobs SET status = 'done', file_id = 1 WHERE entry_id = ?", old)
	e.exec(t, "DELETE FROM ai_index_jobs WHERE entry_id = ?", none)
	e.es.reject = "写不进去"
	repaired, failed, err := e.in.reconcileKB(ctx, time.Now().UTC().Add(-reconcileLag))
	if err != nil || repaired != 5 || failed != 1 {
		t.Errorf("改好 %d 个，%d 个没写进去，%v", repaired, failed, err)
	}
	for id, want := range map[int64]string{dwg: "skipped unsupported 0", scan: "skipped no_text 0", txt: "done  1", none: "skipped unsupported 0", old: "skipped unsupported 0",
		bad: "failed  0 写入索引时出错，原因见 im-worker 的日志", waiting: "pending  0", fresh: "pending  0"} {
		if got := e.job(t, id); got != want {
			t.Errorf("%d = %q，应为 %q", id, got, want)
		}
	}
	if e.indexed(t, txt) == "" {
		t.Error("没有写进索引")
	}
	e.exec(t, "UPDATE ai_index_jobs SET status = 'pending', queued_at = ? WHERE entry_id = ?", noticeT0, dwg)
	if e.runReconcile(t); e.job(t, dwg) != "skipped unsupported 0" {
		t.Errorf("整个对账以后 = %q", e.job(t, dwg))
	}
}

// 差得再多，状态没跟上的也先补好，不会又提示重建；状态是好的、索引里却没有的才提示。
func TestKBReconcileMany(t *testing.T) {
	e := newKBEnv(t)
	b := e.blob(t, "巡检")
	for i := range 150 {
		e.entry(t, 7, "/", fmt.Sprintf("%d.txt", i), &b)
	}
	e.setText(t, b, "每周巡检")
	e.tasks(t) // 任务都丢了
	e.exec(t, "UPDATE ai_index_jobs SET queued_at = ?", noticeT0)
	e.exec(t, "DELETE FROM ai_index_jobs WHERE entry_id % 2 = 0")
	check := func(name, action string, repaired int64) {
		t.Helper()
		res := e.runReconcile(t)
		if it := item(t, res, "im-kb-all"); it.Action != action || it.MySQLCount != 150 || res.Stats["repaired"] != repaired {
			t.Errorf("%s = %+v，%+v", name, it, res)
		}
	}
	check("任务丢了", protocol.MonitorReconcileOK, 150)
	check("再对一次", protocol.MonitorReconcileOK, 0)
	e.es.docs["im-kb-all"], e.es.fresh = map[string]fdoc{}, nil
	check("索引丢了", protocol.MonitorReconcileReindex, 0)
}

// 知识库的索引出错：对账报错，但是别的已经对完了。
func TestKBReconcileDown(t *testing.T) {
	e := newKBEnv(t)
	e.store = im.NewStore(e.conn)
	m := e.send(t, e.group(t, 1), 1, protocol.MsgKindText, "评审")
	e.exec(t, "UPDATE messages SET created_at = ?", noticeT0)
	b := e.blob(t, "巡检")
	e.entry(t, 7, "/", "a.txt", &b)
	e.setText(t, b, "每周巡检")
	e.tasks(t) // 任务都丢了
	e.exec(t, "UPDATE ai_index_jobs SET queued_at = ?", noticeT0)
	e.es.refuse = "/im-kb/_refresh"
	if _, err := e.in.reconcile(t.Context(), &task.JobRun{}); err == nil || !strings.Contains(err.Error(), "核对知识库各文件的状态") {
		t.Errorf("对账 = %v", err)
	}
	if got := e.es.live(e.x.alias(messages)); got[m.ID.String()] == "" {
		t.Errorf("消息没有补上：%v", got)
	}
}

// 对账：应有的只有不在回收站、有正文的；缺的按目录项补，多的删掉。
func TestKBReconcile(t *testing.T) {
	ctx := context.Background()
	e := newKBEnv(t)
	dir, a, b, c := e.tree(t)
	e.tasks(t)
	e.exec(t, "UPDATE space_entries SET trash_id = id, rev = 3 WHERE id = ?", c)
	days, err := e.in.wantDays(ctx, kb, time.Time{}, noticeT0)
	if err != nil || !reflect.DeepEqual(days, map[string]tally{"2026-01-10": {total: 1}}) {
		t.Errorf("每天应有 %v，%v", days, err)
	}
	states, err := e.in.wantStates(ctx, kb, time.Time{}, noticeT0)
	if err != nil || len(states) != 1 || states[entryKey(a)].version != 2 {
		t.Errorf("应有的版本 %v，%v", states, err)
	}
	fixed := &batch{errs: make([]error, 1)}
	keys := [][]byte{[]byte(entryKey(a)), []byte(entryKey(b)), []byte(entryKey(c)), []byte(entryKey(dir + 1000))}
	if err := e.in.loadBroken(ctx, kb, fixed, map[string][]int{}, keys); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, d := range fixed.docs {
		got[d.id] = d.body != nil
	}
	if want := map[string]bool{entryKey(a): true, entryKey(b): false, entryKey(c): false, entryKey(dir + 1000): false}; !reflect.DeepEqual(got, want) {
		t.Errorf("补写 = %v，应为 %v", got, want)
	}
}

// 真的 Elasticsearch：缺的、多的、状态没跟上的一次对好，再对一次没有差异；换了版本还没有正文的不算多。
func TestKBReconcileIndex(t *testing.T) {
	e := newEnv(t)
	txt, doc, next, dwg := e.blob(t, "txt"), e.blob(t, "docx 一"), e.blob(t, "docx 二"), e.blob(t, "dwg")
	a, c := e.entry(t, 7, "/", "a.txt", &txt), e.entry(t, 7, "/", "c.docx", &doc)
	e.setText(t, txt, "每周巡检")
	e.setText(t, doc, "第一版")
	if err := e.run(t); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE blobs SET preview_status = 'queued' WHERE id = ?", next[:])
	e.exec(t, "INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, space_id, created_at) VALUES (?, 'c.docx', '', 'user', 1, 'space', 7, ?)", next[:], t0)
	e.exec(t, "UPDATE space_entries SET rev = rev + 1, version = 2, file_id = (SELECT MAX(id) FROM files) WHERE id = ?", c)
	e.entriesChanged(t, c)
	if err := e.run(t); err != nil || e.job(t, c) != "pending  0" {
		t.Fatalf("换了版本 = %v，%s", err, e.job(t, c))
	}
	b, d := e.entry(t, 7, "/", "b.txt", &txt), e.entry(t, 7, "/", "d.dwg", &dwg)
	e.entriesChanged(t, b, d)
	e.tasks(t) // 任务都丢了
	e.exec(t, "UPDATE ai_index_jobs SET queued_at = ?", noticeT0)
	at := noticeT0.AddDate(0, 0, -1)
	for i := range 2 {
		e.x.mustWrite(t, document{family: kb, id: entryKey(int64(99990 + i)), version: 2, at: at, body: obj{"entry_id": 99990 + i, "file_id": 1, "space_id": 7, "at": at.UnixMilli(),
			"name": "多的.txt", "chunks": []chunk{{Text: "一"}, {Text: "二"}}}})
	}
	e.x.refresh(t, kb)
	index := e.x.indexName(kb, allPeriod, 0)
	if it := item(t, e.runReconcile(t), index); it.Action != protocol.MonitorReconcileRepaired || it.MySQLCount != 2 || it.ESCount != 4 || it.Missing != 0 || it.Extra != 2 { // b.txt 比较以前就补好了
		t.Errorf("对账 = %+v", it)
	}
	if e.job(t, a) != "done  1" || e.job(t, b) != "done  1" || e.job(t, c) != "pending  0" || e.job(t, d) != "skipped unsupported 0" || e.source(t, kb, entryKey(b)) == nil {
		t.Errorf("状态 = %q %q %q %q", e.job(t, a), e.job(t, b), e.job(t, c), e.job(t, d))
	}
	res := e.runReconcile(t)
	if it := item(t, res, index); it.Action != protocol.MonitorReconcileOK || it.ESCount != 2 || res.Stats["repaired"] != int64(0) {
		t.Errorf("再对一次 = %+v，%+v", it, res)
	}
}

// 真的 Elasticsearch：映射和分词能用，内容按文件一份。
func TestKBElasticsearch(t *testing.T) {
	e := newEnv(t)
	pdf := e.blob(t, "pdf")
	a := e.entry(t, 7, "/", "锅炉房巡检.pdf", &pdf)
	e.setText(t, pdf, "每周巡检一次。\f第二页\f")
	if err := e.run(t); err != nil {
		t.Fatal(err)
	}
	e.x.refresh(t, kb)
	d := e.source(t, kb, entryKey(a))
	if d == nil || d["file_id"] != float64(e.fileOf(t, a)) || len(d["chunks"].([]any)) != 2 {
		t.Errorf("文档 = %v", d)
	}
	var res struct {
		Tokens []struct{ Token string }
	}
	if err := e.x.es.Do(context.Background(), "POST", "/"+e.x.indexName(kb, allPeriod, 0)+"/_analyze", obj{"analyzer": "kb", "text": "锅炉房是怎么巡检的"}, &res); err != nil {
		t.Fatal(err)
	}
	var words []string
	for _, w := range res.Tokens {
		words = append(words, w.Token)
	}
	if s := strings.Join(words, " "); !strings.Contains(s, "锅炉") || !strings.Contains(s, "巡检") || strings.Contains(" "+s+" ", " 怎么 ") || strings.Contains(" "+s+" ", " 的 ") {
		t.Errorf("分词 = %s", s)
	}
}
