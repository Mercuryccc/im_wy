package file

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"im/server/internal/kv"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

var t0 = time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)

type env struct {
	conn *sql.DB
	svc  *Service
	disk *Disk
	now  time.Time
}

func newEnv(t *testing.T) *env {
	e := &env{conn: mysqltest.New(t), disk: testDisk(t), now: t0}
	e.svc = New(Config{DB: e.conn, Disk: e.disk, Settings: settings.New(e.conn), Now: func() time.Time { return e.now }})
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// group 建一个群，members 是成员和状态。
func (e *env) group(t *testing.T, members map[int64]string) int64 {
	t.Helper()
	res, err := e.conn.Exec("INSERT INTO conversations (type, name, created_at, updated_at) VALUES ('group', '群', ?, ?)", t0, t0)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for u, st := range members {
		e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, status, joined_at) VALUES (?, ?, ?, ?)", id, u, st, t0)
	}
	return id
}

// putBlob 存一个内容为 data 的 blob 并登记，返回 data 的 SHA-256。
func (e *env) putBlob(t *testing.T, data []byte) string {
	t.Helper()
	id, wrapped, err := e.disk.PutBlob(data)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	e.exec(t, "INSERT INTO blobs (id, sha256, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?, ?)",
		id[:], sum[:], len(data), wrapped, t0)
	return hex.EncodeToString(sum[:])
}

// wantCode 检查 err 是错误码为 code 的业务错误，返回它的 details。
func wantCode(t *testing.T, err error, code string) map[string]any {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Body.Code != code {
		t.Fatalf("err = %v，应为 %s", err, code)
	}
	return e.Body.Details
}

func sha(n int) string { return strings.Repeat(fmt.Sprintf("%02x", n), 32) }

// denyLimiter 总是说超过了，记下按什么限的。
type denyLimiter struct{ got string }

func (l *denyLimiter) Allow(_ context.Context, name, subject string, lim kv.Limit, _ time.Time) (bool, time.Duration, error) {
	l.got = fmt.Sprintf("%s %s %d 次 / %v", name, subject, lim.Count, lim.Per)
	return false, 1500 * time.Millisecond, nil
}

func TestCreateUploadChecks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active", 2: "left"})
	req := func(name string, size int64, purpose string) protocol.UploadCreateRequest {
		return protocol.UploadCreateRequest{Name: name, Size: size, SHA256: sha(1), Purpose: purpose, ConvID: conv}
	}
	_, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "a/b", SHA256: "X", Purpose: "avatar"})
	if f := wantCode(t, err, protocol.CodeInvalidRequest)["fields"].(map[string]string); len(f) != 4 ||
		f["name"] != "invalid_char" || f["size"] != "invalid" || f["sha256"] != "invalid" || f["purpose"] != "invalid" {
		t.Errorf("fields = %v", f)
	}
	cases := []struct {
		user int64
		req  protocol.UploadCreateRequest
		code string
	}{
		{1, protocol.UploadCreateRequest{Name: "a.txt", Size: 1, SHA256: sha(1), Purpose: "chat", ConvID: conv + 1}, protocol.CodeNotFound},
		{3, req("a.txt", 1, "chat"), protocol.CodeNotFound},
		{2, req("a.txt", 1, "chat"), protocol.CodeNotMember},
		{1, protocol.UploadCreateRequest{Name: "a.txt", Size: 1, SHA256: sha(1), Purpose: "space", SpaceID: 7}, protocol.CodeNotFound},
		{1, req("a.txt", 1, "notice"), protocol.CodeForbidden},
		{1, req("a.txt", 1, "sticker"), protocol.CodeFileTypeNotAllowed},
		{1, req("a.gif", protocol.StickerMaxBytes+1, "sticker"), protocol.CodeFileTooLarge},
		{1, req("a.zip", 4<<30+1, "chat"), protocol.CodeFileTooLarge},
	}
	for _, c := range cases {
		if _, _, err := e.svc.CreateUpload(ctx, c.user, c.req); err == nil {
			t.Errorf("%+v 应返回 %s", c.req, c.code)
		} else {
			wantCode(t, err, c.code)
		}
	}
	// 后台改了文件策略，下一次上传、GET /files/policy 都按新的；已经上传的不受影响。
	st := settings.DefaultMessages()
	st.MaxFileSize, st.TypeRule, st.Extensions = 1<<20, protocol.AdminTypeRuleWhitelist, []string{"pdf"}
	if _, err := settings.New(e.conn).SetMessages(ctx, 1, st); err != nil {
		t.Fatal(err)
	}
	_, _, err = e.svc.CreateUpload(ctx, 1, req("a.pdf", 1<<20+1, "chat"))
	if d := wantCode(t, err, protocol.CodeFileTooLarge); d["max_size"] != int64(1<<20) {
		t.Errorf("details = %v", d)
	}
	_, _, err = e.svc.CreateUpload(ctx, 1, req("a.zip", 1, "chat"))
	wantCode(t, err, protocol.CodeFileTypeNotAllowed)
	if p, err := e.svc.Policy(ctx); err != nil || p.MaxFileSize != 1<<20 || !p.Allows("pdf") || p.Allows("exe") {
		t.Errorf("策略 = %+v，%v", p, err)
	}
	deny := &denyLimiter{}
	e.svc.limiter = deny
	_, _, err = e.svc.CreateUpload(ctx, 1, req("a.txt", 1, "chat"))
	if d := wantCode(t, err, protocol.CodeRateLimited); d["reason"] != "too_frequent" || d["retry_after"] != 2 || deny.got != "file.upload 1 60 次 / 1m0s" {
		t.Errorf("details = %v，%s", d, deny.got)
	}
}

func TestCreateUploadReuse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	req := protocol.UploadCreateRequest{Name: "备份.tar.gz", Size: ChunkSize + 1, SHA256: sha(1), Purpose: "chat", ConvID: conv}
	up, created, err := e.svc.CreateUpload(ctx, 1, req)
	if err != nil || !created || up.Status != protocol.UploadStatusUploading || up.ChunkCount != 2 || up.Received != "AA==" ||
		up.Challenge != nil || !up.ExpiresAt.Equal(t0.Add(UploadTTL)) || !strings.HasPrefix(up.UploadID, "up_") {
		t.Fatalf("创建 = %+v %v, %v", up, created, err)
	}
	// 同一上传再创建一次：取回原会话，文件名用新的
	req.Name = "备份-改名.tar.gz"
	again, created, err := e.svc.CreateUpload(ctx, 1, req)
	if err != nil || created || again.UploadID != up.UploadID || again.Name != req.Name {
		t.Fatalf("复用 = %+v %v, %v", again, created, err)
	}
	// 每人同时最多 20 个未完成的会话
	for i := 2; i <= maxOpenUploads; i++ {
		req.SHA256 = sha(i)
		if _, _, err := e.svc.CreateUpload(ctx, 1, req); err != nil {
			t.Fatal(err)
		}
	}
	req.SHA256 = sha(99)
	_, _, err = e.svc.CreateUpload(ctx, 1, req)
	if d := wantCode(t, err, protocol.CodeRateLimited); d["reason"] != "too_many_uploads" {
		t.Errorf("details = %v", d)
	}
	e.now = t0.Add(UploadTTL) // 过期的不算
	if _, _, err := e.svc.CreateUpload(ctx, 1, req); err != nil {
		t.Fatal(err)
	}
}

func TestCreateUploadChallenge(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active", 2: "active"})
	data := randBytes(proofMaxLen + 100)
	sum := e.putBlob(t, data)
	up, _, err := e.svc.CreateUpload(ctx, 2, protocol.UploadCreateRequest{Name: "同一份.bin", Size: int64(len(data)),
		SHA256: sum, Purpose: "chat", ConvID: conv})
	if err != nil || up.Status != protocol.UploadStatusChallenge || up.Challenge == nil || up.Challenge.Length != proofMaxLen ||
		up.Challenge.Offset < 0 || up.Challenge.Offset > 100 {
		t.Fatalf("秒传挑战 = %+v, %v", up, err)
	}
	if nonce, err := base64.StdEncoding.DecodeString(up.Challenge.Nonce); err != nil || len(nonce) != proofNonceLen {
		t.Fatalf("nonce = %q", up.Challenge.Nonce)
	}
	// 大小不同的不出挑战
	if other, _, err := e.svc.CreateUpload(ctx, 2, protocol.UploadCreateRequest{Name: "x.bin", Size: int64(len(data)) + 1,
		SHA256: sum, Purpose: "chat", ConvID: conv}); err != nil || other.Status != protocol.UploadStatusUploading {
		t.Fatalf("大小不同 = %+v, %v", other, err)
	}
}

// answerFor 按挑战算出正确的应答。
func answerFor(up *protocol.UploadSession, data []byte) string {
	nonce, _ := base64.StdEncoding.DecodeString(up.Challenge.Nonce)
	h := sha256.New()
	h.Write(nonce)
	h.Write(data[up.Challenge.Offset : up.Challenge.Offset+up.Challenge.Length])
	return hex.EncodeToString(h.Sum(nil))
}

func TestProof(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active", 2: "active", 3: "active"})
	data := randBytes(3000)
	sum := e.putBlob(t, data)
	create := func(user int64) *protocol.UploadSession {
		up, _, err := e.svc.CreateUpload(ctx, user, protocol.UploadCreateRequest{Name: "周报.pdf", Size: int64(len(data)),
			SHA256: sum, Purpose: "chat", ConvID: conv})
		if err != nil || up.Status != protocol.UploadStatusChallenge || up.Challenge.Offset != 0 || up.Challenge.Length != 3000 {
			t.Fatalf("创建 = %+v, %v", up, err)
		}
		return up
	}

	// 答对：在已有的 blob 上新建文件记录
	up := create(2)
	done, err := e.svc.Proof(ctx, 2, up.UploadID, protocol.UploadProofRequest{SHA256: answerFor(up, data)})
	if err != nil || done.Status != protocol.UploadStatusCompleted || done.Challenge != nil || done.File == nil {
		t.Fatalf("秒传 = %+v, %v", done, err)
	}
	f := done.File
	if f.Name != "周报.pdf" || f.Size != 3000 || f.SHA256 != sum || f.Mime != "application/pdf" || f.Purpose != "chat" ||
		f.ConvID != conv || f.UploaderKind != "user" || f.UploaderID != 2 || f.ThumbStatus != protocol.FileThumbNone ||
		f.Preview.Kind != protocol.FilePreviewKindPDF || f.Preview.Status != protocol.FilePreviewStatusReady {
		t.Errorf("文件 = %+v", f)
	}
	if got, err := e.svc.GetUpload(ctx, 2, up.UploadID); err != nil || got.File == nil || got.File.ID != f.ID {
		t.Errorf("查询完成的会话 = %+v, %v", got, err)
	}
	_, err = e.svc.Proof(ctx, 2, up.UploadID, protocol.UploadProofRequest{SHA256: answerFor(up, data)})
	if d := wantCode(t, err, protocol.CodeConflict); d["status"] != protocol.UploadStatusCompleted {
		t.Errorf("再次应答 details = %v", d)
	}
	if d := wantCode(t, e.svc.CancelUpload(ctx, 2, up.UploadID), protocol.CodeConflict); d["status"] != "completed" {
		t.Errorf("取消已完成的 details = %v", d)
	}

	// 答错：挑战作废、转为分块上传，不能再答
	up = create(1)
	_, err = e.svc.Proof(ctx, 1, up.UploadID, protocol.UploadProofRequest{SHA256: sha(7)})
	wantCode(t, err, protocol.CodeFileUploadProofFailed)
	if got, err := e.svc.GetUpload(ctx, 1, up.UploadID); err != nil || got.Status != protocol.UploadStatusUploading || got.Challenge != nil {
		t.Errorf("答错后 = %+v, %v", got, err)
	}
	_, err = e.svc.Proof(ctx, 1, up.UploadID, protocol.UploadProofRequest{SHA256: answerFor(up, data)})
	wantCode(t, err, protocol.CodeConflict)
	_, err = e.svc.Proof(ctx, 1, up.UploadID, protocol.UploadProofRequest{SHA256: "不对"})
	wantCode(t, err, protocol.CodeInvalidRequest)

	// 应答期间退了群：不入库，挑战还在
	up = create(3)
	e.exec(t, "UPDATE conversation_members SET status = 'left' WHERE conv_id = ? AND user_id = 3", conv)
	_, err = e.svc.Proof(ctx, 3, up.UploadID, protocol.UploadProofRequest{SHA256: answerFor(up, data)})
	wantCode(t, err, protocol.CodeNotMember)
	if got, err := e.svc.GetUpload(ctx, 3, up.UploadID); err != nil || got.Status != protocol.UploadStatusChallenge {
		t.Errorf("失去权限后 = %+v, %v", got, err)
	}
	_, err = e.svc.Proof(ctx, 2, up.UploadID, protocol.UploadProofRequest{SHA256: answerFor(up, data)})
	wantCode(t, err, protocol.CodeNotFound) // 别人的会话
}

func TestGetCancelUpload(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active", 2: "active"})
	up, _, err := e.svc.CreateUpload(ctx, 2, protocol.UploadCreateRequest{Name: "a.zip", Size: 10, SHA256: sha(3),
		Purpose: "chat", ConvID: conv})
	if err != nil {
		t.Fatal(err)
	}
	// 别人的会话当作不存在；取消也什么都不做
	_, err = e.svc.GetUpload(ctx, 1, up.UploadID)
	wantCode(t, err, protocol.CodeNotFound)
	if err := e.svc.CancelUpload(ctx, 1, up.UploadID); err != nil {
		t.Fatal(err)
	}
	e.now = t0.Add(UploadTTL)
	_, err = e.svc.GetUpload(ctx, 2, up.UploadID)
	wantCode(t, err, protocol.CodeFileUploadExpired)
	for range 2 {
		if err := e.svc.CancelUpload(ctx, 2, up.UploadID); err != nil {
			t.Fatal(err)
		}
	}
	_, err = e.svc.GetUpload(ctx, 2, up.UploadID)
	wantCode(t, err, protocol.CodeNotFound)
	_, err = e.svc.GetUpload(ctx, 2, "up_不对")
	wantCode(t, err, protocol.CodeNotFound)
}
