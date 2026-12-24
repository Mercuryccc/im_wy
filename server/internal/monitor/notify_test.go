package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/health"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// flaky 发到第 left 条以后开始失败。
type flaky struct {
	Sender
	left int
}

func (f *flaky) Send(ctx context.Context, m im.AppMessage) (im.Message, error) {
	if f.left--; f.left < 0 {
		return im.Message{}, errors.New("发不出去")
	}
	return f.Sender.Send(ctx, m)
}

// cards 返回此人收到的“系统通知”卡片，每条写成“标签 标题”。
func (e *env) cards(t *testing.T, user int) (list []string, last protocol.CardContent) {
	t.Helper()
	rows, err := e.conn.Query("SELECT m.content FROM messages m JOIN conversations c ON c.id = m.conv_id WHERE c.direct_key = ? AND m.sender_kind = 'app' ORDER BY m.seq",
		fmt.Sprintf("app:%d:%d", protocol.AppIDSystemNotice, user))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		last = protocol.CardContent{}
		if err := json.Unmarshal(raw, &last); err != nil {
			t.Fatal(err)
		}
		list = append(list, last.Status.Text+" "+last.Title)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return list, last
}

// 开始、升级为严重、恢复各通知一次，只发给账号正常的系统管理员；中途失败的下一轮接着发，不重复。
func TestNotify(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for i, u := range []struct{ status, role string }{{"active", "sysadmin"}, {"disabled", "sysadmin"}, {"active", "dept_admin"}} {
		e.exec(t, "INSERT INTO users (id, username, display_name, source, password_hash, status, created_at, updated_at) VALUES (?, ?, '某人', 'manual', '', ?, ?, ?)", 10+i, fmt.Sprint("u", i), u.status, t0, t0)
		e.exec(t, "INSERT INTO user_roles (user_id, role, created_at) VALUES (?, ?, ?)", 10+i, u.role, t0)
	}
	e.exec(t, "INSERT INTO user_roles (user_id, role, created_at) VALUES (9, 'sysadmin', ?)", t0)
	send := &flaky{Sender: im.NewAppSender(im.NewStore(e.conn), func() time.Time { return t0 }), left: 100}
	e.svc.Sender, e.svc.Address = send, "https://im.example.internal"
	n := 0
	step := func(tone string, wantErr bool) {
		t.Helper()
		r := round{}
		if tone != "" {
			r.checks = []check{{kind: "disk_usage", subject: "/data", tone: tone, title: "磁盘 /data 已用 83%", detail: "请清理"}}
		}
		if err := e.svc.alerts.step(ctx, r, t0.Add(time.Duration(n)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.notify(ctx); (err != nil) != wantErr {
			t.Errorf("第 %d 次通知 = %v", n, err)
		}
		n++
	}
	want := func(users map[int][]string) {
		t.Helper()
		for u, list := range users {
			if got, _ := e.cards(t, u); !slices.Equal(got, list) {
				t.Errorf("第 %d 次之后 %d 收到 %q，应为 %q", n, u, got, list)
			}
		}
	}
	warn, bad, ok := "警告 磁盘 /data 已用 83%", "严重 磁盘 /data 已用 83%", "已恢复 已恢复：磁盘 /data 已用 83%"
	send.left = 1
	step("warn", true)
	want(map[int][]string{9: {warn}, 10: nil})
	send.left = 100
	step("warn", false)
	step("warn", false)
	want(map[int][]string{9: {warn}, 10: {warn}, 11: nil, 12: nil})
	step("bad", false)
	step("warn", false)
	step("bad", false) // 已经按严重通知过
	want(map[int][]string{9: {warn, bad}, 10: {warn, bad}})
	_, c := e.cards(t, 9)
	if len(c.Fields) != 2 || c.Fields[0].Value != "请清理" || len(c.Buttons) != 1 || c.Buttons[0].URL != "https://im.example.internal/admin/#/overview" {
		t.Errorf("卡片 = %+v", c)
	}
	step("", false)
	step("", false)
	want(map[int][]string{9: {warn, bad, ok}, 10: {warn, bad, ok}, 11: nil, 12: nil})
}

// CPU 超过 85% 满 5 分钟（每 30 秒检查一次）系统管理员才收到卡片，中途降下来过的重新数；连续 2 次不超过才算恢复。
func TestCPUAlertCard(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "INSERT INTO user_roles (user_id, role, created_at) VALUES (9, 'sysadmin', ?)", t0)
	e.svc.Sender = im.NewAppSender(im.NewStore(e.conn), nil)
	e.svc.Health, e.svc.Redis, e.svc.Index = health.New(), fakeRedis{keys: map[string]string{}}, nil
	n := 0
	look := func(times int, percent float64, want ...string) {
		t.Helper()
		for range times {
			v := &protocol.MonitorOverview{Host: protocol.MonitorHost{Name: "server-a", CPUCores: 16, CPUPercent: percent}}
			if err := e.svc.alert(context.Background(), v, t0.Add(time.Duration(n)*refreshEvery)); err != nil {
				t.Fatal(err)
			}
			n++
		}
		if got, _ := e.cards(t, 9); !slices.Equal(got, want) {
			t.Errorf("第 %d 次之后收到 %q，应为 %q", n, got, want)
		}
	}
	look(9, 96)
	look(1, 85)
	look(9, 96)
	look(1, 96, "警告 server-a CPU 使用率 96%")
	look(1, 20, "警告 server-a CPU 使用率 96%")
	look(1, 20, "警告 server-a CPU 使用率 96%", "已恢复 已恢复：server-a CPU 使用率 96%")
}
