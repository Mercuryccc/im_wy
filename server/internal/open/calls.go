package open

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 应用的调用记录（docs/api/http/apps.md「GET /api/v1/admin/apps/calls」）：从操作日志里读，不另建表。
// 单点登录和单点退出通知由统一认证写，那边实现后再加进来。

// callActions 是算作调用记录的动作。
var callActions = []string{"open.token.issue", "open.message.send", "open.message.recall", "open.card.update", "open.contact.read", "open.contact.resolve",
	"open.file.upload"}

// Calls 查调用记录，从新到旧。写一条 open.call.query（翻页见 audit.NewView）。
func (s *Service) Calls(ctx context.Context, a Actor, q protocol.OpenCallsQuery) (*protocol.OpenCallsResponse, error) {
	page, bad, err := audit.AppRecords(ctx, s.q, s.Now(), audit.AppQuery{Actions: callActions, From: q.From, To: q.To, AppID: q.AppID, Result: q.Result, Limit: q.Limit, Cursor: q.Cursor})
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	} else if err != nil {
		return nil, err
	}
	names, err := s.Names(ctx, page.AppIDs)
	if err != nil {
		return nil, err
	}
	resp := &protocol.OpenCallsResponse{Items: []protocol.OpenCallRecord{}, NextCursor: page.Next, Total: page.Total, Failed: page.Failed}
	for _, r := range page.Records {
		resp.Items = append(resp.Items, callRecord(r, names))
	}
	filter := q
	filter.Cursor, filter.Limit = "", 0
	if audit.NewView(ctx, s.KV, q.Cursor == "", a.UserID, "open.call.query", filter) {
		s.Auditor.Record(ctx, auth.AuditEntry{Action: "open.call.query", ActorID: a.UserID, Role: protocol.AuditActorSysadmin, IP: a.IP,
			Summary: fmt.Sprintf("查看应用调用记录，本页 %d 条", len(resp.Items)), Detail: audit.Details(q)})
	}
	return resp, nil
}

// callRecord 把一条操作日志换成调用记录；detail 由 recordCall 写。
func callRecord(r audit.AppRecord, names map[int64]string) protocol.OpenCallRecord {
	d := r.Detail
	return protocol.OpenCallRecord{ID: r.ID, At: r.At, App: protocol.OpenAppRef{ID: r.AppID, Name: cmp.Or(names[r.AppID], d.AppName)}, Event: d.Event, Summary: r.Summary,
		Result: d.Result, Attempts: 1, ErrorCode: d.ErrorCode, IP: r.Ip, RequestID: d.RequestID, HTTPStatus: d.HTTPStatus, LatencyMS: d.LatencyMS}
}

// RetryCall 立即重发失败的单点退出通知。现在的记录都是开放接口调用，不能重发。
func (s *Service) RetryCall(ctx context.Context, id int64) (*protocol.OpenCallRecord, error) {
	_, err := s.q.OpenCallAction(ctx, db.OpenCallActionParams{ID: id, Actions: callActions})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "调用记录不存在", nil)
	} else if err != nil {
		return nil, err
	}
	return nil, fail(http.StatusConflict, protocol.CodeConflict, "只有失败的单点退出通知可以立即重发", nil)
}
