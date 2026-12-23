package search

import (
	"context"
	"strconv"
	"testing"
	"time"

	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/servicetest"
)

// 验收：停掉 Elasticsearch 时收发消息不受影响，会话内搜索仍可用；恢复后停机期间的消息补进索引。
func TestDisruptiveElasticsearchDown(t *testing.T) {
	id := servicetest.Container(t, "IM_TEST_ES_CONTAINER")
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, 1, 2)
	in := "&conv_id=" + strconv.FormatInt(conv, 10)
	e.send(t, conv, 1, protocol.MsgKindText, "停机之前的消息")
	e.index(t)
	if res, fail := e.search(t, 2, "q=消息"+in); fail != "" || res.Degraded || len(res.Items) != 1 {
		t.Fatalf("停机前搜索 = %+v，%s", res, fail)
	}

	servicetest.Stop(t, id)
	up := false
	start := func() {
		servicetest.Start(t, id)
		servicetest.WaitFor(t, 3*time.Minute, "Elasticsearch 恢复后仍不可用", func() bool {
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			// 分片分配好才能搜；单个节点没有副本可放，最多是 yellow
			return e.x.es.Do(c, "GET", "/_cluster/health?wait_for_status=yellow&timeout=4s", nil, nil) == nil
		})
		up = true
	}
	defer func() {
		if !up { // 别的测试还要用，清理索引也要它
			start()
		}
	}()

	began := time.Now()
	var sent []im.Message
	for range 20 {
		sent = append(sent, e.send(t, conv, 1, protocol.MsgKindText, "停机期间的消息"))
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("停机时发 20 条消息用了 %s", d)
	}
	if ms, err := e.store.SearchableMessages(ctx, 2, []im.MsgID{sent[19].ID}); err != nil || len(ms) != 1 {
		t.Errorf("停机时对方读消息 = %v，%v", ms, err)
	}
	if res, fail := e.search(t, 2, "q=消息"+in); fail != "" || !res.Degraded || res.Total != 21 {
		t.Errorf("停机时会话内搜索 = %+v，%s", res, fail)
	}
	if _, fail := e.search(t, 2, "q=消息"); fail != "503 unavailable" {
		t.Errorf("停机时全局搜索 = %s", fail)
	}
	pending := e.tasks(t)
	if errs, err := e.in.handle(ctx, pending[:1]); err == nil && errs[0] == nil {
		t.Error("停机时写索引应当失败，任务留着重试")
	}

	start()
	e.handle(t, pending)
	e.x.refresh(t, messages)
	if res, fail := e.search(t, 2, "q=消息"); fail != "" || res.Degraded || res.Total != 21 {
		t.Errorf("恢复后全局搜索 = %+v，%s", res, fail)
	}
}
