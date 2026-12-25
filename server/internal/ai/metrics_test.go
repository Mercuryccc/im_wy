package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// indexing 放进 n 个还没进知识库的文件，第 i 个等了 i 分钟；另有一个已经进去的和一个在回收站里的，等得更久。
func (e *env) indexing(t *testing.T, n int) {
	t.Helper()
	for i := 1; i <= n+2; i++ {
		status, trash, wait := "pending", any(nil), i
		switch i {
		case n + 1:
			status, wait = "done", 1000
		case n + 2:
			trash, wait = 5, 1000
		}
		e.exec(t, "INSERT INTO space_entries (id, space_id, parent_id, path, is_dir, name, file_id, updated_by, updated_at, trash_id) VALUES (?, 1, 0, '/', FALSE, 'a', ?, 9, ?, ?)", i, i, t0, trash)
		e.exec(t, "INSERT INTO ai_index_jobs (entry_id, space_id, file_id, version, status, queued_at, updated_at) VALUES (?, 1, ?, 1, ?, ?, ?)", i, i, status, t0.Add(-time.Duration(wait)*time.Minute), t0)
	}
}

// busy 占满提供方 id 的位置，再让 n 个人排队，测试结束时都不等了。
func (e *env) busy(t *testing.T, id int64, limit, n int) {
	t.Helper()
	for range limit {
		if !e.svc.pool.take(id, limit) {
			t.Fatal("没有占到位置")
		}
	}
	queued := make(chan bool)
	for range n {
		go func() { _ = e.svc.pool.wait(t.Context(), id, limit, func(int) { queued <- true }) }()
		<-queued
	}
}

func TestMetrics(t *testing.T) {
	e := newEnv(t)
	var v protocol.AIMetrics
	if e.api(t, "GET", "/metrics", "", 200, &v); v.Providers == nil || v.WindowS != 900 || !v.At.Equal(t0) || v.TTFTP95MS != 0 || v.FailRate != 0 {
		t.Errorf("什么都没有 = %+v", v)
	}
	in, pub := e.provider(t, "Platform", "intranet", "big"), e.provider(t, "Vendor", "public", "chat")
	call := func(before time.Duration, provider int64, feature, status string, ttft, latency int) {
		e.exec(t, "INSERT INTO ai_usage (user_id, feature, provider_id, model, tokens_in, tokens_out, is_public, status, ttft_ms, latency_ms, created_at) VALUES (21, ?, ?, 'm', 1, 1, ?, ?, ?, ?, ?)",
			feature, provider, provider == pub, status, ttft, latency, t0.Add(-before))
	}
	for i := range 20 {
		call(time.Minute, in, "chat", "ok", 2000-100*i, 5000)
	}
	call(15*time.Minute, in, "chat", "stopped", 0, 10)
	for range 4 {
		call(time.Second, in, "kb", "error", 0, 10)
	}
	call(time.Second, pub, "chat", "error", 9000, 9000)
	call(time.Second, pub, "chat", "error", 0, 0)                              // 还没有结束
	call(time.Second, pub, "test", "error", 0, 10)                             // 测试连接
	call(time.Second, 0, "chat", "blocked", 0, 0)                              // 没有发出去
	call(15*time.Minute+time.Millisecond, pub, "chat", "error", 8000, 10)      // 太早了
	call(9*time.Hour+20*time.Minute+time.Millisecond, pub, "chat", "ok", 1, 1) // 昨天的
	call(time.Second, 99, "chat", "ok", 10, 10)                                // 提供方刚删掉
	e.indexing(t, 3)
	e.busy(t, in, 2, 3)

	e.api(t, "GET", "/metrics", "", 200, &v)
	if got, want := fmt.Sprintf("%d %d %d %.4f %d %t %d", v.QueueLen, v.InFlight, v.TTFTP95MS, v.FailRate, v.KBBacklog, v.PublicEnabled, v.PublicRequestsToday), "3 2 2000 0.1852 3 false 3"; got != want {
		t.Errorf("合计 = %s，应为 %s", got, want)
	}
	if got, want := fmt.Sprintf("%+v", v.Providers), fmt.Sprintf("[{ID:%d Name:Platform Kind:intranet Status:ok Failing:false InFlight:2 MaxConcurrency:2 QueueLen:3 TTFTP95MS:1900 FailRate:0.16 Requests:25} "+
		"{ID:%d Name:Vendor Kind:public Status:public_off Failing:false InFlight:0 MaxConcurrency:2 QueueLen:0 TTFTP95MS:9000 FailRate:1 Requests:1}]", in, pub); got != want {
		t.Errorf("各提供方 = %s\n应为 %s", got, want)
	}
	state := func(what, want string) {
		t.Helper()
		e.api(t, "GET", "/metrics", "", 200, &v)
		if got := fmt.Sprint(v.Providers[0].Status, " ", v.Providers[0].Failing); got != want {
			t.Errorf("%s = %s，应为 %s", what, got, want)
		}
	}
	for range downAfter {
		e.svc.pool.report(in, faulty("返回 500"))
	}
	state("连续失败", "down true")
	e.now = t0.Add(downFor + time.Second)
	state("到了再试的时候，还没有成功过", "ok true")
	e.svc.pool.report(in, nil)
	state("试成功了", "ok false")
	e.call(t, li, "GET", "/api/v1/admin/ai/metrics", "", 403, nil)
}

// 连接当场被拒的，用时不到 1 毫秒，也要算进失败率。
func TestMetricsRefused(t *testing.T) {
	e := newEnv(t)
	gone := httptest.NewServer(http.NotFoundHandler())
	pub := e.vendor(t, newModel(t))
	e.exec(t, "UPDATE ai_providers SET base_url = ? WHERE id = ?", gone.URL, pub)
	gone.Close()
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), "", `,"public_scope":"all"`)
	e.setPublic(t, true)
	for range 2 {
		if got := e.run(t.Context(), "", nil); !strings.HasPrefix(got, "用chat ai_unavailable") {
			t.Fatalf("连接被拒 = %q", got)
		}
	}
	var v protocol.AIMetrics
	if e.api(t, "GET", "/metrics", "", 200, &v); v.Providers[0].Requests != 2 || v.Providers[0].FailRate != 1 {
		t.Errorf("连接被拒 = %+v", v.Providers)
	}
	e.svc.record(t.Context(), usage{uid: li, feature: "chat", model: ref{pub, "chat"}, public: true, status: usageError}) // 多快都一样
	if e.api(t, "GET", "/metrics", "", 200, &v); v.Providers[0].Requests != 3 {
		t.Errorf("耗时不到 1 毫秒 = %+v", v.Providers)
	}
}

func TestWatch(t *testing.T) {
	e := newEnv(t)
	watch := func() string {
		t.Helper()
		w, err := e.svc.Watch(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		s := fmt.Sprintf("排%d", w.QueueLen)
		for _, f := range w.Features {
			state := map[bool]string{true: "停", false: "好"}[f.Down]
			if f.Unknown {
				state += "？"
			}
			s += " " + f.Label + state
		}
		if !w.Oldest.IsZero() {
			s += fmt.Sprintf(" 积压%s", t0.Sub(w.Oldest))
		}
		return s
	}
	want := func(what, want string) {
		t.Helper()
		if got := watch(); got != want {
			t.Errorf("%s = %q，应为 %q", what, got, want)
		}
	}
	in, pub := e.provider(t, "Platform", "intranet", "big"), e.provider(t, "Vendor", "public", "chat")
	want("还没有配置路由", "排0")
	e.setRoute(t, "chat", ref{in, "big"}.id(), ref{pub, "chat"}.id(), `,"public_scope":"all"`)
	e.setRoute(t, "kb", ref{pub, "chat"}.id(), "", `,"public_scope":"all"`)
	e.indexing(t, 2)
	want("刚启动，公网关着", "排0 对话助手好？ 知识库问答好 积压2m0s") // 知识库是没有开放，不是坏了
	breaks := func(id int64) {
		for range downAfter {
			e.svc.pool.report(id, faulty("返回 500"))
		}
	}
	e.svc.pool.report(in, faulty("返回 500"))
	want("失败一次", "排0 对话助手好？ 知识库问答好 积压2m0s")
	breaks(in)
	want("首选坏了、公网关着", "排0 对话助手停 知识库问答好 积压2m0s")
	e.now = t0.Add(downFor + time.Second)
	want("到了再试的时候，还没有成功过", "排0 对话助手停 知识库问答好 积压2m0s")
	e.setPublic(t, true)
	want("还不知道备选能不能用", "排0 对话助手好？ 知识库问答好？ 积压2m0s")
	e.svc.pool.report(pub, nil)
	want("备选能用", "排0 对话助手好 知识库问答好 积压2m0s")
	breaks(pub)
	want("都坏了", "排0 对话助手停 知识库问答停 积压2m0s")
	e.svc.pool.report(in, nil)
	want("首选成功了一次", "排0 对话助手好 知识库问答停 积压2m0s")
	e.busy(t, in, 2, 2)
	e.busy(t, pub, 2, 1)
	want("有人排队", "排3 对话助手好 知识库问答停 积压2m0s")
	e.api(t, "PATCH", fmt.Sprintf("/providers/%d", in), `{"enabled":false}`, 200, nil)
	want("首选停用了", "排1 对话助手停 知识库问答停 积压2m0s")

	// 公网坏了以后不再开放，不算坏了。
	e.setPublic(t, false)
	want("关掉公网总开关", "排1 对话助手停 知识库问答好 积压2m0s")
	e.setPublic(t, true)
	e.api(t, "PUT", "/routes/kb", fmt.Sprintf(`{"primary":{"provider_id":%d,"model":"chat"},"selectable_models":[],"allow_public":false}`, pub), 200, nil)
	want("知识库不再开放公网", "排1 对话助手停 知识库问答好 积压2m0s")

	// 只对一部分人开放的公网模型：别人用不了，不能算这项能力还能用。
	e.svc.pool.report(pub, nil)
	for scope, state := range map[string]string{`"all"`: "好", `"depts","public_dept_ids":[1]`: "好", `"depts","public_dept_ids":[3]`: "停", `"depts","public_dept_ids":[]`: "停"} {
		e.setRoute(t, "chat", ref{in, "big"}.id(), ref{pub, "chat"}.id(), `,"public_scope":`+scope)
		want("开放范围 "+scope, "排1 对话助手"+state+" 知识库问答好 积压2m0s")
	}
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), "", `,"public_scope":"depts","public_dept_ids":[3]`)
	want("只有公网，只对一个部门开放", "排1 对话助手好 知识库问答好 积压2m0s")
	e.api(t, "PATCH", fmt.Sprintf("/providers/%d", pub), `{"max_concurrency":3}`, 200, nil)
	want("改了提供方，还没有成功过", "排0 对话助手好？ 知识库问答好 积压2m0s")
	e.setPublic(t, false)
	want("只对一个部门开放，关掉公网总开关", "排0 对话助手好 知识库问答好 积压2m0s")
	e.setPublic(t, true)
	e.setRoute(t, "chat", ref{in, "big"}.id(), ref{pub, "chat"}.id(), `,"public_scope":"depts","public_dept_ids":[3]`)
	want("首选停用了，备选只对一个部门开放、还没有成功过", "排0 对话助手停 知识库问答好 积压2m0s")

	// 两家都是只对一个部门开放的公网：别的部门本来就用不了，开放了的还能用就不算坏。
	other := e.provider(t, "Other", "public", "talk")
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), ref{other, "talk"}.id(), `,"public_scope":"depts","public_dept_ids":[3]`)
	both := func(what, state string) {
		t.Helper()
		want("两家公网，"+what, "排0 对话助手"+state+" 知识库问答好 积压2m0s")
	}
	enable := func(id int64, on bool) {
		t.Helper()
		e.api(t, "PATCH", fmt.Sprintf("/providers/%d", id), fmt.Sprintf(`{"enabled":%t}`, on), 200, nil)
	}
	both("都没有成功过", "好？")
	e.svc.pool.report(pub, nil)
	both("备选没有成功过", "好")
	breaks(other)
	both("备选坏了", "好")
	e.svc.pool.report(other, nil)
	breaks(pub)
	both("首选坏了", "好")
	e.svc.pool.report(pub, nil)
	enable(other, false)
	both("备选停用了", "好")
	enable(other, true)
	breaks(pub)
	both("首选坏了，备选没有成功过", "好？")
	breaks(other)
	both("都坏了", "停")
	enable(pub, false)
	enable(other, false)
	both("都停用了", "停")
	e.setPublic(t, false)
	both("都停用了，又关掉公网总开关", "好")
	e.setPublic(t, true)
	enable(pub, true)
	e.svc.pool.report(pub, nil)
	enable(in, true)
	e.setRoute(t, "chat", ref{in, "big"}.id(), ref{pub, "chat"}.id(), `,"public_scope":"depts","public_dept_ids":[3]`)
	want("内网的还没有成功过，公网的只对一个部门开放", "排0 对话助手好？ 知识库问答好 积压2m0s")
	e.setRoute(t, "chat", ref{pub, "chat"}.id(), "", `,"public_scope":"depts","public_dept_ids":[3]`)
	e.exec(t, "UPDATE departments SET deleted_at = ? WHERE id = 3", t0)
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1) ON DUPLICATE KEY UPDATE seq = seq + 1")
	want("开放的部门都删掉了", "排0 对话助手好 知识库问答好 积压2m0s")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.svc.Watch(ctx); err == nil {
		t.Error("读不到时要返回错误")
	}
}
