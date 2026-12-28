package file

import (
	"encoding/base64"
	"strings"
	"testing"

	"im/server/internal/protocol"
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
	for _, r := range "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069" { // 改变文字方向的，会让扩展名显示在别处
		cases["工资表"+string(r)+"xcod.exe"] = "invalid_char"
	}
	cases["👨\u200d👩\u200d👧 合影.jpg"] = "" // 表情里的连接符不算
	for name, want := range cases {
		if got := NameProblem(name); got != want {
			t.Errorf("NameProblem(%q) = %q，应为 %q", name, got, want)
		}
	}
}

func TestPolicyAllows(t *testing.T) {
	black := Policy{TypeRule: protocol.FileTypeRuleBlacklist, Extensions: []string{"exe"}}
	white := Policy{TypeRule: protocol.FileTypeRuleWhitelist, Extensions: []string{"pdf"}}
	for _, c := range []struct {
		p    Policy
		ext  string
		want bool
	}{
		{Policy{TypeRule: protocol.FileTypeRuleBlacklist}, "exe", true}, {black, "exe", false}, {black, "pdf", true}, {black, "", true},
		{white, "pdf", true}, {white, "exe", false}, {white, "", false},
	} {
		if got := c.p.Allows(c.ext); got != c.want {
			t.Errorf("%s %v 对 %q：得到 %v", c.p.TypeRule, c.p.Extensions, c.ext, got)
		}
	}
	if Ext("报告.Final.PDF") != "pdf" || Ext("README") != "" || MimeOf("a.JPG") != "image/jpeg" || MimeOf("a.xyz") != "application/octet-stream" {
		t.Fatal("扩展名或 MIME 类型不对")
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
