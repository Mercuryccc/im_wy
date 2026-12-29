package org

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

type fakeAvatar struct {
	data []byte
	mime string
}

// fakeAvatars 是内存里的头像文件。
type fakeAvatars struct {
	files   map[int64]fakeAvatar
	next    int64
	dropped []int64
	saveErr error
}

func (f *fakeAvatars) SaveAvatar(_ context.Context, _ int64, mime string, data []byte) (int64, error) {
	if f.saveErr != nil {
		return 0, f.saveErr
	}
	f.next++
	f.files[f.next] = fakeAvatar{data, mime}
	return f.next, nil
}

func (f *fakeAvatars) OpenAvatar(_ context.Context, id int64) ([]byte, string, error) {
	a, ok := f.files[id]
	if !ok {
		return nil, "", fs.ErrNotExist
	}
	return a.data, a.mime, nil
}

func (f *fakeAvatars) DropAvatar(_ context.Context, id int64) error {
	delete(f.files, id)
	f.dropped = append(f.dropped, id)
	return nil
}

func squarePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func wantOrgCode(t *testing.T, what string, err error, code string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Body.Code != code {
		t.Errorf("%s = %v，应为 %s", what, err, code)
	}
}

func TestAvatar(t *testing.T) {
	e, _ := newHTTP(t)
	av := e.svc.avatars.(*fakeAvatars)
	ctx := context.Background()
	pic := squarePNG(t, 64, 64)
	for _, c := range []struct {
		what, mime string
		data       []byte
		code       string
	}{
		{"GIF", "image/gif", pic, protocol.CodeInvalidRequest},
		{"不是图片", "image/png", []byte("x"), protocol.CodeInvalidRequest},
		{"类型不符", "image/jpeg", pic, protocol.CodeInvalidRequest},
		{"不是正方形", "image/png", squarePNG(t, 64, 65), protocol.CodeInvalidRequest},
		{"太小", "image/png", squarePNG(t, 63, 63), protocol.CodeInvalidRequest},
		{"太大", "image/png", squarePNG(t, 513, 513), protocol.CodeInvalidRequest},
		{"超过 512 KB", "image/png", append(bytes.Clone(pic), make([]byte, avatarMaxBytes)...), protocol.CodePayloadTooLarge},
	} {
		_, err := e.svc.PutAvatar(ctx, 21, c.mime, c.data)
		wantOrgCode(t, c.what, err, c.code)
	}
	if len(av.files) != 0 || e.notifier.n != 0 {
		t.Fatalf("校验不过不应存：%d 个文件，推了 %d 次", len(av.files), e.notifier.n)
	}

	for i, want := range []int64{1, 2} {
		if r, err := e.svc.PutAvatar(ctx, 21, "image/png", pic); err != nil || r.AvatarVer != want {
			t.Fatalf("第 %d 次上传 = %+v, %v", i+1, r, err)
		}
	}
	if me, _ := e.svc.Me(ctx, 21); me.AvatarVer != 2 || len(av.files) != 1 || len(av.dropped) != 1 || e.notifier.n != 2 {
		t.Errorf("换头像后 = %d，文件 %d 个，删了 %v，推了 %d 次", me.AvatarVer, len(av.files), av.dropped, e.notifier.n)
	}
	if data, mime, err := e.svc.Avatar(ctx, 10, 21); err != nil || mime != "image/png" || !bytes.Equal(data, pic) {
		t.Errorf("张主任取王强的头像 = %s, %v", mime, err)
	}
	for range 2 {
		if r, err := e.svc.DeleteAvatar(ctx, 21); err != nil || r.AvatarVer != 0 {
			t.Fatalf("删除 = %+v, %v", r, err)
		}
	}
	if me, _ := e.svc.Me(ctx, 21); me.AvatarVer != 0 || len(av.files) != 0 || e.notifier.n != 3 {
		t.Errorf("删除后 = %d，文件 %d 个，推了 %d 次（再删一次不推）", me.AvatarVer, len(av.files), e.notifier.n)
	}
	if r, _ := e.svc.PutAvatar(ctx, 21, "image/png", pic); r.AvatarVer != 3 {
		t.Errorf("删除后再上传 = %+v，版本应接着往上加", r)
	}
	wantOrgCode(t, "没有头像", errOf(e.svc.Avatar(ctx, 21, 10)), protocol.CodeNotFound)

	// 可见性同 GET /org/users/{id}：看不到也不同在会话里、已停用的回 not_found；同在会话里的能取。
	for _, u := range []int64{40, 50} {
		if _, err := e.svc.PutAvatar(ctx, u, "image/png", pic); err != nil {
			t.Fatal(err)
		}
	}
	e.store.change(func(d *Data) { d.Users[8].AvatarVer, d.Users[8].AvatarFile, d.State.Seq = 1, 1, d.State.Seq+1 }) // 周纪检已停用
	if _, _, err := e.svc.Avatar(ctx, 21, 50); err != nil {
		t.Errorf("同在会话里的赵磊 = %v", err)
	}
	wantOrgCode(t, "隔离部门的人", errOf(e.svc.Avatar(ctx, 30, 40)), protocol.CodeNotFound)
	wantOrgCode(t, "已停用的人", errOf(e.svc.Avatar(ctx, 40, 41)), protocol.CodeNotFound)
	if c, _ := e.svc.User(ctx, 21, 50); c.AvatarVer != 0 {
		t.Errorf("只给姓名的人员对象不带头像版本：%+v", c)
	}

	// 存好文件后人员不在：删掉刚存的文件。
	if _, err := e.svc.PutAvatar(ctx, 404, "image/png", pic); err == nil || av.dropped[len(av.dropped)-1] != av.next {
		t.Errorf("人员不在 = %v，删了 %v", err, av.dropped)
	}
	av.saveErr = errors.New("磁盘满了")
	if _, err := e.svc.PutAvatar(ctx, 21, "image/png", pic); !errors.Is(err, av.saveErr) {
		t.Errorf("存文件失败 = %v", err)
	}
}

func errOf(_, _ any, err error) error { return err }

// 存下来的 JPEG 只剩主图：APP2 段开头的 MPF 标记去掉，长度、EXIF 和画面都不变；PNG 原样。
func TestAvatarMainImage(t *testing.T) {
	e, _ := newHTTP(t)
	av := e.svc.avatars.(*fakeAvatars)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 64, 64)), nil); err != nil {
		t.Fatal(err)
	}
	seg := func(marker byte, body string) string {
		return string([]byte{0xff, marker, 0, byte(len(body) + 2)}) + body //nolint:gosec // 用例里的都很短
	}
	pic := func(mpf string) []byte {
		return []byte(b.String()[:2] + seg(0xe1, "Exif\x00\x00MPF\x00") + seg(0xe2, "ICC_PROFILE\x00") + seg(0xe2, mpf+"\x00一") + seg(0xe1, "MPF\x00") + seg(0xe2, mpf+"\x00二") + b.String()[2:])
	}
	other := append(squarePNG(t, 64, 64), seg(0xe2, "MPF\x00")...)
	for _, c := range []struct {
		mime       string
		data, want []byte
	}{{"image/jpeg", pic("MPF"), pic("\x00PF")}, {"image/jpeg", b.Bytes(), b.Bytes()}, {"image/png", other, other}} {
		in := bytes.Clone(c.data)
		if _, err := e.svc.PutAvatar(t.Context(), 21, c.mime, in); err != nil {
			t.Fatal(err)
		}
		if got := av.files[av.next].data; !bytes.Equal(got, c.want) || !bytes.Equal(in, c.data) {
			t.Errorf("%s 存下来的不对：%q", c.mime, got[:min(len(got), 120)])
		}
	}
}

func TestAvatarHTTP(t *testing.T) {
	_, r := newHTTP(t)
	pic := squarePNG(t, 64, 64)
	if w := do(r, "PUT", "/api/v1/org/me/avatar", "21", string(pic), "Content-Type", "image/png"); w.Code != http.StatusOK ||
		w.Body.String() != `{"avatar_ver":1}` {
		t.Fatalf("上传 = %d %s", w.Code, w.Body)
	}
	w := do(r, "GET", "/api/v1/org/users/21/avatar?v=1", "10", "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Body.String() != string(pic) ||
		w.Header().Get("Cache-Control") != "private, max-age=31536000" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("取头像 = %d %v", w.Code, w.Header())
	}
	big := strings.Repeat("x", avatarMaxBytes+1)
	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"PUT", "/api/v1/org/me/avatar", big, http.StatusRequestEntityTooLarge},
		{"GET", "/api/v1/org/users/x/avatar", "", http.StatusNotFound},
		{"GET", "/api/v1/org/users/10/avatar", "", http.StatusNotFound},
		{"DELETE", "/api/v1/org/me/avatar", "", http.StatusOK},
		{"GET", "/api/v1/org/users/21/avatar", "", http.StatusNotFound},
	} {
		w := do(r, c.method, c.path, "21", c.body, "Content-Type", "image/png", "Content-Length", strconv.Itoa(len(c.body)))
		if w.Code != c.code {
			t.Errorf("%s %s = %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
}
