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
	e.svc = New(Config{DB: e.conn, Disk: e.disk, Now: func() time.Time { return e.now }})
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

type denyLimiter struct{}

func (denyLimiter) Allow(context.Context, string, string, kv.Limit, time.Time) (bool, time.Duration, error) {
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
		{1, req("a.zip", DefaultMaxFileSize+1, "chat"), protocol.CodeFileTooLarge},
	}
	for _, c := range cases {
		if _, _, err := e.svc.CreateUpload(ctx, c.user, c.req); err == nil {
			t.Errorf("%+v 应返回 %s", c.req, c.code)
		} else {
			wantCode(t, err, c.code)
		}
	}
	e.svc.limiter = denyLimiter{}
	_, _, err = e.svc.CreateUpload(ctx, 1, req("a.txt", 1, "chat"))
	if d := wantCode(t, err, protocol.CodeRateLimited); d["reason"] != "too_frequent" || d["retry_after"] != 2 {
		t.Errorf("details = %v", d)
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
