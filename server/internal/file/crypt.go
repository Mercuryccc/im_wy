// Package file 是文件模块（docs/api/http/files.md、stickers.md；技术设计「文件服务与 Office 预览」）：
// 上传会话、分块与秒传、加密存储、下载与权限、缩略图与正文抽取、收藏表情。
//
// 加密存储（技术设计「加密存储」）：
//   - 每个 blob 一把随机的 256 位数据密钥（DEK），用主密钥（KEK）以 AES-256-GCM 包装后存进 blobs.dek_wrapped；
//     KEK 放在数据目录的 keys/kek，服务启动时载入，轮换时只重新包装 DEK。
//   - 明文按 1 MB 分段，每段独立 AES-256-GCM；附加数据含 blob ID、段序号和末段标记，段被调换、截断都能发现。
//   - 每段用随机 nonce（不用段序号）：同一段重写（重传的块、哈希不对后重写）也不会重用 nonce。
package file

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// 分段格式。
const (
	// SegmentSize 是分段的明文长度，最后一段可以更短。
	SegmentSize = 1 << 20
	nonceSize   = 12
	tagSize     = 16
	// SegmentOverhead 是每段密文比明文多出的字节：nonce 和 tag。
	SegmentOverhead = nonceSize + tagSize
	keySize         = 32
	wrapVersion     = 1 // dek_wrapped 的格式版本
)

// ErrCorrupt 是密文被改动、调换或截断，或用错了密钥。
var ErrCorrupt = errors.New("file: 文件密文校验失败")

// BlobID 是 blob 的 ID：随机 UUID，存 BINARY(16)；磁盘上的文件名是它的 32 位十六进制，不暴露内容哈希。
type BlobID [16]byte

// NewBlobID 返回随机的 blob ID（UUID 第 4 版）。
func NewBlobID() BlobID {
	var id BlobID
	_, _ = rand.Read(id[:]) // crypto/rand.Read 不会返回错误
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return id
}

func (id BlobID) String() string { return hex.EncodeToString(id[:]) }

// SegmentCount 是 size 字节的明文分成的段数；size 至少为 1。
func SegmentCount(size int64) int64 { return (size + SegmentSize - 1) / SegmentSize }

// EncryptedSize 是 size 字节的明文加密后在磁盘上的字节数。
func EncryptedSize(size int64) int64 { return size + SegmentCount(size)*SegmentOverhead }

// KEK 是主密钥。
type KEK struct{ aead cipher.AEAD }

// NewKEK 用 32 字节的密钥建立主密钥。
func NewKEK(key []byte) (*KEK, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("file: 主密钥应为 %d 字节，实际 %d 字节", keySize, len(key))
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return &KEK{aead: aead}, nil
}

// LoadKEK 读主密钥文件：32 字节随机数的标准 Base64，可带结尾换行。文件由 imctl install 生成，
// 不存在时返回错误，不自动生成（换了主密钥，已有的文件就再也打不开了）。
func LoadKEK(path string) (*KEK, error) {
	b, err := os.ReadFile(path) //nolint:gosec // 路径来自配置
	if err != nil {
		return nil, fmt.Errorf("读不到主密钥文件 %s（由 imctl install 生成；本机开发可用 openssl rand -base64 32 生成）：%w", path, err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("主密钥文件 %s 不是 Base64：%w", path, err)
	}
	return NewKEK(key)
}

// NewDEK 返回一把新的数据密钥。
func NewDEK() []byte {
	k := make([]byte, keySize)
	_, _ = rand.Read(k)
	return k
}

// Wrap 用主密钥包装 blob 的数据密钥：格式版本（1 字节）‖ nonce ‖ 密文。附加数据是 blob ID，包装结果不能挪给别的 blob。
func (k *KEK) Wrap(blob BlobID, dek []byte) []byte {
	out := make([]byte, 1+nonceSize, 1+nonceSize+len(dek)+tagSize)
	out[0] = wrapVersion
	_, _ = rand.Read(out[1:])
	return k.aead.Seal(out, out[1:], dek, blob[:])
}

// Unwrap 解开 Wrap 的结果。
func (k *KEK) Unwrap(blob BlobID, wrapped []byte) ([]byte, error) {
	if len(wrapped) != 1+nonceSize+keySize+tagSize || wrapped[0] != wrapVersion {
		return nil, ErrCorrupt
	}
	dek, err := k.aead.Open(nil, wrapped[1:1+nonceSize], wrapped[1+nonceSize:], blob[:])
	if err != nil {
		return nil, ErrCorrupt
	}
	return dek, nil
}

// Seal 用主密钥加密一小段要存库的数据（例如导入后暂存的初始密码）。ad 说明用途和属于哪条记录，解密时要相同。
func (k *KEK) Seal(ad string, plain []byte) []byte {
	out := make([]byte, 1+nonceSize, 1+nonceSize+len(plain)+tagSize)
	out[0] = wrapVersion
	_, _ = rand.Read(out[1:])
	return k.aead.Seal(out, out[1:], plain, []byte("sealed:"+ad))
}

// Open 解开 Seal 的结果。
func (k *KEK) Open(ad string, sealed []byte) ([]byte, error) {
	if len(sealed) < 1+nonceSize+tagSize || sealed[0] != wrapVersion {
		return nil, ErrCorrupt
	}
	plain, err := k.aead.Open(nil, sealed[1:1+nonceSize], sealed[1+nonceSize:], []byte("sealed:"+ad))
	if err != nil {
		return nil, ErrCorrupt
	}
	return plain, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealer 加密、解密一个 blob 的分段；可并发使用。
type sealer struct {
	aead cipher.AEAD
	blob BlobID
}

func newSealer(blob BlobID, dek []byte) (*sealer, error) {
	aead, err := newAEAD(dek)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead, blob: blob}, nil
}

// segmentAD 是第 index 段的附加数据：blob ID ‖ 段序号（8 字节大端）‖ 末段标记。
type segmentAD [16 + 8 + 1]byte

func (s *sealer) adFor(index int64, last bool) segmentAD {
	var ad segmentAD
	copy(ad[:16], s.blob[:])
	binary.BigEndian.PutUint64(ad[16:24], uint64(index)) //nolint:gosec // 段序号不为负
	if last {
		ad[24] = 1
	}
	return ad
}

// seal 把第 index 段的明文加密追加到 dst。
func (s *sealer) seal(dst, plain []byte, index int64, last bool) []byte {
	n := len(dst)
	dst = append(dst, make([]byte, nonceSize)...)
	_, _ = rand.Read(dst[n:])
	ad := s.adFor(index, last)
	return s.aead.Seal(dst, dst[n:n+nonceSize], plain, ad[:])
}

// open 解密第 index 段，明文追加到 dst。
func (s *sealer) open(dst, seg []byte, index int64, last bool) ([]byte, error) {
	if len(seg) < SegmentOverhead {
		return nil, ErrCorrupt
	}
	ad := s.adFor(index, last)
	out, err := s.aead.Open(dst, seg[:nonceSize], seg[nonceSize:], ad[:])
	if err != nil {
		return nil, ErrCorrupt
	}
	return out, nil
}
