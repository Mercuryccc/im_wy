package search

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/gotenberg"
	"im/server/internal/im"
	"im/server/internal/mq/mqtest"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// TestMain 让测试程序也能当抽 PDF 的子进程用（同 imserver extract-pdf）。
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "extract-pdf" {
		os.Exit(file.ExtractPDF(os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

// nobody 代替通讯录和推送。
type nobody struct{}

func (nobody) CanSee(context.Context, int64, int64) (bool, error) { return true, nil }

func (nobody) Users(context.Context, []int64) (map[int64]im.Person, error) {
	return map[int64]im.Person{}, nil
}

func (nobody) Push([]int64, string, any, *gateway.Conn) int { return 0 }

func (nobody) PushWatchers(int64, string, func(int64) (any, bool)) {}

// docx 是只有一段文字的 Word 文档。
func docx(t *testing.T, text string) []byte {
	t.Helper()
	const ooxml = `application/vnd.openxmlformats-`
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="` + ooxml + `package.relationships+xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="` + ooxml + `officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` +
			text + `</w:t></w:r></w:p></w:body></w:document>`},
	} {
		w, err := z.Create(p[0])
		if err == nil {
			_, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + p[1]))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 验收：上传一份 Word、发到群里，不用做别的，就能按正文搜到。转换、抽取和建索引都走真的队列，转换用真的 Gotenberg。
func TestWordToSearch(t *testing.T) {
	url := os.Getenv("IM_TEST_GOTENBERG_URL")
	if url == "" {
		if os.Getenv("IM_TEST_GOTENBERG_REQUIRED") != "" {
			t.Fatal("设置了 IM_TEST_GOTENBERG_REQUIRED，但没有设置 IM_TEST_GOTENBERG_URL")
		}
		t.Skip("没有设置 IM_TEST_GOTENBERG_URL，跳过")
	}
	conn, prefix := mqtest.New(t)
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	docs := file.New(file.Config{DB: e.conn, Disk: e.disk, Office: gotenberg.New(url), OnText: TextReady})
	reg := task.NewRegistry()
	docs.RegisterTasks(reg)
	NewIndexer(e.conn, e.x, docs, nil, nil).RegisterTasks(reg)
	topo := task.Topology{Prefix: prefix, Delays: task.DefaultTopology().Delays}
	t.Cleanup(func() {
		ch, err := conn.Channel(context.Background())
		if err != nil {
			return
		}
		defer func() { _ = ch.Close() }()
		for _, q := range reg.Queues() {
			_ = topo.DeleteQueues(ch, q.Name)
		}
		_, _ = ch.QueueDelete(topo.DeadQueue(), false, false, false)
	})
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	wg.Go(func() { task.NewPublisher(e.conn, conn, topo, nil).Run(ctx) })
	wg.Go(func() { task.NewWorker(e.conn, conn, topo, reg, nil).Run(ctx) })

	group, data := e.group(t, 1, 2), docx(t, "锅炉房每周巡检安排")
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	up, _, err := docs.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "通知.docx", Size: int64(len(data)), SHA256: hash, Purpose: "chat", ConvID: group})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docs.UploadChunk(ctx, 1, up.UploadID, 0, hash, int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	done, err := docs.CompleteUpload(ctx, 1, up.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := json.Marshal(protocol.FileContent{File: protocol.FileRef{ID: done.File.ID}})
	chats := im.New(im.Config{Store: e.store, Directory: nobody{}, Pusher: nobody{}, Files: docs})
	if _, err := chats.Send(ctx, gateway.Identity{UserID: 1, DeviceID: "d1"},
		protocol.MsgSendRequest{ID: im.NewMsgID(time.Now()).String(), ConvID: group, Kind: protocol.MsgKindFile, Content: content}, nil); err != nil {
		t.Fatal(err)
	}

	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		res, fail := e.searchFiles(t, 2, "scope=chat&q=巡检安排")
		if fail == "" && len(res.Items) == 1 && res.Items[0].File.Name == "通知.docx" && len(res.Items[0].ContentHighlights) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("2 分钟内没有按正文搜到：%+v %s", res, fail)
		}
	}
	if res, fail := e.searchFiles(t, 9, "scope=chat&q=巡检安排"); fail != "" || len(res.Items) != 0 {
		t.Errorf("不在群里的人 = %+v %s", res, fail)
	}
}

// 验收：AI 对话里的提问和回答，本人能搜到，别人搜不到。
func TestSearchAIAnswers(t *testing.T) {
	e := newEnv(t)
	conv, err := e.store.CreateConv(t.Context(), im.Conv{Type: protocol.ConvTypeApp, PeerAppID: protocol.AppIDAIAssistant, CreatedAt: t0},
		[]im.Member{{UserID: 1, Role: protocol.ConvRoleMember, JoinedAt: t0}})
	if err != nil {
		t.Fatal(err)
	}
	q := e.send(t, conv, 1, protocol.MsgKindText, "年假怎么算")
	content, _ := json.Marshal(protocol.MarkdownContent{Text: "工作满一年的，年假为 **5 天**。"})
	answered := t0.Add(time.Minute)
	a, err := im.NewAppSender(e.store, func() time.Time { return answered }).Send(t.Context(), im.AppMessage{ID: im.NewMsgID(answered), AppID: protocol.AppIDAIAssistant, GroupID: conv,
		Kind: protocol.MsgKindMarkdown, Content: content, Text: "工作满一年的，年假为 5 天。"})
	if err != nil {
		t.Fatal(err)
	}
	e.index(t)
	wantSeqs(t, "本人", e.found(t, 1, "q=年假"), a.Seq, q.Seq)
	wantSeqs(t, "只在回答里的词", e.found(t, 1, "q=工作满一年"), a.Seq)
	wantSeqs(t, "别人", e.found(t, 9, "q=年假"))
}
