package file

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func testDisk(t *testing.T) *Disk {
	t.Helper()
	kek, err := NewKEK(bytes.Repeat([]byte{7}, keySize))
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDisk(t.TempDir(), kek)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func TestLoadKEK(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kek")
	if _, err := LoadKEK(path); err == nil {
		t.Fatal("主密钥文件不存在时应报错，不能自动生成")
	}
	key := randBytes(keySize)
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kek, err := LoadKEK(path)
	if err != nil {
		t.Fatal(err)
	}
	id := NewBlobID()
	dek := NewDEK()
	got, err := kek.Unwrap(id, kek.Wrap(id, dek))
	if err != nil || !bytes.Equal(got, dek) {
		t.Fatalf("包装后解不开：%v", err)
	}
	if _, err := kek.Unwrap(NewBlobID(), kek.Wrap(id, dek)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("挪给别的 blob 的数据密钥应解不开，得到 %v", err)
	}
}

func TestSeal(t *testing.T) {
	k, err := NewKEK(make([]byte, keySize))
	if err != nil {
		t.Fatal(err)
	}
	sealed := k.Seal("a/1", []byte("明文"))
	if got, err := k.Open("a/1", sealed); err != nil || string(got) != "明文" || bytes.Contains(sealed, []byte("明文")) {
		t.Errorf("Open = %q %v", got, err)
	}
	flipped := bytes.Clone(sealed)
	flipped[len(flipped)-1] ^= 1
	for name, c := range map[string]struct {
		ad   string
		data []byte
	}{"用途不同": {"a/2", sealed}, "改过": {"a/1", flipped}, "太短": {"a/1", sealed[:20]}, "空": {"a/1", nil}} {
		if _, err := k.Open(c.ad, c.data); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s = %v", name, err)
		}
	}
}

func TestBlobRoundTrip(t *testing.T) {
	d := testDisk(t)
	for _, size := range []int{1, SegmentSize - 1, SegmentSize, SegmentSize + 1, 3*SegmentSize + 5} {
		data := randBytes(size)
		id, wrapped, err := d.PutBlob(data)
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(d.blobPath(id))
		if err != nil || st.Size() != EncryptedSize(int64(size)) {
			t.Fatalf("size %d：磁盘上的长度不对：%v", size, err)
		}
		raw, _ := os.ReadFile(d.blobPath(id))
		if size >= 64 && bytes.Contains(raw, data[:64]) { // 太短的明文会和随机密文碰巧相同
			t.Fatalf("size %d：磁盘上出现了明文", size)
		}
		r, err := d.OpenBlob(id, wrapped, int64(size))
		if err != nil {
			t.Fatal(err)
		}
		var all bytes.Buffer
		if _, err := r.Copy(&all, 0, int64(size)); err != nil || !bytes.Equal(all.Bytes(), data) {
			t.Fatalf("size %d：整读不一致：%v", size, err)
		}
		off, n := int64(size)/3, int64(size)/2 // 跨段的区间
		var part bytes.Buffer
		if _, err := r.Copy(&part, off, n); err != nil || !bytes.Equal(part.Bytes(), data[off:off+n]) {
			t.Fatalf("size %d：区间 [%d,%d) 不一致：%v", size, off, off+n, err)
		}
		_ = r.Close()
	}
}

// 调换、截断、改动分段都要被发现。
func TestBlobTamper(t *testing.T) {
	d := testDisk(t)
	size := 3 * SegmentSize
	data := randBytes(size)
	id, wrapped, err := d.PutBlob(data)
	if err != nil {
		t.Fatal(err)
	}
	path := d.blobPath(id)
	orig, _ := os.ReadFile(path) //nolint:gosec // 测试的临时目录
	seg := SegmentSize + SegmentOverhead
	readAll := func(claimed int64) error {
		r, err := d.OpenBlob(id, wrapped, claimed)
		if err != nil {
			return err
		}
		defer func() { _ = r.Close() }()
		_, err = r.Copy(new(bytes.Buffer), 0, claimed)
		return err
	}
	cases := map[string]struct {
		disk    func() []byte
		claimed int64
	}{
		"改动一个字节": {func() []byte { b := bytes.Clone(orig); b[seg+100] ^= 1; return b }, int64(size)},
		"调换前两段": {func() []byte {
			b := bytes.Clone(orig)
			copy(b[:seg], orig[seg:2*seg])
			copy(b[seg:2*seg], orig[:seg])
			return b
		}, int64(size)},
		"截掉最后一段":     {func() []byte { return bytes.Clone(orig[:2*seg]) }, int64(size)},
		"截断后按两段读":    {func() []byte { return bytes.Clone(orig[:2*seg]) }, 2 * SegmentSize}, // 第二段没有末段标记
		"截断最后一段的一部分": {func() []byte { return bytes.Clone(orig[:len(orig)-10]) }, int64(size)},
	}
	for name, c := range cases {
		if err := os.WriteFile(path, c.disk(), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := readAll(c.claimed); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s：应返回 ErrCorrupt，得到 %v", name, err)
		}
	}
	if err := os.WriteFile(path, orig, 0o600); err != nil { //nolint:gosec // 测试的临时目录
		t.Fatal(err)
	}
	if err := readAll(int64(size)); err != nil {
		t.Fatalf("还原后应能读：%v", err)
	}
	other := NewBlobID() // 密文挪给另一个 blob（附加数据里的 blob ID 不同）
	if err := d.place(path, other); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OpenBlob(other, wrapped, int64(size)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("挪到别的 blob ID 下应解不开，得到 %v", err)
	}
}

// 块从它在 blob 里的位置开始加密，几个块的密文首尾相接就是整个 blob。
func TestSegmentWriterChunks(t *testing.T) {
	d := testDisk(t)
	id, dek := NewBlobID(), NewDEK()
	s, err := newSealer(id, dek)
	if err != nil {
		t.Fatal(err)
	}
	const chunk = 2 * SegmentSize
	data := randBytes(2*chunk + 7) // 3 块，5 段
	last := SegmentCount(int64(len(data))) - 1
	var blob bytes.Buffer
	for start := 0; start < len(data); start += chunk {
		var c bytes.Buffer
		w := newSegmentWriter(&c, s, int64(start/SegmentSize), last)
		if _, err := w.Write(data[start:min(start+chunk, len(data))]); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		blob.Write(c.Bytes())
	}
	if err := os.MkdirAll(filepath.Dir(d.blobPath(id)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.blobPath(id), blob.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := d.OpenBlob(id, d.KEK().Wrap(id, dek), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	var got bytes.Buffer
	if _, err := r.Copy(&got, 0, int64(len(data))); err != nil || !bytes.Equal(got.Bytes(), data) {
		t.Fatalf("拼起来的 blob 读出来不一致：%v", err)
	}

	// 不是最后一块却不满一段、写过了最后一段，都报错
	w := newSegmentWriter(new(bytes.Buffer), s, 0, last)
	_, _ = w.Write(data[:10])
	if err := w.Close(); !errors.Is(err, errSegmentLength) {
		t.Fatalf("中间的段不满 1 MB 应报错，得到 %v", err)
	}
	w = newSegmentWriter(new(bytes.Buffer), s, last, last)
	if _, err := w.Write(data[:SegmentSize+1]); !errors.Is(errors.Join(err, w.Close()), errSegmentLength) {
		t.Fatalf("超出最后一段应报错，得到 %v", err)
	}
}

// PutBlobFrom 不知道长度也能存对；读到一半出错时不留下 blob。
func TestPutBlobFrom(t *testing.T) {
	d := testDisk(t)
	for _, n := range []int{1, SegmentSize - 1, SegmentSize, SegmentSize + 1, 3 * SegmentSize} {
		data := randBytes(n)
		id, wrapped, size, err := d.PutBlobFrom(iotest.HalfReader(bytes.NewReader(data)))
		if err != nil || size != int64(n) {
			t.Fatalf("%d 字节 = %d, %v", n, size, err)
		}
		r, err := d.OpenBlob(id, wrapped, size)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if _, err := r.Copy(&out, 0, size); err != nil || !bytes.Equal(out.Bytes(), data) {
			t.Errorf("%d 字节读回来不对：%v", n, err)
		}
		_ = r.Close()
	}
	files := func() (n int) {
		_ = filepath.WalkDir(d.dir, func(_ string, e fs.DirEntry, _ error) error {
			if !e.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	before := files()
	for name, r := range map[string]io.Reader{"空的": bytes.NewReader(nil),
		"传到一半断开":  io.MultiReader(bytes.NewReader(randBytes(SegmentSize+9)), iotest.ErrReader(io.ErrUnexpectedEOF)),
		"正好在段尾断开": io.MultiReader(bytes.NewReader(randBytes(SegmentSize)), iotest.ErrReader(io.ErrUnexpectedEOF))} {
		if _, _, _, err := d.PutBlobFrom(r); err == nil || files() != before {
			t.Errorf("%s = %v，文件 %d 个，应为 %d 个", name, err, files(), before)
		}
	}
}
