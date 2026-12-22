package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// 压测真实 imserver 用的账号：500 人各两个终端，直接写进临时数据库并签发访问令牌，不走登录（登录要算密码哈希，不在这里测）。

// Device 是一个已登录的终端，写进 devices.json 给 k6 和上传用。
type Device struct {
	User   int          `json:"user"`
	Device string       `json:"device"`
	Token  string       `json:"token"`
	Convs  []DeviceConv `json:"convs"` // 本人能发言的会话
}

// DeviceConv 的 Expect 是在这个会话里发一条消息，应当收到推送的连接数：全体成员的两个终端，减去发送的这一个。
type DeviceConv struct {
	ID     int `json:"id"`
	Expect int `json:"expect"`
}

// seed 把建账号、会话和登录状态的 SQL 写到 dir/seed.sql，令牌写到 dir/devices.json。
func seed(dir string) error {
	w := NewWorld(1)
	f, err := os.OpenFile(filepath.Join(dir, "seed.sql"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	out := bufio.NewWriter(f)
	p := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) } // 出错由最后的 Flush 报
	p("SET NAMES utf8mb4; SET @now = UTC_TIMESTAMP(3); SET @later = @now + INTERVAL 1 DAY; START TRANSACTION;")
	p("INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1);")
	p("INSERT INTO departments (id, name, path, source, org_seq, created_at, updated_at) VALUES (1, '压测单位', '/1/', 'manual', 1, @now, @now);")

	convs := make([][]DeviceConv, numUsers+1)
	pairs := map[[2]int]bool{}
	for c := 1; c < len(w.Members); c++ {
		m := w.Members[c]
		typ, key := "group", "NULL"
		if c >= firstDirect {
			pair := [2]int{m[0].User, m[1].User}
			if pairs[pair] { // 两个人之间只能有一个单聊
				continue
			}
			pairs[pair] = true
			typ, key = "direct", fmt.Sprintf("'%d:%d'", pair[0], pair[1])
		}
		p("INSERT INTO conversations (id, type, direct_key, name, created_at, updated_at) VALUES (%d, '%s', %s, '压测 %d', @now, @now);", c, typ, key, c)
		for _, x := range m {
			p("INSERT INTO conversation_members (conv_id, user_id, joined_at) VALUES (%d, %d, @now);", c, x.User)
			if c >= firstDept || x.User%10 == 0 { // 全员群一条要推给近千个终端，只让一成的人往里发
				convs[x.User] = append(convs[x.User], DeviceConv{ID: c, Expect: 2*len(m) - 1})
			}
		}
	}
	var devices []Device
	for u := 1; u <= numUsers; u++ {
		p("INSERT INTO users (id, username, display_name, employee_no, password_hash, source, org_seq, created_at, updated_at) VALUES (%d, 'BENCH%04d', '%s', 'BENCH%04d', '!', 'manual', 1, @now, @now);",
			u, u, w.Names[u], u)
		p("INSERT INTO user_departments (user_id, dept_id, is_primary, org_seq) VALUES (%d, 1, TRUE, 1);", u)
		for _, platform := range []string{"windows", "web"} {
			d := Device{User: u, Device: "dv_" + random(16), Token: "at_" + random(32), Convs: convs[u]}
			sum := sha256.Sum256([]byte(d.Token))
			p("INSERT INTO devices (id, user_id, platform, created_at, updated_at) VALUES ('%s', %d, '%s', @now, @now);", d.Device, u, platform)
			p("INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at) VALUES (RANDOM_BYTES(16), '%s', %d, RANDOM_BYTES(32), @later, X'%s', @later, @now);",
				d.Device, u, hex.EncodeToString(sum[:]))
			devices = append(devices, d)
		}
	}
	p("COMMIT;")
	if err := out.Flush(); err != nil {
		return err
	}
	data, err := json.Marshal(devices)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "devices.json"), data, 0o600)
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read 不会返回错误
	return base64.RawURLEncoding.EncodeToString(b)
}
