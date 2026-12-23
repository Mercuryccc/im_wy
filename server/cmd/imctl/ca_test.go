package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCACmd(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := caCmd(append(args, "--data-dir", dir), &b)
		return b.String(), err
	}
	if _, err := run("show"); err == nil {
		t.Error("还没有证书时 show 应该报错")
	}
	out, err := run("init", "--host", "im.example.internal", "--host", "192.0.2.10")
	if err != nil || !strings.Contains(out, "im.example.internal、192.0.2.10") || !strings.Contains(out, "SHA-256") {
		t.Fatalf("init = %q %v", out, err)
	}
	if _, err := run("init", "--host", "im.example.internal"); err == nil {
		t.Error("不能覆盖已有的证书")
	}
	if out, err := run("server-cert", "--host", "new.example.internal"); err != nil || !strings.Contains(out, "服务器证书：new.example.internal，") {
		t.Errorf("server-cert = %q %v", out, err)
	}
	for _, args := range [][]string{{}, {"nope"}, {"init", "extra"}} {
		if err := caCmd(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v 应该报错", args)
		}
	}
}
