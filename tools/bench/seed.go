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

// 压测真实 imserver 用的账号，直接写进临时数据库并签发访问令牌，不走登录（登录要算密码哈希，不在这里测）：
// 500 人各两个终端；另外 500 人各一个终端，只在部门里、不在下面造的会话里，凑成 1000 人的全单位部门群（群由 imserver 自己建）。
const unitUsers = 2 * numUsers

// Device 是一个已登录的终端。devices.json 是前 500 人的 1000 个终端，给 k6 和上传用；unit.json 是 1000 人每人一个。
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

// seed 把建账号、会话和登录状态的 SQL 写到 dir/seed.sql，令牌写到 dir/devices.json 和 dir/unit.json。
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
	var devices, unit []Device
	for u := 1; u <= unitUsers; u++ {
		name, platforms := fmt.Sprintf("压测%d", u), []string{"windows"}
		var mine []DeviceConv
		if u <= numUsers {
			name, platforms, mine = w.Names[u], append(platforms, "web"), convs[u]
		}
		p("INSERT INTO users (id, username, display_name, employee_no, password_hash, source, org_seq, created_at, updated_at) VALUES (%d, 'BENCH%04d', '%s', 'BENCH%04d', '!', 'manual', 1, @now, @now);",
			u, u, name, u)
		p("INSERT INTO user_departments (user_id, dept_id, is_primary, org_seq) VALUES (%d, 1, TRUE, 1);", u)
		for i, platform := range platforms {
			d := Device{User: u, Device: "dv_" + random(16), Token: "at_" + random(32), Convs: mine}
			sum := sha256.Sum256([]byte(d.Token))
			p("INSERT INTO devices (id, user_id, platform, created_at, updated_at) VALUES ('%s', %d, '%s', @now, @now);", d.Device, u, platform)
			p("INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at) VALUES (RANDOM_BYTES(16), '%s', %d, RANDOM_BYTES(32), @later, X'%s', @later, @now);",
				d.Device, u, hex.EncodeToString(sum[:]))
			if u <= numUsers {
				devices = append(devices, d)
			}
			if i == 0 {
				d.Convs = []DeviceConv{} // 没有会话的人也写成空数组，chat.js 要看它的长度
				for _, c := range mine {
					d.Convs = append(d.Convs, DeviceConv{ID: c.ID, Expect: c.Expect / 2}) // 每人只连一个：2n-1 → n-1
				}
				unit = append(unit, d)
			}
		}
	}
	p("COMMIT;")
	if err := out.Flush(); err != nil {
		return err
	}
	for name, list := range map[string][]Device{"devices.json": devices, "unit.json": unit} {
		data, err := json.Marshal(list)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read 不会返回错误
	return base64.RawURLEncoding.EncodeToString(b)
}
