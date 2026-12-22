package file

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestNameProblem(t *testing.T) {
	cases := map[string]string{
		"V1 技术设计.docx":            "",
		"":                        "required",
		"a/b.txt":                 "invalid_char",
		`a\b.txt`:                 "invalid_char",
		"what?.txt":               "invalid_char",
		"tab\there.txt":           "invalid_char",
		strings.Repeat("文", 255):  "",
		strings.Repeat("文", 256):  "too_long",
		string([]byte{0xff, 'a'}): "invalid_char",
	}
	for name, want := range cases {
		if got := NameProblem(name); got != want {
			t.Errorf("NameProblem(%q) = %q，应为 %q", name, got, want)
		}
	}
}

// files.md 的例子：共 10 块，已收到第 0、1、2、5 块 → 0xE4 0x00 → "5AA="。
func TestBitmap(t *testing.T) {
	b := newBitmap(chunkCount(10*ChunkSize-1, ChunkSize))
	for _, i := range []int64{0, 1, 2, 5, 2} {
		b.set(i)
	}
	if got := base64.StdEncoding.EncodeToString(b); got != "5AA=" {
		t.Fatalf("位图 = %q，应为 5AA=", got)
	}
	if b.count(10) != 4 || !b.has(5) || b.has(9) {
		t.Fatal("位图的计数或查询不对")
	}
	if !isSHA256(strings.Repeat("a1", 32)) || isSHA256(strings.Repeat("A1", 32)) || isSHA256("a1") {
		t.Fatal("SHA-256 格式检查不对")
	}
}
