package file

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// 没有引用的 blob 过 24 小时才删，连同缩略图；期间又被引用的不删，重新算起；还有别的记录引用的不删。
func TestCollect(t *testing.T) {
	e := newEnv(t)
	audit := &recAuditor{}
	e.svc.auditor = audit
	onDisk := func(id BlobID) bool {
		_, err := os.Stat(e.disk.blobPath(id))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return err == nil
	}
	blob := func(name string) (int64, BlobID) {
		id := e.file(t, 1, "chat", 0, []byte(name))
		b := e.blobOf(t, id)
		e.exec(t, "UPDATE blobs SET sha256 = ? WHERE id = ?", []byte(strings.Repeat(name, 32)), b[:])
		return id, b
	}
	a, blobA := blob("a")
	b, blobB := blob("b")
	c, blobC := blob("c")
	th := e.blobOf(t, e.file(t, 1, "chat", 0, []byte("thumb")))
	e.exec(t, "DELETE FROM files WHERE blob_id = ?", th[:])
	e.exec(t, "UPDATE blobs SET thumb_blob_id = ? WHERE id = ?", th[:], blobA[:])
	e.exec(t, "INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, created_at) SELECT blob_id, name, mime, 'user', 2, 'space', ? FROM files WHERE id = ?", t0, c)
	e.exec(t, "DELETE FROM files WHERE id IN (?, ?, ?)", a, b, c)

	day := func(want int64, gone ...BlobID) {
		t.Helper()
		if res := runJob(t, e.svc.collect); res.Stats["blobs_deleted"] != want {
			t.Errorf("%s：%+v", e.now.Format(time.DateTime), res)
		}
		for _, id := range []BlobID{blobA, blobB, blobC, th} {
			if onDisk(id) == slices.Contains(gone, id) {
				t.Errorf("%s：blob %s 在磁盘上 = %v", e.now.Format(time.DateTime), id, onDisk(id))
			}
		}
	}
	day(0)
	e.now = e.now.Add(23 * time.Hour)
	day(0)
	e.exec(t, "INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, created_at) VALUES (?, 'b', 'text/plain', 'user', 2, 'chat', ?)", blobB[:], e.now)
	e.now = e.now.Add(time.Hour - 2*time.Second) // 比前一天早两秒运行
	day(1, blobA, th)
	if len(audit.got) != 1 || audit.got[0].Detail["bytes_freed"] != int64(len("a")+len("thumb")) {
		t.Errorf("日志 = %+v", audit.got)
	}
	e.exec(t, "DELETE FROM files WHERE blob_id = ?", blobB[:])
	e.now = e.now.Add(24 * time.Hour)
	day(0, blobA, th) // 重新算起
	e.now = e.now.Add(24 * time.Hour)
	day(1, blobA, th, blobB)

	// 删之前那一刻又有人引用
	e.exec(t, "UPDATE blobs SET orphaned_at = ? WHERE id = ?", t0, blobC[:])
	r, sum := task.NewJobRun(e.conn, 1), gcTally{Blobs: 1, Freed: 1}
	if err := e.svc.removeOrphan(context.Background(), blobC[:], r, &sum); sum.Blobs != 1 || err != nil || !onDisk(blobC) {
		t.Errorf("还有人引用的删掉了：%+v, %v", sum, err)
	}

	// 删到一半 im-worker 停了，重新执行时接着数
	e.exec(t, "DELETE FROM files WHERE blob_id = ?", blobC[:])
	e.exec(t, "UPDATE blobs SET orphaned_at = ? WHERE id = ?", t0, blobC[:])
	e.exec(t, "INSERT INTO job_runs (id, kind, `trigger`, status, started_at, stats) VALUES (1, 'blob_gc', 'schedule', 'running', ?, '{}')", t0)
	if err := e.svc.removeOrphan(context.Background(), blobC[:], r, &sum); sum != (gcTally{Blobs: 2, Freed: 2}) || err != nil || onDisk(blobC) {
		t.Errorf("没有人引用的 = %+v, %v", sum, err)
	}
	if err := e.conn.QueryRow("SELECT stats FROM job_runs WHERE id = 1").Scan(&r.Stats); err != nil {
		t.Fatal(err)
	}
	audit.got = nil
	if res, err := e.svc.collect(context.Background(), r); err != nil || res.Stats["blobs_deleted"] != int64(2) || len(audit.got) != 1 {
		t.Errorf("重新执行 = %+v %v，日志 %+v", res, err, audit.got)
	}
}

// 两次回收之间又被引用、又放掉的，从放掉以后重新算满 24 小时：换头像、分块上传、秒传都一样。
func TestCollectReused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	data := randBytes(3000)
	e.putBlob(t, data)
	free := func() { t.Helper(); e.exec(t, "DELETE FROM files") }
	gone := func(want int64, name string) {
		t.Helper()
		if res := runJob(t, e.svc.collect); res.Stats["blobs_deleted"] != want {
			t.Errorf("%s：%+v", name, res)
		}
	}
	upload := func() *protocol.UploadSession {
		t.Helper()
		up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "周报.pdf", Size: int64(len(data)), SHA256: hexSum(data), Purpose: "chat", ConvID: conv})
		if err != nil {
			t.Fatal(err)
		}
		return up
	}
	free()
	gone(0, "刚没有人引用")
	for name, use := range map[string]func() error{
		"换头像": func() error { _, err := e.svc.SaveAvatar(ctx, 1, "image/png", data); return err },
		"分块上传": func() error {
			up := upload()
			if _, err := e.put(1, up, data, 0); err != nil {
				return err
			}
			_, err := e.svc.CompleteUpload(ctx, 1, up.UploadID)
			return err
		},
		"秒传": func() error {
			up := upload()
			_, err := e.svc.Proof(ctx, 1, up.UploadID, protocol.UploadProofRequest{SHA256: answerFor(up, data)})
			return err
		},
	} {
		if err := use(); err != nil {
			t.Fatalf("%s：%v", name, err)
		}
		e.exec(t, "DELETE FROM upload_sessions")
		free()
		e.now = e.now.Add(24 * time.Hour)
		gone(0, name+"后又放掉")
	}
	e.now = e.now.Add(24 * time.Hour)
	gone(1, "满 24 小时")
}
