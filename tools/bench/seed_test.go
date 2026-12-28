package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 两份终端名单：一份 500 人各两个终端，一份 1000 人各一个；应收到的推送数跟着连上的终端数变。
func TestSeedDevices(t *testing.T) {
	dir := t.TempDir()
	if err := seed(dir); err != nil {
		t.Fatal(err)
	}
	w := NewWorld(1)
	for name, x := range map[string]struct{ users, each int }{"devices.json": {numUsers, 2}, "unit.json": {unitUsers, 1}} {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		var devices []Device
		if err := json.Unmarshal(data, &devices); err != nil {
			t.Fatal(err)
		}
		users := map[int]bool{}
		for _, d := range devices {
			users[d.User] = true
			if d.Convs == nil || (len(d.Convs) == 0) != (d.User > numUsers) {
				t.Fatalf("%s：用户 %d 的会话 = %v", name, d.User, d.Convs)
			}
			for _, c := range d.Convs {
				if want := x.each*len(w.Members[c.ID]) - 1; c.Expect != want {
					t.Fatalf("%s：会话 %d 应推给 %d 个终端，写成了 %d", name, c.ID, want, c.Expect)
				}
			}
		}
		if len(users) != x.users || len(devices) != x.users*x.each {
			t.Errorf("%s：%d 人、%d 个终端", name, len(users), len(devices))
		}
	}
}
