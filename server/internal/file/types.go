package file

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 上传的参数（docs/api/http/files.md「可调的默认值」）。
const (
	ChunkSize      = 8 << 20 // 分块 8 MB，正好 8 段
	UploadParallel = 3
	NameMaxLen     = 255
)

// Ext 是文件名最后一个点之后的部分，小写、不带点；没有扩展名时为空。
func Ext(name string) string { return strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")) }

// imageExts 是支持的图片（files.md「缩略图」「预览」）。
var imageExts = map[string]bool{"jpg": true, "jpeg": true, "png": true, "gif": true, "webp": true, "bmp": true}

// IsImage 报告文件名是不是支持的图片（JPG、PNG、GIF、WebP、BMP）。
func IsImage(name string) bool { return imageExts[Ext(name)] }

// NameProblem 按文件名规则检查：1–255 个字符，不含 / \ : * ? " < > |、控制字符和改变文字方向的字符；合规时返回空，否则返回 fields 里的原因。
func NameProblem(name string) string {
	switch {
	case name == "":
		return "required"
	case !utf8.ValidString(name) || strings.ContainsAny(name, `/\:*?"<>|`):
		return "invalid_char"
	case utf8.RuneCountInString(name) > NameMaxLen:
		return "too_long"
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return "invalid_char"
		}
	}
	return ""
}

// isSHA256 报告 v 是不是 64 位小写十六进制。
func isSHA256(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, r := range v {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// bitmap 是已收到的块位图：第 i 块是第 i/8 个字节从高位数起的第 i%8 位。
type bitmap []byte

func newBitmap(chunks int64) bitmap { return make(bitmap, (chunks+7)/8) }

func (b bitmap) has(i int64) bool { return b[i/8]&(0x80>>(i%8)) != 0 }

func (b bitmap) set(i int64) { b[i/8] |= 0x80 >> (i % 8) }

// count 是位图里前 chunks 块中已收到的块数。
func (b bitmap) count(chunks int64) int64 {
	var n int64
	for i := range chunks {
		if b.has(i) {
			n++
		}
	}
	return n
}

// chunkCount 是 size 字节按 chunkSize 分成的块数。
func chunkCount(size, chunkSize int64) int64 { return (size + chunkSize - 1) / chunkSize }
