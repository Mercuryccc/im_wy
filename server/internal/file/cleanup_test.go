package file

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/task"
)

func runJob(t *testing.T, fn func(context.Context, *task.JobRun) (task.Result, error)) task.Result {
	t.Helper()
	res, err := fn(context.Background(), &task.JobRun{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (e *env) tmp(t *testing.T) (names []string) {
	t.Helper()
	list, err := os.ReadDir(filepath.Join(e.disk.dir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		names = append(names, f.Name()[:3])
	}
	return names
}

// 上传会话 7 天到期后连同临时块删掉；上传后 7 天没用掉的文件、移出收藏的表情图片也删；用掉的、收藏里的不动。
func TestCleanUploads(t *testing.T) {
	e := newEnv(t)
	audit := &recAuditor{}
	e.svc.auditor = audit
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	data := randBytes(100)
	up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "a.bin", Size: int64(len(data)), SHA256: hexSum(data), Purpose: "chat", ConvID: conv})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.put(1, up, data, 0); err != nil {
		t.Fatal(err)
	}
	unused, used := e.file(t, 1, "chat", conv, data), e.file(t, 1, "chat", conv, data)
	e.bind(t, used, conv, 1, false)
	liked, dropped := e.file(t, 1, "sticker", 0, data), e.file(t, 1, "sticker", 0, data)
	e.exec(t, "UPDATE files SET bound_at = ? WHERE id IN (?, ?)", t0, liked, dropped)
	e.exec(t, "INSERT INTO user_stickers (user_id, file_id, blob_id, width, height, position, created_at) SELECT 1, id, blob_id, 1, 1, 0, ? FROM files WHERE id = ?", t0, liked)
	stale := filepath.Join(e.disk.dir, "tmp", "blob-1")
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dirs, _ := filepath.Glob(filepath.Join(e.disk.dir, "tmp", "*"))
	for _, f := range dirs {
		if err := os.Chtimes(f, t0, t0); err != nil {
			t.Fatal(err)
		}
	}

	e.now = t0.Add(UploadTTL)
	if res := runJob(t, e.svc.cleanUploads); res.Stats["uploads_deleted"] != int64(0) || res.Stats["files_deleted"] != int64(0) || len(audit.got) != 0 || len(e.tmp(t)) != 2 {
		t.Errorf("没到期就清理了：%+v，临时文件 %v", res, e.tmp(t))
	}
	e.now = t0.Add(UploadTTL + 24*time.Hour + time.Second)
	res := runJob(t, e.svc.cleanUploads)
	if res.Stats["uploads_deleted"] != int64(1) || res.Stats["files_deleted"] != int64(2) || len(audit.got) != 1 || audit.got[0].Action != "file.upload_cleanup" {
		t.Errorf("清理 = %+v，日志 %+v", res, audit.got)
	}
	if got := e.tmp(t); len(got) != 0 {
		t.Errorf("留下的临时文件 = %v", got)
	}
	for id, want := range map[int64]bool{unused: false, used: true, liked: true, dropped: false} {
		var n int
		if err := e.conn.QueryRow("SELECT COUNT(*) FROM files WHERE id = ?", id).Scan(&n); err != nil || (n == 1) != want {
			t.Errorf("文件 %d 还在 = %d, %v", id, n, err)
		}
	}
}
