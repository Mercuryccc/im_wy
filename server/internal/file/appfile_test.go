package file

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// blobFiles 数盘上的 blob 和没清掉的临时文件。
func (e *env) blobFiles(t *testing.T) (n int) {
	t.Helper()
	err := filepath.WalkDir(e.svc.disk.dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, "keys") {
			n++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) saveApp(t *testing.T, appID int64, name string, body io.Reader) (protocol.FileRef, error) {
	t.Helper()
	rec, err := e.svc.Receive(context.Background(), body)
	if err != nil {
		return protocol.FileRef{}, err
	}
	return e.svc.SaveApp(context.Background(), appID, name, rec)
}

func TestAppFile(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pic := encodeImage(t, image.NewGray(image.Rect(0, 0, 40, 30)), "png")
	a, err := e.saveApp(t, 1001, "截图.png", bytes.NewReader(pic))
	if err != nil || a.ID == 0 || a.Mime != "image/png" || a.Size != int64(len(pic)) {
		t.Fatalf("上传 = %+v %v", a, err)
	}
	b, err := e.saveApp(t, 1002, "同一张.png", bytes.NewReader(pic)) // 相同内容不重复存
	if err != nil || b.ID == a.ID || e.blobFiles(t) != 1 {
		t.Errorf("相同内容 = %+v %v，盘上 %d 个", b, err, e.blobFiles(t))
	}
	if got, err := e.svc.UseApp(ctx, 1001, a.ID, true, "content.file.id"); err != nil || got.Ref != a || got.Width != 40 || got.Height != 30 {
		t.Errorf("引用 = %+v %v", got, err)
	}
	turned, err := e.saveApp(t, 1001, "竖拍.jpg", bytes.NewReader(withExif(encodeImage(t, image.NewGray(image.Rect(0, 0, 40, 30)), "jpeg"), 6, binary.BigEndian)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.UseApp(ctx, 1001, turned.ID, true, ""); err != nil || got.Width != 30 || got.Height != 40 {
		t.Errorf("竖拍的宽高 = %+v %v", got, err)
	}
	wantCode(t, errOf(e.svc.UseApp(ctx, 1002, a.ID, false, "")), protocol.CodeNotFound) // 别的应用上传的
	wantCode(t, errOf(e.svc.UseApp(ctx, 1001, 999, false, "")), protocol.CodeNotFound)
	wantCode(t, errOf(e.svc.Info(ctx, 1, a.ID)), protocol.CodeNotFound) // 用户不能直接访问

	text, err := e.saveApp(t, 1001, "说明.txt", strings.NewReader("你好"))
	if err != nil {
		t.Fatal(err)
	}
	fake, err := e.saveApp(t, 1001, "假的.png", strings.NewReader("不是图片"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{text.ID, fake.ID} {
		var fe *Error
		if _, err := e.svc.UseApp(ctx, 1001, id, true, "content.image.id"); !errors.As(err, &fe) || fe.Body.Details["fields"].(map[string]string)["content.image.id"] != "not_image" {
			t.Errorf("当图片引用 = %v", err)
		}
	}
	if _, err := e.svc.UseApp(ctx, 1001, text.ID, false, ""); err != nil {
		t.Errorf("当文件引用 = %v", err)
	}
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestAppFileRejected(t *testing.T) {
	e := newEnv(t)
	st := settings.DefaultMessages()
	st.MaxFileSize, st.TypeRule, st.Extensions = 2<<20, protocol.FileTypeRuleBlacklist, []string{"exe"}
	e.svc.settings = settings.Static(st)
	for _, c := range []struct {
		name, file, want string
		body             io.Reader
	}{
		{"空的", "a.txt", protocol.CodeInvalidRequest, strings.NewReader("")},
		{"传到一半断开", "a.txt", protocol.CodeInvalidRequest, io.MultiReader(strings.NewReader("一半"), broken{})},
		{"类型不许", "a.exe", protocol.CodeFileTypeNotAllowed, strings.NewReader("MZ")},
		{"名称不对", "a/b.txt", protocol.CodeInvalidRequest, strings.NewReader("a")},
		{"太大", "a.txt", protocol.CodeFileTooLarge, bytes.NewReader(make([]byte, 2<<20+1))},
	} {
		_, err := e.saveApp(t, 1001, c.file, c.body)
		t.Run(c.name, func(t *testing.T) { wantCode(t, err, c.want) })
	}
	if n := e.blobFiles(t); n != 0 {
		t.Errorf("没成功的留下了 %d 个文件", n)
	}
	if _, err := e.saveApp(t, 1001, "刚好.txt", bytes.NewReader(make([]byte, 2<<20))); err != nil {
		t.Errorf("刚好到上限 = %v", err)
	}
}
