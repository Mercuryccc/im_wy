package file

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Disk 是数据目录（技术设计「加密存储」）：
//
//	keys/kek              主密钥
//	tmp/                  上传中的块（已加密）和正在写的 blob
//	blobs/<前两位>/<ID>   加密后的 blob
//
// im-server 和 im-worker 用同一个数据目录。
type Disk struct {
	dir string
	kek *KEK
}

// OpenDisk 打开数据目录 dir：载入主密钥，建好 tmp 和 blobs 目录。
func OpenDisk(dir string) (*Disk, error) {
	kek, err := LoadKEK(filepath.Join(dir, "keys", "kek"))
	if err != nil {
		return nil, err
	}
	return NewDisk(dir, kek)
}

// NewDisk 用给定的主密钥打开数据目录（测试用）。
func NewDisk(dir string, kek *KEK) (*Disk, error) {
	for _, sub := range []string{"tmp", "blobs"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("建不了数据目录 %s：%w", filepath.Join(dir, sub), err)
		}
	}
	return &Disk{dir: dir, kek: kek}, nil
}

// KEK 返回主密钥。
func (d *Disk) KEK() *KEK { return d.kek }

func (d *Disk) blobPath(id BlobID) string {
	h := id.String()
	return filepath.Join(d.dir, "blobs", h[:2], h)
}

// BlobReader 是打开的 blob，用完要 Close。
type BlobReader struct {
	*Reader
	f *os.File
}

// Close 关闭文件。
func (b *BlobReader) Close() error { return b.f.Close() }

// OpenBlob 打开 blob 供解密读取。size 是数据库里记的明文字节数；磁盘上的长度对不上（被截断或追加）时返回 ErrCorrupt。
func (d *Disk) OpenBlob(id BlobID, wrapped []byte, size int64) (*BlobReader, error) {
	dek, err := d.kek.Unwrap(id, wrapped)
	if err != nil {
		return nil, err
	}
	s, err := newSealer(id, dek)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(d.blobPath(id))
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && st.Size() != EncryptedSize(size) {
		err = ErrCorrupt
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &BlobReader{Reader: newReader(f, s, size), f: f}, nil
}

// PutBlob 把 data 加密存成一个新 blob（缩略图、抽取的正文这类派生内容），返回 blob ID 和包装后的数据密钥。
// 先写进 tmp、落盘后再改名到 blobs，中途失败不会留下不完整的 blob。
func (d *Disk) PutBlob(data []byte) (BlobID, []byte, error) {
	id, wrapped, _, err := d.PutBlobFrom(bytes.NewReader(data))
	return id, wrapped, err
}

// PutBlobFrom 同 PutBlob，内容从 r 边读边加密，不用先知道长度；另外返回明文字节数。r 出错时不留下 blob。
func (d *Disk) PutBlobFrom(r io.Reader) (BlobID, []byte, int64, error) {
	id, dek := NewBlobID(), NewDEK()
	s, err := newSealer(id, dek)
	if err != nil {
		return id, nil, 0, err
	}
	tmp, err := os.CreateTemp(filepath.Join(d.dir, "tmp"), "blob-*")
	if err != nil {
		return id, nil, 0, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // 改名成功后删不到，忽略
	size, err := sealAll(tmp, s, r)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err == nil {
		err = d.place(tmp.Name(), id)
	}
	if err != nil {
		return id, nil, 0, err
	}
	return id, d.kek.Wrap(id, dek), size, nil
}

// place 把写好的 blob 文件改名到它在 blobs 下的位置。
func (d *Disk) place(src string, id BlobID) error {
	dst := d.blobPath(id)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// uploadDir 是上传会话的临时目录：收到的块（已加密）和完成时拼成的 blob。
func (d *Disk) uploadDir(id []byte) string {
	return filepath.Join(d.dir, "tmp", "up-"+hex.EncodeToString(id))
}

// RemoveUpload 删除上传会话的临时目录；目录不在时不算错误。
func (d *Disk) RemoveUpload(id []byte) error { return os.RemoveAll(d.uploadDir(id)) }

// RemoveBlob 删除 blob 文件；文件已经不在时不算错误。
func (d *Disk) RemoveBlob(id BlobID) error {
	err := os.Remove(d.blobPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
