package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatReport(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "k6.log")
	write := func(pushed int, up string) {
		var b strings.Builder
		b.WriteString("k6 自己的输出\n")
		for i := range 2 * numUsers {
			fmt.Fprintf(&b, `{"device":"d%d","sent":1,"acked":1,"expected":2,"pushed":%d,"ack":[5],"push":[7,9],"down":[],"up":%s,"errors":{}}`+"\n", i, pushed, up)
		}
		if err := os.WriteFile(log, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(2, "[100]")
	if err := chatReport(log, ""); err != nil {
		t.Error(err)
	}
	write(1, "[100]")
	if err := chatReport(log, ""); err == nil {
		t.Error("少收到推送时应报错")
	}
	restarts := filepath.Join(dir, "restarts")
	_ = os.WriteFile(restarts, []byte("SIGTERM 5000 5500 6000\n"), 0o600)
	write(1, "[100,7400]")
	if err := chatReport(log, restarts); err != nil {
		t.Error(err)
	}
	rs, _ := readRestarts(restarts)
	devices, _ := readChat(log)
	if n, last := rs[0].reconnected(devices); n != 2*numUsers || last != 7400 {
		t.Errorf("重连 = %d %d", n, last)
	}
}
