package file

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/gotenberg"
	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// officeEnv 是接了假 Gotenberg 的环境：handle 决定它怎么回应，names 记下收到的文件名。
type officeEnv struct {
	*env
	conv   int64
	handle http.HandlerFunc
	names  []string
}

func newOfficeEnv(t *testing.T) *officeEnv {
	e := &officeEnv{env: newEnv(t)}
	e.conv = e.group(t, map[int64]string{1: "active"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, h, err := r.FormFile("files")
		if err != nil {
			t.Error(err)
			return
		}
		e.names = append(e.names, h.Filename)
		e.handle(w, r)
	}))
	t.Cleanup(srv.Close)
	e.svc.office = gotenberg.New(srv.URL)
	return e
}

// upload 以 1 号用户上传一个聊天文件，返回文件 ID 和 blob ID。
func (e *officeEnv) upload(t *testing.T, name string, data []byte) (int64, BlobID) {
	t.Helper()
	ctx := context.Background()
	up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: name, Size: int64(len(data)),
		SHA256: hexSum(data), Purpose: "chat", ConvID: e.conv})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.put(1, up, data, 0); err != nil {
		t.Fatal(err)
	}
	done, err := e.svc.CompleteUpload(ctx, 1, up.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	return done.File.ID, e.blobOf(t, done.File.ID)
}

func (e *env) blobOf(t *testing.T, file int64) (id BlobID) {
	t.Helper()
	var b []byte
	if err := e.conn.QueryRow("SELECT blob_id FROM files WHERE id = ?", file).Scan(&b); err != nil {
		t.Fatal(err)
	}
	copy(id[:], b)
	return id
}

// inTask 像任务框架那样执行 fn：返回错误时回滚事务，否则提交。
func (e *env) inTask(fn func(begin func() (*sql.Tx, error)) error) error {
	var tx *sql.Tx
	err := fn(func() (*sql.Tx, error) {
		var err error
		tx, err = e.conn.Begin()
		return tx, err
	})
	if tx != nil && err != nil {
		return errors.Join(err, tx.Rollback())
	} else if tx != nil {
		return tx.Commit()
	}
	return err
}

func (e *env) convertOnce(id BlobID, ext string, attempts int) error {
	return e.inTask(func(begin func() (*sql.Tx, error)) error {
		return e.svc.convertOffice(context.Background(), id, officeJob{Ext: ext}, attempts, false, begin)
	})
}

func (e *env) tasks(kind string) (n int) {
	_ = e.conn.QueryRow("SELECT COUNT(*) FROM outbox WHERE kind = ?", kind).Scan(&n)
	return n
}

func respond(code int, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write(body)
	}
}

// 验收：Office 文件上传后自动排队，转成 PDF 后可以预览，正文从 PDF 里抽取；同一内容只转换一次。
func TestOfficePreview(t *testing.T) {
	e := newOfficeEnv(t)
	ctx := context.Background()
	h := e.router()
	pdf := makePDF("Converted report")
	url := func(id int64) string { return "/api/v1/files/" + strconv.FormatInt(id, 10) }
	state := func(id int64, want string) {
		t.Helper()
		if w := do(t, h, "GET", url(id)+"/preview", nil, nil); w.Code != 200 || w.Body.String() != want {
			t.Errorf("预览状态 = %d %s，应为 %s", w.Code, w.Body, want)
		}
		if w := do(t, h, "GET", url(id), nil, nil); !strings.Contains(w.Body.String(), `"preview":`+want) {
			t.Errorf("文件对象 = %s，应含 %s", w.Body, want)
		}
	}

	id, blob := e.upload(t, "方案.docx", []byte("PK\x03\x04 方案"))
	copyID, _ := e.upload(t, "方案副本.docx", []byte("PK\x03\x04 方案"))
	if e.tasks("file.preview") != 1 || e.tasks("file.extract_text") != 0 {
		t.Fatalf("任务 = %d, %d", e.tasks("file.preview"), e.tasks("file.extract_text"))
	}
	state(id, `{"kind":"office","status":"queued"}`)
	if w := do(t, h, "GET", url(id)+"/preview/content", nil, nil); w.Code != 409 || !strings.Contains(w.Body.String(), `"status":"queued"`) {
		t.Errorf("还在排队 = %d %s", w.Code, w.Body)
	}
	e.handle = func(w http.ResponseWriter, _ *http.Request) {
		state(id, `{"kind":"office","status":"converting"}`)
		_, _ = w.Write(pdf)
	}
	for range 2 { // 重复投递无害
		if err := e.convertOnce(blob, "docx", 0); err != nil {
			t.Fatal(err)
		}
	}
	ready := `{"kind":"office","status":"ready","content_type":"application/pdf"}`
	state(id, ready)
	state(copyID, ready)
	if len(e.names) != 1 || e.names[0] != "document.docx" {
		t.Errorf("发给 Gotenberg 的 = %q", e.names)
	}
	w := do(t, h, "GET", url(copyID)+"/preview/content", nil, nil)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), pdf) || w.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("预览内容 = %d %v", w.Code, w.Header())
	}
	if w := do(t, h, "GET", url(id)+"/preview/content", nil, map[string]string{"Range": "bytes=0-4"}); w.Code != 206 || w.Body.String() != "%PDF-" {
		t.Errorf("区间 = %d %q", w.Code, w.Body)
	}
	for _, p := range []string{"/preview", "/preview/content"} {
		if w := do(t, h, "GET", url(id)+p, nil, map[string]string{"X-User": "2"}); w.Code != 404 {
			t.Errorf("不是成员 %s = %d", p, w.Code)
		}
	}

	// 转换后安排的正文抽取读的是 PDF
	if e.tasks("file.extract_text") != 1 {
		t.Fatalf("正文任务 = %d 个", e.tasks("file.extract_text"))
	}
	var text string
	e.svc.onText = func(_ context.Context, _ *db.Queries, got BlobID, found bool) error {
		if got != blob || !found {
			t.Errorf("正文抽好的 blob = %s", got)
		}
		return nil
	}
	if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
		return e.svc.extractText(ctx, blob, textJob{PDF: true, Preview: true}, begin)
	}); err != nil {
		t.Fatal(err)
	}
	var tid, wrapped []byte
	var size int64
	if err := e.conn.QueryRow("SELECT t.id, t.dek_wrapped, t.size FROM blobs b JOIN blobs t ON t.id = b.text_blob_id WHERE b.id = ?", blob[:]).
		Scan(&tid, &wrapped, &size); err != nil {
		t.Fatal(err)
	}
	if text, _ = e.svc.ReadText(BlobID(tid), wrapped, size); !strings.Contains(text, "Converted report") {
		t.Errorf("正文 = %q", text)
	}
}

// 文档本身的问题、超时、有密码的记为失败；连不上时退回排队，由任务框架重试。
func TestOfficeFailures(t *testing.T) {
	e := newOfficeEnv(t)
	status := func(id BlobID) (st string) {
		_ = e.conn.QueryRow("SELECT preview_status FROM blobs WHERE id = ?", id[:]).Scan(&st)
		return st
	}
	told := 0
	text := func(id BlobID, want string) { // 没转成的也没有正文，每个都要通知一次
		t.Helper()
		var st string
		if _ = e.conn.QueryRow("SELECT text_status FROM blobs WHERE id = ?", id[:]).Scan(&st); st != want || told != 1 {
			t.Errorf("正文 = %s，通知了 %d 次；应为 %s", st, told, want)
		}
		told = 0
	}
	e.svc.onText = func(_ context.Context, _ *db.Queries, _ BlobID, found bool) error {
		if told++; found {
			t.Error("没转成的说有正文")
		}
		return nil
	}
	reason := func(file int64) string {
		p, err := e.svc.Preview(context.Background(), 1, file)
		if err != nil {
			t.Fatal(err)
		}
		return p.Status + " " + p.Reason
	}

	id, blob := e.upload(t, "加密.xlsx", []byte("加了密码"))
	e.handle = respond(400, []byte("password-protected"))
	if err := e.convertOnce(blob, "xlsx", 0); err != nil || reason(id) != "failed convert_failed" {
		t.Errorf("加密的 = %v, %s", err, reason(id))
	}
	text(blob, TextFailed)
	if w := do(t, e.router(), "GET", "/api/v1/files/"+strconv.FormatInt(id, 10)+"/preview/content", nil, nil); w.Code != 409 ||
		!strings.Contains(w.Body.String(), `"reason":"convert_failed"`) {
		t.Errorf("失败后取内容 = %d %s", w.Code, w.Body)
	}

	id, blob = e.upload(t, "让它崩溃.pptx", []byte("崩溃"))
	e.handle = respond(500, nil)
	for n := range officeAttempts - 1 {
		if err := e.convertOnce(blob, "pptx", n); err == nil || status(blob) != "queued" {
			t.Errorf("第 %d 次 500 = %v, %s", n+1, err, status(blob))
		}
	}
	if err := e.convertOnce(blob, "pptx", officeAttempts-1); err != nil || reason(id) != "failed convert_failed" {
		t.Errorf("一直 500 = %v, %s", err, reason(id))
	}
	text(blob, TextFailed)

	// 加了密码的 docx 是 OLE 文件；扩展名写错的旧格式也是，没有密码。
	secret := slices.Concat([]byte(oleMagic), make([]byte, 100<<10), lockedName)
	e.handle = respond(400, []byte("password-protected"))
	id, blob = e.upload(t, "有密码.docx", secret)
	if err := e.convertOnce(blob, "docx", 0); err != nil || reason(id) != "failed convert_failed" {
		t.Errorf("有密码 = %v, %s", err, reason(id))
	}
	text(blob, TextLocked)
	id, blob = e.upload(t, "坏的旧格式.docx", []byte(oleMagic+"坏的"))
	if err := e.convertOnce(blob, "docx", 0); err != nil || reason(id) != "failed convert_failed" {
		t.Errorf("坏的旧格式 = %v, %s", err, reason(id))
	}
	text(blob, TextFailed)
	e.handle = respond(200, makePDF("ok"))
	for i, data := range [][]byte{[]byte(oleMagic + "旧格式"), append(secret, "不用密码就能打开"...)} {
		id, blob = e.upload(t, fmt.Sprint("能转换", i, ".xlsx"), data)
		if err := e.convertOnce(blob, "xlsx", 0); err != nil || reason(id) != "ready " || e.tasks("file.extract_text") != i+1 {
			t.Errorf("能转换的第 %d 个 = %v, %s", i+1, err, reason(id))
		}
	}

	id, blob = e.upload(t, "很慢.doc", []byte("很慢"))
	real := e.svc.office
	e.svc.office = failConverter{gotenberg.ErrTimeout}
	if err := e.convertOnce(blob, "doc", 0); err != nil || reason(id) != "failed convert_timeout" {
		t.Errorf("超时 = %v, %s", err, reason(id))
	}
	text(blob, TextFailed)
	if n := e.tasks("file.extract_text"); n != 2 {
		t.Errorf("失败的不抽取正文，任务 %d 个", n)
	}

	_, blob = e.upload(t, "连不上.doc", []byte("连不上"))
	e.svc.office = gotenberg.New("http://127.0.0.1:1")
	if err := e.convertOnce(blob, "doc", 9); err == nil || status(blob) != "queued" {
		t.Errorf("连不上 = %v, %s", err, status(blob))
	}
	e.svc.office = real
	e.handle = respond(200, makePDF("ok"))
	if err := e.convertOnce(blob, "doc", 1); err != nil || status(blob) != "ready" {
		t.Errorf("恢复后 = %v, %s", err, status(blob))
	}
	if err := e.convertOnce(NewBlobID(), "doc", 0); err != nil {
		t.Errorf("blob 已删除 = %v", err)
	}
}

type failConverter struct{ err error }

func (f failConverter) Convert(context.Context, string, int64, func(io.Writer) error, func(io.Reader) error) error {
	return f.err
}

// bucket 按限额给每个对象计数，不补充。
type bucket map[string]int

func (b bucket) Allow(_ context.Context, name, subject string, lim kv.Limit, _ time.Time) (bool, time.Duration, error) {
	b[name+" "+subject]++
	return b[name+" "+subject] <= lim.Count, time.Minute, nil
}

// 同一个人 10 分钟里排得太多时进慢队列，别人的仍走快队列；内容已经排过的不计。从慢队列转出来的 PDF，正文也在慢队列里抽取。
func TestSlowLane(t *testing.T) {
	e := newOfficeEnv(t)
	ctx := context.Background()
	used := bucket{}
	e.svc.limiter = used
	lanes := func() string {
		return fmt.Sprint(e.tasks("file.extract_text"), e.tasks("file.extract_text_slow"), e.tasks("file.preview"), e.tasks("file.preview_slow"))
	}
	for i := range limitDerived.Count - 1 {
		e.upload(t, fmt.Sprintf("%d.txt", i), fmt.Append(nil, "正文", i))
	}
	e.upload(t, "再传一次.txt", []byte("正文0"))
	e.upload(t, "照片.png", []byte("不抽取"))
	e.upload(t, "第二十个.docx", []byte("PK\x03\x04 1"))
	if got := lanes(); got != "19 0 1 0" || used["file.derived 1"] != limitDerived.Count {
		t.Fatalf("没超出时 = %s，计数 %v", got, used)
	}
	e.upload(t, "超出的.txt", []byte("超出"))
	_, slow := e.upload(t, "超出的.docx", []byte("PK\x03\x04 2"))
	if got := lanes(); got != "19 1 1 1" {
		t.Errorf("超出以后 = %s", got)
	}
	queue := func(name, who string) {
		t.Helper()
		id := e.blobOf(t, e.file(t, 1, "chat", e.conv, []byte(name+who)))
		if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
			tx, err := begin()
			if err != nil {
				return err
			}
			return e.svc.queueBlob(ctx, e.svc.q.WithTx(tx), id, name, e.svc.laneOf(ctx, who))
		}); err != nil {
			t.Fatal(err)
		}
	}
	queue("别人的.txt", byUser(2))
	queue("应用的.docx", byApp(1))
	if got := lanes(); got != "20 1 2 1" {
		t.Errorf("别人的 = %s", got)
	}
	e.handle = respond(200, makePDF("slow"))
	if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
		return e.svc.convertOffice(ctx, slow, officeJob{Ext: "docx"}, 0, true, begin)
	}); err != nil {
		t.Fatal(err)
	}
	if got := lanes(); got != "20 2 2 1" {
		t.Errorf("慢队列转好以后 = %s", got)
	}
	// 预览时补排的算在请求的人头上。
	office := e.svc.office
	e.svc.office = nil
	old, _ := e.upload(t, "以前上传的.pptx", []byte("PK\x03\x04 3"))
	e.svc.office = office
	delete(used, "file.derived 1")
	if _, err := e.svc.Preview(ctx, 1, old); err != nil || lanes() != "20 2 3 1" || used["file.derived 1"] != 1 {
		t.Errorf("预览时补排 = %s，%v，计数 %v", lanes(), err, used)
	}
	// 缩略图另外算：前 60 张走快队列，别人的不受影响。
	for i := range limitThumbs.Count {
		queue(fmt.Sprintf("%d.png", i), byUser(1))
	}
	if a, b := e.tasks("file.thumbnail"), e.tasks("file.thumbnail_slow"); a != limitThumbs.Count || b != 1 {
		t.Errorf("加上前面的共 61 张图 = 快 %d、慢 %d", a, b)
	}
	queue("别人的.png", byUser(2))
	if a, b := e.tasks("file.thumbnail"), e.tasks("file.thumbnail_slow"); a != limitThumbs.Count+1 || b != 1 {
		t.Errorf("别人的图 = 快 %d、慢 %d", a, b)
	}
	reg := task.NewRegistry()
	e.svc.RegisterTasks(reg)
	for _, k := range []task.Kind{KindExtractTextSlow, KindPreviewSlow, KindThumbnailSlow} {
		if s := k.Summary([]byte(`{"blob":"ab"}`)); s != "blob ab" || k.Name == KindExtractText.Name || k.Name == KindPreview.Name {
			t.Errorf("任务 %s 的说明 = %q", k.Name, s)
		}
	}
}

// holdConverter 转换时停住，直到 release。
type holdConverter struct {
	began, release chan struct{}
}

func (h holdConverter) Convert(ctx context.Context, _ string, _ int64, _ func(io.Writer) error, read func(io.Reader) error) error {
	select {
	case h.began <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-h.release:
		return read(strings.NewReader("%PDF"))
	case <-ctx.Done():
		return ctx.Err()
	}
}

// 快慢两条队列合起来一次也只转一个：后一个在轮到以前仍是排队中，任务到期就放弃等待。
func TestOfficeOneAtATime(t *testing.T) {
	e := newOfficeEnv(t)
	hold := holdConverter{make(chan struct{}), make(chan struct{})}
	e.svc.office = hold
	_, a := e.upload(t, "a.docx", []byte("PK\x03\x04 a"))
	_, b := e.upload(t, "b.docx", []byte("PK\x03\x04 b"))
	status := func(id BlobID) (s string) {
		_ = e.conn.QueryRow("SELECT preview_status FROM blobs WHERE id = ?", id[:]).Scan(&s)
		return s
	}
	done := make(chan error, 2)
	run := func(ctx context.Context, id BlobID, slow bool) {
		done <- e.inTask(func(begin func() (*sql.Tx, error)) error {
			return e.svc.convertOffice(ctx, id, officeJob{Ext: "docx"}, 0, slow, begin)
		})
	}
	go run(context.Background(), a, true)
	<-hold.began
	short, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	run(short, b, false)
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) || status(a) != "converting" || status(b) != "queued" {
		t.Errorf("等到期 = %v，%s %s", err, status(a), status(b))
	}
	stop := make(chan struct{})
	close(stop)
	run(task.WithStop(context.Background(), stop), b, false)
	if err := <-done; !errors.Is(err, task.ErrStopped) || status(b) != "queued" {
		t.Errorf("等的时候 im-worker 要停 = %v，%s", err, status(b))
	}
	go run(context.Background(), b, false)
	select {
	case <-hold.began:
		t.Fatal("同时转了两个")
	case <-time.After(200 * time.Millisecond):
	}
	hold.release <- struct{}{}
	if err := <-done; err != nil {
		t.Error(err)
	}
	<-hold.began
	hold.release <- struct{}{}
	if err := <-done; err != nil || status(a) != "ready" || status(b) != "ready" {
		t.Errorf("都转完 = %v，%s %s", err, status(a), status(b))
	}
	_, c := e.upload(t, "c.docx", []byte("PK\x03\x04 c"))
	for range 20 { // 位置空着也不再开始新的；开始了的话会卡在 hold.began
		few, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		run(task.WithStop(few, stop), c, false)
		cancel()
		if err := <-done; !errors.Is(err, task.ErrStopped) || status(c) != "queued" {
			t.Fatalf("位置空着、要停 = %v，%s", err, status(c))
		}
	}
}

// slowConverter 转一个要两分钟（假时钟），按开始的先后记下是谁的。
type slowConverter struct {
	now   *time.Time
	order []string
	err   error
}

func (c *slowConverter) Convert(_ context.Context, _ string, _ int64, write func(io.Writer) error, read func(io.Reader) error) error {
	var b strings.Builder
	if err := write(&b); err != nil {
		return err
	}
	*c.now, c.order = c.now.Add(2*time.Minute), append(c.order, strings.Fields(b.String())[1])
	return cmp.Or(c.err, read(strings.NewReader("%PDF")))
}

// deadKV 连不上。
type deadKV struct{ memKV }

func (deadKV) Get(context.Context, string) (string, bool, error) {
	return "", false, errors.New("连不上")
}

// 同一个人转换用掉的时间太多以后，已经在快队列里的也让出来，别人的很快轮到；转失败的也算时间。
func TestOfficeShare(t *testing.T) {
	e := newOfficeEnv(t)
	kvs := memKV{}
	conv := &slowConverter{now: &e.now}
	e.svc.kv, e.svc.office = kvs, conv
	queue := func(who string, i int) {
		t.Helper()
		id := e.blobOf(t, e.file(t, 1, "chat", e.conv, fmt.Appendf(nil, "PK\x03\x04 %s %d", who, i)))
		if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
			tx, err := begin()
			if err != nil {
				return err
			}
			return e.svc.queueOffice(t.Context(), e.svc.q.WithTx(tx), id, "表格.xlsx", e.svc.laneOf(t.Context(), who))
		}); err != nil {
			t.Fatal(err)
		}
	}
	next := map[string]int64{}
	// work 让一条队列往下做，直到转了一个或者没有了。
	work := func(kind string) {
		t.Helper()
		for n := len(conv.order); len(conv.order) == n; {
			var id int64
			var raw []byte
			err := e.conn.QueryRow("SELECT id, payload FROM outbox WHERE kind = ? AND id > ? ORDER BY id LIMIT 1", kind, next[kind]).Scan(&id, &raw)
			if errors.Is(err, sql.ErrNoRows) {
				return
			}
			var job officeJob
			if err := errors.Join(err, json.Unmarshal(raw, &job)); err != nil {
				t.Fatal(err)
			}
			next[kind] = id
			blob, _ := hex.DecodeString(job.Blob)
			if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
				return e.svc.convertOffice(t.Context(), BlobID(blob), job, 0, kind == KindPreviewSlow.Name, begin)
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range 20 {
		queue("甲", i)
	}
	queue("乙", 0)
	for len(conv.order) < 21 {
		n := len(conv.order)
		if n == 1 {
			conv.err = gotenberg.ErrTimeout
		}
		work(KindPreview.Name)
		conv.err = nil
		work(KindPreviewSlow.Name)
		if len(conv.order) == n {
			t.Fatalf("只转了 %d 个", n)
		}
	}
	if i := slices.Index(conv.order, "乙"); i > 4 {
		t.Errorf("别人的排在第 %d 个：%v", i+1, conv.order)
	}
	if n := e.tasks(KindPreviewSlow.Name); n != 17 || e.tasks(KindPreview.Name) != 21 {
		t.Errorf("让到慢队列 %d 个", n)
	}
	queue("甲", 20)
	queue("乙", 1)
	if a, b := e.tasks(KindPreview.Name), e.tasks(KindPreviewSlow.Name); a != 22 || b != 18 {
		t.Errorf("再传的 = 快 %d、慢 %d", a, b)
	}
	e.svc.kv = deadKV{kvs}
	if queue("甲", 21); e.tasks(KindPreview.Name) != 23 {
		t.Error("Redis 停着时应走快队列")
	}
}

// 转换服务出错的文档改排到慢队列以后，以前失败的次数接着算，一共最多转 3 次。
func TestOfficeShareAttempts(t *testing.T) {
	e := newOfficeEnv(t)
	conv := &slowConverter{now: &e.now, err: &gotenberg.StatusError{Status: 500}}
	e.svc.kv, e.svc.office = memKV{}, conv
	id := e.blobOf(t, e.file(t, 1, "chat", e.conv, []byte("PK\x03\x04 甲 1")))
	e.exec(t, "UPDATE blobs SET preview_status = 'queued' WHERE id = ?", id[:])
	job := officeJob{Blob: hex.EncodeToString(id[:]), Ext: "xlsx", Who: "甲"}
	try := func(attempts int, slow bool) error {
		return e.inTask(func(begin func() (*sql.Tx, error)) error {
			return e.svc.convertOffice(t.Context(), id, job, attempts, slow, begin)
		})
	}
	for i := range 2 {
		if err := try(i, false); err == nil {
			t.Fatalf("第 %d 次应当重试", i+1)
		}
	}
	e.svc.addOfficeUsed(t.Context(), "甲", 2*time.Minute) // 别的文件用掉的
	if err := try(2, false); err != nil || len(conv.order) != 2 {
		t.Fatalf("超过用时以后 = %v，转了 %d 次", err, len(conv.order))
	}
	var raw []byte
	if err := e.conn.QueryRow("SELECT payload FROM outbox WHERE kind = ?", KindPreviewSlow.Name).Scan(&raw); err != nil || json.Unmarshal(raw, &job) != nil {
		t.Fatalf("慢队列的任务 = %s %v", raw, err)
	}
	var status string
	err := try(0, true)
	if qerr := e.conn.QueryRow("SELECT preview_status FROM blobs WHERE id = ?", id[:]).Scan(&status); qerr != nil {
		t.Fatal(qerr)
	}
	if err != nil || status != protocol.FilePreviewStatusFailed || len(conv.order) != 3 {
		t.Errorf("慢队列里再失败一次 = %v，%s，一共转了 %d 次", err, status, len(conv.order))
	}
}

// 没排过的首次请求预览时补排一次；超过 100 MB 的不转换；没接 Gotenberg 时不能预览。
func TestOfficeQueue(t *testing.T) {
	e := newOfficeEnv(t)
	ctx := context.Background()
	preview := func(id int64) protocol.FilePreview {
		t.Helper()
		p, err := e.svc.Preview(ctx, 1, id)
		if err != nil {
			t.Fatal(err)
		}
		return *p
	}
	conv := e.svc.office
	e.svc.office = nil
	old, blob := e.upload(t, "以前上传的.WPS", []byte("\xd0\xcf\x11\xe0 老格式"))
	if p := preview(old); p.Status != "unsupported" || p.Reason != "type_unsupported" || e.tasks("file.preview") != 0 {
		t.Errorf("没接 Gotenberg = %+v", p)
	}
	e.svc.office = conv
	if info, err := e.svc.Info(ctx, 1, old); err != nil || info.Preview.Status != "queued" || e.tasks("file.preview") != 0 {
		t.Errorf("取文件信息不补排 = %+v, %v", info, err)
	}
	for range 2 {
		if p := preview(old); p.Status != "queued" || e.tasks("file.preview") != 1 {
			t.Errorf("补排 = %+v，任务 %d 个", p, e.tasks("file.preview"))
		}
	}
	e.handle = respond(200, makePDF("wps"))
	if err := e.convertOnce(blob, "wps", 0); err != nil || e.names[0] != "document.doc" {
		t.Errorf("WPS 老格式 = %v, %q", err, e.names)
	}
	_, blob = e.upload(t, "新表格.et", []byte("PK\x03\x04 新格式"))
	if err := e.convertOnce(blob, "et", 0); err != nil || e.names[1] != "document.xlsx" {
		t.Errorf("WPS 新格式 = %v, %q", err, e.names)
	}

	big := e.file(t, 1, "chat", e.conv, []byte("很大"))
	e.exec(t, "UPDATE files SET name = '很大.xlsx' WHERE id = ?", big)
	b := e.blobOf(t, big)
	e.exec(t, "UPDATE blobs SET size = ? WHERE id = ?", officeMaxBytes+1, b[:])
	if p := preview(big); p.Status != "unsupported" || p.Reason != "too_large" || e.tasks("file.preview") != 2 {
		t.Errorf("超过 100 MB = %+v", p)
	}
	e.exec(t, "UPDATE blobs SET size = ? WHERE id = ?", officeMaxBytes, b[:])
	if p := preview(big); p.Status != "queued" || e.tasks("file.preview") != 3 {
		t.Errorf("正好 100 MB = %+v", p)
	}
}

// 给知识库补排抽取：各种文件各走各的，同一内容只排一次；转换不了的说没排上。
func TestQueueText(t *testing.T) {
	e := newOfficeEnv(t)
	conv := e.svc.office
	for _, c := range []struct {
		name, set string
		noOffice  bool
		has, want bool
		task      string
	}{
		{"a.PDF", "", false, true, true, "file.extract_text_slow"},
		{"b.md", "", false, true, true, "file.extract_text_slow"},
		{"c.docx", fmt.Sprint("size = ", officeMaxBytes), false, true, true, "file.preview_slow"},
		{"d.docx", fmt.Sprint("size = ", officeMaxBytes+1), false, true, false, ""},
		{"e.docx", "", true, true, false, ""},
		{"f.zip", "", false, false, false, ""},
		{"g.docx", "preview_status = 'failed'", false, true, false, ""},
		{"h.docx", "preview_status = 'timeout'", false, true, false, ""},
		{"i.docx", "preview_status = 'converting'", false, true, true, ""},
		{"j.docx", "preview_status = 'ready', preview_blob_id = id", true, true, true, "file.extract_text_slow"},
		{"k.pdf", "text_status = 'failed'", false, true, false, ""},
		{"l.txt", "text_status = 'ready'", false, true, true, ""},
	} {
		if e.svc.office = conv; c.noOffice {
			e.svc.office = nil
		}
		id := e.blobOf(t, e.file(t, 1, "chat", e.conv, []byte(c.name)))
		if c.set != "" {
			e.exec(t, "UPDATE blobs SET "+c.set+" WHERE id = ?", id[:])
		}
		e.exec(t, "DELETE FROM outbox")
		for range 2 {
			if got, err := e.svc.QueueText(context.Background(), id, c.name); err != nil || got != c.want || HasText(c.name) != c.has {
				t.Errorf("%s = %v，%v", c.name, got, err)
			}
		}
		var tasks string
		if err := e.conn.QueryRow("SELECT COALESCE(GROUP_CONCAT(kind), '') FROM outbox").Scan(&tasks); err != nil || tasks != c.task {
			t.Errorf("%s 排的任务 = %q，%v", c.name, tasks, err)
		}
	}
}

// 要找的名字正好分在两次写入里也找得到。
// 扩展名写错的，改对以后要能抽出正文：当成 Office 没转成的，改成文本、PDF；当成 PDF 没抽出来的，改成 Office。
func TestRenameRetriesText(t *testing.T) {
	e := newOfficeEnv(t)
	ctx := context.Background()
	told := 0
	e.svc.onText = func(context.Context, *db.Queries, BlobID, bool) error { told++; return nil }
	rename := func(id int64, name string) {
		t.Helper()
		if err := e.inTask(func(begin func() (*sql.Tx, error)) error {
			tx, err := begin()
			if err != nil {
				return err
			}
			return e.svc.RenameSpaceFile(ctx, tx, id, 1, name)
		}); err != nil {
			t.Fatal(err)
		}
	}
	status := func(blob BlobID) (text, preview string) {
		_ = e.conn.QueryRow("SELECT text_status, COALESCE(preview_status, '') FROM blobs WHERE id = ?", blob[:]).Scan(&text, &preview)
		return text, preview
	}
	real := e.svc.office
	for i, c := range []struct {
		conv Converter
		name string
	}{{failConverter{gotenberg.ErrDocument}, "数据.csv"}, {failConverter{gotenberg.ErrTimeout}, "报告.pdf"}} {
		e.svc.office = c.conv
		id, blob := e.upload(t, "数据.xls", []byte(c.name))
		if err := e.convertOnce(blob, "xls", 0); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			rename(id, c.name)
		}
		if text, _ := status(blob); text != TextPending || e.tasks("file.extract_text") != i+1 {
			t.Errorf("改名为 %s = %s，任务 %d 个", c.name, text, e.tasks("file.extract_text"))
		}
	}

	e.exec(t, "DELETE FROM outbox")
	for i, handle := range []http.HandlerFunc{respond(200, makePDF("ok")), respond(400, nil)} {
		e.svc.office, e.handle, told = real, handle, 0
		id, blob := e.upload(t, "其实是文档.pdf", []byte{'P', 'K', byte(i)})
		e.exec(t, "UPDATE blobs SET text_status = 'failed' WHERE id = ?", blob[:])
		e.exec(t, "DELETE FROM outbox")
		rename(id, "还是.pdf")
		if text, _ := status(blob); text != TextFailed || e.tasks("file.extract_text") != 0 {
			t.Errorf("类型没变的不再抽取 = %s", text)
		}
		rename(id, "其实是文档.docx")
		if err := e.convertOnce(blob, "docx", 0); err != nil {
			t.Fatal(err)
		}
		text, preview := status(blob)
		if i == 0 && (text != TextPending || preview != "ready" || e.tasks("file.extract_text") != 1) {
			t.Errorf("改成 docx 转好以后 = %s %s", text, preview)
		} else if i == 1 && (text != TextFailed || preview != "failed" || told != 1) {
			t.Errorf("改成 docx 还是没转成 = %s %s，通知 %d 次", text, preview, told)
		}
	}
}

func TestFinder(t *testing.T) {
	for cut := range len(lockedName) + 1 {
		f := finder{want: lockedName}
		_, _ = f.Write(append([]byte("前面"), lockedName[:cut]...))
		_, _ = f.Write(append(slices.Clone(lockedName[cut:]), "后面"...))
		if !f.found {
			t.Errorf("在第 %d 字节断开时没找到", cut)
		}
	}
	f := finder{want: lockedName}
	if _, _ = f.Write(lockedName[1:]); f.found {
		t.Error("不全的也算找到了")
	}
}
