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

// 上报没有确认、有人没等到全部已读、没打开的终端收到了成员已读，都算不达标。
func TestReadReport(t *testing.T) {
	run := func(change func([]chatDevice)) bool {
		devices := make([]chatDevice, 10)
		for i := range devices {
			devices[i].Read = &readDevice{Open: i > 0, Sample: i == 1}
			if i > 0 {
				*devices[i].Read = readDevice{Open: true, Sample: i == 1, Marks: 2, Mark: []int64{5, 9}, Reads: 2, Bytes: 2000}
			}
		}
		devices[0].Read.Notices, devices[1].Read.Full = 2, []int64{2010, 2100}
		change(devices)
		return readReport(devices)
	}
	if !run(func([]chatDevice) {}) || !readReport(make([]chatDevice, 3)) {
		t.Error("一次不少、或没有测已读时应达标")
	}
	for what, change := range map[string]func([]chatDevice){
		"少一次确认":     func(d []chatDevice) { d[3].Read.Mark = d[3].Read.Mark[:1] },
		"没等到全部已读":   func(d []chatDevice) { d[1].Read.Full = d[1].Read.Full[:1] },
		"有个终端少收一次":  func(d []chatDevice) { d[2].Read.Reads = 1 },
		"没打开的收到了":   func(d []chatDevice) { d[0].Read.Reads = 1 },
		"一条通知也没发出去": func(d []chatDevice) { d[0].Read.Notices, d[1].Read.Full = 0, nil },
	} {
		if run(change) {
			t.Errorf("%s时应报不达标", what)
		}
	}
}
