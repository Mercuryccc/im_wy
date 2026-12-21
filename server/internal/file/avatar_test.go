package file

import (
	"context"
	"errors"
	"image"
	"io/fs"
	"testing"

	"im/server/internal/protocol"
)

func TestAvatarFiles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pic := encodeImage(t, image.NewGray(image.Rect(0, 0, 64, 64)), "png")
	a, err := e.svc.SaveAvatar(ctx, 1, "image/png", pic)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.SaveAvatar(ctx, 2, "image/png", pic) // 相同内容：另一条记录，同一个 blob
	if err != nil || b == a {
		t.Fatalf("第二个 = %d, %v", b, err)
	}
	var blobs, unused int
	_ = e.conn.QueryRow("SELECT COUNT(DISTINCT blob_id), SUM(bound_at IS NULL) FROM files WHERE id IN (?, ?)", a, b).Scan(&blobs, &unused)
	if blobs != 1 || unused != 0 {
		t.Errorf("blob %d 个、没记 bound_at 的 %d 条", blobs, unused)
	}
	if data, mime, err := e.svc.OpenAvatar(ctx, a); err != nil || mime != "image/png" || string(data) != string(pic) {
		t.Errorf("读出 = %d 字节 %s, %v", len(data), mime, err)
	}
	wantCode(t, errOf(e.svc.Info(ctx, 1, a)), protocol.CodeNotFound) // 不能经文件接口访问
	if err := e.svc.DropAvatar(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.OpenAvatar(ctx, a); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("删除后 = %v", err)
	}
	if _, err := e.svc.SaveAvatar(ctx, 1, "image/gif", pic); err == nil {
		t.Error("GIF 不应存")
	}
}

func errOf[T any](_ T, err error) error { return err }
