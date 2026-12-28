package org

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// fakePresences 按用户存好状态；SetManual 改状态，SetIdle 只记录调用。
type fakePresences struct {
	mu     sync.Mutex
	states map[int64]kv.Presence
	asked  []int64
	idle   []string
}

func newFakePresences() *fakePresences {
	return &fakePresences{states: map[int64]kv.Presence{10: {Status: protocol.OrgPresenceOnline}}}
}

func (f *fakePresences) Get(_ context.Context, ids []int64, _ time.Time) (map[int64]kv.Presence, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = slices.Clone(ids)
	out := map[int64]kv.Presence{}
	for _, id := range ids {
		p, ok := f.states[id]
		if !ok {
			p = kv.Presence{Status: protocol.OrgPresenceOffline}
		}
		out[id] = p
	}
	return out, nil
}

func (f *fakePresences) SetManual(_ context.Context, id int64, status, note string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[id] = kv.Presence{Status: status, Note: note, Manual: status != protocol.OrgPresenceOnline}
	return nil
}

func (f *fakePresences) SetIdle(_ context.Context, id int64, device string, idle bool, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idle = append(f.idle, device+map[bool]string{true: " idle", false: " active"}[idle])
	return nil
}

// 验收：本人设置的忙碌、离开别人看得到；查询只返回看得到的人和本人。
func TestPresenceHTTP(t *testing.T) {
	e, r := newHTTP(t)
	// 21 看得到 10；50 只是同在会话里、1 和 404 看不到：都不在结果里。重复的 ID 只返回一次。
	w := do(r, "GET", "/api/v1/org/presence?user_ids=10,50,21,10,1,404", "21", "")
	if w.Code != http.StatusOK || w.Body.String() != `{"items":[{"user_id":10,"status":"online"},{"user_id":21,"status":"offline","manual":false}]}` {
		t.Errorf("presence = %d %s", w.Code, w.Body.String())
	}
	if !slices.Equal(e.presence.asked, []int64{10, 21}) {
		t.Errorf("只应查看得到的人：%v", e.presence.asked)
	}

	for _, status := range []string{"busy", "away"} {
		w = do(r, "PUT", "/api/v1/org/presence/me", "10", `{"status":"`+status+`","note":"会议中"}`)
		if w.Code != http.StatusOK || w.Body.String() != `{"user_id":10,"status":"`+status+`","note":"会议中","manual":true}` {
			t.Errorf("设为 %s = %d %s", status, w.Code, w.Body.String())
		}
		w = do(r, "GET", "/api/v1/org/presence?user_ids=10", "21", "")
		if !strings.Contains(w.Body.String(), `{"user_id":10,"status":"`+status+`","note":"会议中"}`) {
			t.Errorf("别人看到的 = %s，应为 %s", w.Body.String(), status)
		}
	}
	w = do(r, "PUT", "/api/v1/org/presence/me", "10", `{"status":"online","note":"忽略"}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"user_id":10,"status":"online","manual":false}` {
		t.Errorf("恢复自动 = %d %s", w.Code, w.Body.String())
	}

	w = do(r, "PUT", "/api/v1/org/presence/idle", "21", `{"idle":true}`, "X-Test-Device", "d1")
	w2 := do(r, "PUT", "/api/v1/org/presence/idle", "21", `{"idle":true}`, "X-Test-Device", "d2")
	if w.Code != http.StatusNoContent || w2.Code != http.StatusNoContent || !slices.Equal(e.presence.idle, []string{"d1 idle"}) {
		t.Errorf("idle = %d %d %v；没连着的终端 d2 不记", w.Code, w2.Code, e.presence.idle)
	}

	for _, c := range []struct{ method, path, body, want string }{
		{"GET", "/api/v1/org/presence", "", `"user_ids":"required"`},
		{"GET", "/api/v1/org/presence?user_ids=1,x", "", `"user_ids":"invalid"`},
		{"GET", "/api/v1/org/presence?user_ids=0", "", `"user_ids":"invalid"`},
		{"GET", "/api/v1/org/presence?user_ids=" + strings.Repeat("1,", 500) + "1", "", `"user_ids":"too_many"`},
		{"PUT", "/api/v1/org/presence/me", `{}`, `"status":"required"`},
		{"PUT", "/api/v1/org/presence/me", `{"status":"offline"}`, `"status":"invalid"`},
		{"PUT", "/api/v1/org/presence/me", `{"status":"away","note":"` + strings.Repeat("长", 21) + `"}`, `"note":"too_long"`},
		{"PUT", "/api/v1/org/presence/me", `{`, `"body":"invalid_json"`},
		{"PUT", "/api/v1/org/presence/idle", `{}`, `"idle":"required"`},
	} {
		w := do(r, c.method, c.path, "21", c.body, "X-Test-Device", "d1")
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %s %s = %d %s", c.method, c.path, c.body, w.Code, w.Body.String())
		}
	}
}
