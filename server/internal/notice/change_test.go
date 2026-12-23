package notice

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 发布、撤回各安排一次建搜索索引，和业务改动在同一个事务里：安排不上时一起回滚。
func TestOnChange(t *testing.T) {
	e := newEnv(t)
	var got []int64
	broken := errors.New("写不进 outbox")
	e.svc.onChange = func(_ context.Context, _ *db.Queries, id int64) error {
		got = append(got, id)
		return broken
	}
	req := protocol.NoticeCreateRequest{Title: "通知", BodyHTML: "<p>正文</p>", RequestID: "r1", PublishDeptID: 1,
		Scope: protocol.NoticeScope{Kind: protocol.NoticeScopeAll}}
	e.call(t, admin, "POST", "", req, 500, nil)
	var list protocol.NoticeListResponse
	if e.call(t, wang, "GET", "", nil, 200, &list); len(list.Items) != 0 {
		t.Errorf("没安排上建索引却发布了：%+v", list.Items)
	}
	broken = nil
	var n protocol.NoticeDetail
	e.call(t, admin, "POST", "", req, 201, &n) // 重试，接着做完
	broken = errors.New("写不进 outbox")
	path := fmt.Sprintf("/%d", n.ID)
	e.call(t, admin, "POST", path+"/recall", nil, 500, nil)
	if e.call(t, wang, "GET", path, nil, 200, &n); n.RecalledAt != nil {
		t.Error("没安排上建索引却撤回了")
	}
	broken = nil
	e.call(t, admin, "POST", path+"/recall", nil, 200, nil)
	if !slices.Equal(got, []int64{n.ID, n.ID, n.ID, n.ID}) {
		t.Errorf("安排建索引的公告 = %v，应都是 %d", got, n.ID)
	}
}
