package file

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

func chunkOf(data []byte, i int) []byte { return data[i*ChunkSize : min((i+1)*ChunkSize, len(data))] }

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// put 上传第 i 块。
func (e *env) put(user int64, up *protocol.UploadSession, data []byte, i int) (*protocol.UploadChunkResponse, error) {
	c := chunkOf(data, i)
	return e.svc.UploadChunk(context.Background(), user, up.UploadID, int64(i), hexSum(c), int64(len(c)), bytes.NewReader(c))
}

// 验收：断网后续传只传缺失的块；磁盘上是密文；整文件校验通过才入库。
func TestChunksAndComplete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	data := randBytes(2*ChunkSize + 5)
	up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "备份.tar.gz", Size: int64(len(data)),
		SHA256: hexSum(data), Purpose: "chat", ConvID: conv})
	if err != nil || up.ChunkCount != 3 {
		t.Fatalf("创建 = %+v, %v", up, err)
	}
	for _, i := range []int{2, 0, 0} { // 乱序、重复
		if r, err := e.put(1, up, data, i); err != nil || r.Index != i || r.ChunkCount != 3 {
			t.Fatalf("第 %d 块 = %+v, %v", i, r, err)
		}
	}
	c1 := chunkOf(data, 1)
	long := append(bytes.Clone(c1), 0)
	bad := []struct {
		index  int64
		sum    string
		length int64
		body   []byte
		code   string
	}{
		{1, hexSum(c1[1:]), -1, c1, protocol.CodeFileChunkHashMismatch},
		{1, hexSum(c1[1:]), -1, c1[1:], protocol.CodeInvalidRequest},     // 长度不对
		{1, hexSum(c1), ChunkSize + 1, c1, protocol.CodePayloadTooLarge}, // Content-Length 超过分块大小
		{1, hexSum(long), -1, long, protocol.CodePayloadTooLarge},        // 实际超过
		{3, hexSum(c1), -1, c1, protocol.CodeInvalidRequest},             // 序号越界
		{1, "", -1, c1, protocol.CodeInvalidRequest},
	}
	for _, b := range bad {
		_, err := e.svc.UploadChunk(ctx, 1, up.UploadID, b.index, b.sum, b.length, bytes.NewReader(b.body))
		wantCode(t, err, b.code)
	}
	_, err = e.svc.UploadChunk(ctx, 2, up.UploadID, 1, hexSum(c1), -1, bytes.NewReader(c1))
	wantCode(t, err, protocol.CodeNotFound) // 别人的会话
	if d := wantCode(t, completeErr(e.svc.CompleteUpload(ctx, 1, up.UploadID)), protocol.CodeFileUploadIncomplete); d["missing_count"] != int64(1) {
		t.Errorf("details = %v", d)
	}
	// 续传查询：位图里是第 0、2 块，只补缺的第 1 块
	if got, err := e.svc.GetUpload(ctx, 1, up.UploadID); err != nil || got.Received != "oA==" || got.ReceivedCount != 2 {
		t.Fatalf("续传查询 = %+v, %v", got, err)
	}
	if r, err := e.put(1, up, data, 1); err != nil || r.ReceivedCount != 3 {
		t.Fatalf("第 1 块 = %+v, %v", r, err)
	}

	done, err := e.svc.CompleteUpload(ctx, 1, up.UploadID)
	if err != nil || done.Status != protocol.UploadStatusCompleted || done.File == nil || done.File.SHA256 != hexSum(data) ||
		done.File.Mime != "application/gzip" || done.Received != "4A==" {
		t.Fatalf("完成 = %+v, %v", done, err)
	}
	if _, err := os.Stat(e.disk.uploadDir(mustUploadID(t, up.UploadID))); !os.IsNotExist(err) {
		t.Errorf("临时目录应已删除：%v", err)
	}
	var blobID, wrapped []byte
	if err := e.conn.QueryRow("SELECT id, dek_wrapped FROM blobs WHERE sha256 = UNHEX(?)", hexSum(data)).Scan(&blobID, &wrapped); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(e.disk.blobPath(BlobID(blobID)))
	if int64(len(raw)) != EncryptedSize(int64(len(data))) || bytes.Contains(raw, data[:64]) {
		t.Fatal("磁盘上应是密文，长度为加密后的长度")
	}
	r, err := e.disk.OpenBlob(BlobID(blobID), wrapped, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	_, err = r.Copy(&got, 0, int64(len(data)))
	_ = r.Close()
	if err != nil || !bytes.Equal(got.Bytes(), data) {
		t.Fatalf("解密出的内容不一致：%v", err)
	}

	// 重复完成返回同一结果；完成后不能再传块、不能取消
	if again, err := e.svc.CompleteUpload(ctx, 1, up.UploadID); err != nil || again.File.ID != done.File.ID {
		t.Fatalf("重复完成 = %+v, %v", again, err)
	}
	_, err = e.put(1, up, data, 1)
	wantCode(t, err, protocol.CodeConflict)

	// 同一内容再传一份：秒传挑战；不应答直接传块也行，完成后仍只有一个 blob
	up2, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "备份2.tar.gz", Size: int64(len(data)),
		SHA256: hexSum(data), Purpose: "chat", ConvID: conv})
	if err != nil || up2.Status != protocol.UploadStatusChallenge {
		t.Fatalf("第二份 = %+v, %v", up2, err)
	}
	for i := range 3 {
		if _, err := e.put(1, up2, data, i); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := e.svc.GetUpload(ctx, 1, up2.UploadID); got.Status != protocol.UploadStatusUploading || got.Challenge != nil {
		t.Errorf("直接传块后挑战应作废：%+v", got)
	}
	done2, err := e.svc.CompleteUpload(ctx, 1, up2.UploadID)
	if err != nil || done2.File.ID == done.File.ID || done2.File.Name != "备份2.tar.gz" {
		t.Fatalf("第二份完成 = %+v, %v", done2, err)
	}
	var blobs int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM blobs").Scan(&blobs); err != nil || blobs != 1 {
		t.Fatalf("blob 数 = %d, %v，同一内容应只存一份", blobs, err)
	}
	if _, err := os.Stat(e.disk.blobPath(BlobID(mustUploadBlob(t, e, up2.UploadID)))); !os.IsNotExist(err) {
		t.Errorf("第二份自己拼的 blob 不应留在磁盘上：%v", err)
	}
}

// 完成上传和秒传应答的事务里不再向连接池要第二条连接：同时传完的文件一多，那样会把连接占满、互相等死。
func TestCompleteOneConnection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	data := randBytes(100)
	req := protocol.UploadCreateRequest{Name: "备份.zip", Size: int64(len(data)), SHA256: hexSum(data), Purpose: "chat", ConvID: e.group(t, map[int64]string{1: "active"})}
	e.conn.SetMaxOpenConns(1)
	up, _, err := e.svc.CreateUpload(ctx, 1, req)
	if err == nil {
		_, err = e.put(1, up, data, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	if done, err := e.svc.CompleteUpload(ctx, 1, up.UploadID); err != nil || done.File == nil {
		t.Fatalf("完成 = %+v，%v", done, err)
	}
	if up, _, err = e.svc.CreateUpload(ctx, 1, req); err != nil {
		t.Fatal(err)
	}
	if done, err := e.svc.Proof(ctx, 1, up.UploadID, protocol.UploadProofRequest{SHA256: answerFor(up, data)}); err != nil || done.File == nil {
		t.Errorf("秒传 = %+v，%v", done, err)
	}
}

// 上传期间后台改了文件策略：完成时按新的检查，不合的被拒绝；会话和块都留着，策略改回来可以直接完成。
func TestCompleteChecksPolicyAgain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	data := randBytes(100)
	up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "备份.zip", Size: int64(len(data)), SHA256: hexSum(data), Purpose: "chat",
		ConvID: e.group(t, map[int64]string{1: "active"})})
	if err == nil {
		_, err = e.put(1, up, data, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	set := func(change func(*protocol.AdminMessageSettings)) {
		t.Helper()
		st := settings.DefaultMessages()
		change(&st)
		if _, err := settings.New(e.conn).SetMessages(ctx, 1, st); err != nil {
			t.Fatal(err)
		}
	}
	set(func(st *protocol.AdminMessageSettings) { st.Extensions = []string{"zip"} })
	wantCode(t, completeErr(e.svc.CompleteUpload(ctx, 1, up.UploadID)), protocol.CodeFileTypeNotAllowed)
	if got, err := e.svc.GetUpload(ctx, 1, up.UploadID); err != nil || got.ReceivedCount != 1 {
		t.Errorf("被拒绝后的会话 = %+v，%v", got, err)
	}
	set(func(*protocol.AdminMessageSettings) {})
	if done, err := e.svc.CompleteUpload(ctx, 1, up.UploadID); err != nil || done.File == nil {
		t.Errorf("改回来后 = %+v，%v", done, err)
	}
}

// 验收：整文件哈希不一致时拒绝入库，会话和块都删除。
func TestCompleteHashMismatch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	data := randBytes(ChunkSize + 3)
	up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "a.bin", Size: int64(len(data)),
		SHA256: sha(9), Purpose: "chat", ConvID: conv})
	if err != nil {
		t.Fatal(err)
	}
	blob := mustUploadBlob(t, e, up.UploadID)
	for i := range 2 {
		if _, err := e.put(1, up, data, i); err != nil {
			t.Fatal(err)
		}
	}
	_, err = e.svc.CompleteUpload(ctx, 1, up.UploadID)
	wantCode(t, err, protocol.CodeFileHashMismatch)
	_, err = e.svc.GetUpload(ctx, 1, up.UploadID)
	wantCode(t, err, protocol.CodeNotFound)
	if _, err := os.Stat(e.disk.uploadDir(mustUploadID(t, up.UploadID))); !os.IsNotExist(err) {
		t.Errorf("临时目录应已删除：%v", err)
	}
	if _, err := os.Stat(e.disk.blobPath(BlobID(blob))); !os.IsNotExist(err) {
		t.Errorf("不应移入正式存储：%v", err)
	}
	var n int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM blobs").Scan(&n); err != nil || n != 0 {
		t.Fatalf("blob 数 = %d, %v", n, err)
	}
}

func completeErr(_ *protocol.UploadSession, err error) error { return err }

func mustUploadID(t *testing.T, s string) []byte {
	t.Helper()
	id, ok := parseUploadID(s)
	if !ok {
		t.Fatalf("上传 ID %q 不对", s)
	}
	return id
}

func mustUploadBlob(t *testing.T, e *env, s string) []byte {
	t.Helper()
	var b []byte
	if err := e.conn.QueryRow("SELECT blob_id FROM upload_sessions WHERE id = ?", mustUploadID(t, s)).Scan(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

// 不连数据库：块按位置加密写入、拼接后整文件哈希一致、能按 blob 解密读出；块被调换时拼接失败。
func TestWriteAndAssemble(t *testing.T) {
	d := testDisk(t)
	s := New(Config{Disk: d})
	data := randBytes(2*ChunkSize + SegmentSize + 9)
	blob, dek := NewBlobID(), NewDEK()
	up := db.UploadSession{ID: randBytes(16), Size: int64(len(data)), ChunkSize: ChunkSize, BlobID: blob[:], DekWrapped: d.KEK().Wrap(blob, dek)}
	for i := range 3 {
		c := chunkOf(data, i)
		if err := s.writeChunk(up, int64(i), hexSum(c), bytes.NewReader(c)); err != nil {
			t.Fatal(err)
		}
	}
	h := sha256.New()
	path, err := s.assemble(up, h)
	if err != nil || hex.EncodeToString(h.Sum(nil)) != hexSum(data) {
		t.Fatalf("拼接 = %v，哈希一致 %v", err, hex.EncodeToString(h.Sum(nil)) == hexSum(data))
	}
	if err := d.place(path, blob); err != nil {
		t.Fatal(err)
	}
	r, err := d.OpenBlob(blob, up.DekWrapped, up.Size)
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	_, err = r.Copy(&got, ChunkSize-5, ChunkSize+10)
	_ = r.Close()
	if err != nil || !bytes.Equal(got.Bytes(), data[ChunkSize-5:2*ChunkSize+5]) {
		t.Fatalf("跨块读取不一致：%v", err)
	}
	dir := d.uploadDir(up.ID)
	if err := os.Rename(dir+"/0", dir+"/x"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+"/1", dir+"/0"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.assemble(up, sha256.New()); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("块被调换应发现，得到 %v", err)
	}
}
