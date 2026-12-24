package open

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/kv/kvtest"
	"im/server/internal/protocol"
)

// 验收：同一应用发给同一个人、同一个群的第 21 条返回 429，别的接收方、别的应用不受影响；每个应用每秒 50 次；每个机器人每分钟 20 条。
func TestLimits(t *testing.T) {
	t.Run("假的计数", func(t *testing.T) {
		e := newEnv(t)
		e.hits = map[string]int{}
		checkLimits(t, e, false)
	})
	t.Run("Redis", func(t *testing.T) {
		kvc, _ := kvtest.New(t)
		e := newEnv(t)
		e.svc.KV, e.svc.Limiter = kvc, kvc.Limiter()
		checkLimits(t, e, true)
	})
}

// checkLimits 的 real 表示计数会随时间恢复。
func checkLimits(t *testing.T, e *env, real bool) {
	t.Helper()
	_, token := e.register(t, inspect)
	_, other := e.register(t, strings.Replace(inspect, "巡检脚本", "另一个", 1))
	tick := func(d time.Duration) { // 换一秒，不碰到每秒 50 次
		if e.now = e.now.Add(d); !real {
			for k := range e.hits {
				if !strings.HasPrefix(k, "win ") {
					delete(e.hits, k)
				}
			}
		}
	}
	limited := func(w *httptest.ResponseRecorder, atMost int) {
		t.Helper()
		if n, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || n < 1 || n > atMost {
			t.Errorf("Retry-After = %q，应在 1–%d 秒", w.Header().Get("Retry-After"), atMost)
		}
	}
	send := func(token, id, to string, want int, code string) *httptest.ResponseRecorder {
		t.Helper()
		return e.open(t, "POST", "/messages", token, fmt.Sprintf(`{"request_id":%q,"to":%s,"kind":"text","content":%s}`, id, to, hello), want, code, nil)
	}
	for _, to := range []string{toWang, toAlarm} {
		for i := range 20 {
			send(token, fmt.Sprintf("a%d-%s", i, to[9:13]), to, 201, "")
		}
		limited(send(token, "b-"+to[9:13], to, 429, "receiver_rate_limited"), 60)
		send(token, "a0-"+to[9:13], to, 200, "") // 重复请求不计条数，也不受限
		send(other, "a0-"+to[9:13], to, 201, "")
		tick(time.Second)
	}
	if real {
		tick(58 * time.Second) // 离发给王强的 20 条满 60 秒，发给群的还差 1 秒
		send(token, "b-user", toWang, 201, "")
		send(token, "b-grou", toAlarm, 429, "receiver_rate_limited")
	}

	tick(time.Minute)
	for range openPerSec {
		e.open(t, "GET", "/contacts/departments", token, "", 403, "scope_required", nil)
	}
	limited(e.open(t, "GET", "/contacts/departments", token, "", 429, "rate_limited", nil), 1) // 被拒绝的另外计数
	for range openPerSec {
		send(token, "a0-user", toWang, 200, "")
	}
	limited(send(token, "a0-user", toWang, 429, "rate_limited"), 1)
	send(other, "a0-user", toWang, 200, "")

	tick(time.Second)
	_, path := e.robot(t, `{"name":"告警机器人","format":"wecom"}`)
	_, second := e.robot(t, `{"name":"第二个","format":"wecom"}`)
	for range robotPerM {
		e.hook(t, path, pushText, 200, "")
	}
	w, _ := e.hook(t, path, pushText, 429, "rate_limited")
	limited(w, 60)
	e.hook(t, second, pushText, 200, "")
}

// 机器人只提醒在群里、启用的人，最多 20 个；群开了全员禁言时，机器人和应用照常能发。
func TestHookMentionsAndMute(t *testing.T) {
	e := newEnv(t)
	nos, want := []string{"IT0035"}, []int64(nil)
	for i := range 23 {
		id := int64(200 + i)
		no := fmt.Sprintf("T%04d", i)
		e.exec(t, `INSERT INTO users (id, username, display_name, phone, email, password_hash, status, source, created_at, updated_at) VALUES (?, ?, ?, '', NULL, 'x', 'active', 'manual', ?, ?)`, id, no, no, t0, t0)
		nos = append(nos, no)
		if i == 0 { // 启用，但不在这个群里
			continue
		}
		e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_at) VALUES (?, ?, 'member', 'active', ?)", alarm, id, t0)
		if len(want) < protocol.RobotMaxMentions {
			want = append(want, id)
		}
	}
	e.exec(t, "UPDATE conversations SET mute_all = TRUE WHERE id = ?", alarm)
	_, path := e.robot(t, `{"name":"告警机器人","format":"native"}`)
	raw, _ := json.Marshal(nos)
	e.hook(t, path, `{"kind":"text","content":{"text":"磁盘满了"},"mention_employee_nos":`+string(raw)+`}`, 200, "")
	_, _, content := e.stored(t)
	var c protocol.TextContent
	if err := json.Unmarshal([]byte(content), &c); err != nil || !slices.Equal(c.Mentions, want) {
		t.Errorf("提醒了 %v，应为 %v", c.Mentions, want)
	}
	_, token := e.register(t, inspect)
	e.sendTo(t, token, "muted", toAlarm, "text", hello, 201, "")
}
