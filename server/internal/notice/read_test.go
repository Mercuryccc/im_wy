package notice

import (
	"fmt"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestReadAndAck(t *testing.T) {
	e := newEnv(t)
	id := e.ann(t, "published", true, wang, qian)
	path := fmt.Sprintf("/%d", id)
	at := func(minute int) time.Time { e.now = t0.Add(time.Duration(minute) * time.Minute); return e.now }
	var r protocol.NoticeReadResponse

	first := at(1)
	if e.call(t, wang, "POST", path+"/read", nil, 200, &r); !r.ReadAt.Equal(first) || r.AckedAt != nil {
		t.Errorf("read = %+v", r)
	}
	if len(e.others) != 1 || e.others[0] != fmt.Sprintf("9 不含 d1：公告 %d 已阅 false", id) {
		t.Errorf("推给其他终端 = %v", e.others)
	}
	at(2)
	if e.call(t, wang, "POST", path+"/read", nil, 200, &r); !r.ReadAt.Equal(first) || len(e.others) != 1 { // 重复调用不改时间、不推
		t.Errorf("再次 read = %+v，推送 %v", r, e.others)
	}
	if ids, last := e.list(t, wang, "unacked", 50); len(ids) != 1 || last.UnreadCount != 0 || last.UnackedCount != 1 {
		t.Errorf("读了没点已阅 = %v %+v", ids, last)
	}
	acked := at(3)
	e.call(t, wang, "POST", path+"/ack", nil, 200, &r)
	at(4)
	if e.call(t, wang, "POST", path+"/ack", nil, 200, &r); !r.ReadAt.Equal(first) || r.AckedAt == nil || !r.AckedAt.Equal(acked) || len(e.others) != 2 {
		t.Errorf("ack = %+v，推送 %v", r, e.others)
	}
	if _, last := e.list(t, wang, "unacked", 50); last.UnackedCount != 0 {
		t.Errorf("点了已阅还在：%+v", last)
	}
	if e.call(t, qian, "POST", path+"/ack", nil, 200, &r); !r.ReadAt.Equal(e.now) || !r.AckedAt.Equal(e.now) { // 没读直接点已阅
		t.Errorf("直接 ack = %+v", r)
	}

	for _, act := range []string{"/read", "/ack"} { // 不是接收人的，包括发布人
		for _, user := range []int64{li, zhang, admin} {
			wantCode(t, e.call(t, user, "POST", path+act, nil, 404, nil), protocol.CodeNotFound, "")
		}
		wantCode(t, e.call(t, wang, "POST", "/999"+act, nil, 404, nil), protocol.CodeNotFound, "")
	}
	at(5)
	plain := fmt.Sprintf("/%d", e.ann(t, "published", false, wang))
	wantCode(t, e.call(t, wang, "POST", plain+"/ack", nil, 400, nil), protocol.CodeInvalidRequest, `"notice_id":"not_important"`)
	at(6)
	e.exec(t, "UPDATE announcements SET recalled_at = ?", t0)
	for _, act := range []string{"/read", "/ack"} {
		wantCode(t, e.call(t, wang, "POST", path+act, nil, 410, nil), protocol.CodeNoticeRecalled, "")
		wantCode(t, e.call(t, zhang, "POST", path+act, nil, 404, nil), protocol.CodeNotFound, "")
	}
	hidden := fmt.Sprintf("/%d", e.ann(t, "publishing", false, wang))
	wantCode(t, e.call(t, wang, "POST", hidden+"/read", nil, 404, nil), protocol.CodeNotFound, "")
}
