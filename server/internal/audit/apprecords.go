package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 和应用有关的记录：后台的“调用记录”和统一认证的“最近登录”，都从操作日志里读，不另建表。

const (
	recordsRecent = 24 * time.Hour      // 没给开始时间时查最近多久
	recordsOldest = 90 * 24 * time.Hour // 最早能查到多久以前
)

// AppQuery 是查询条件，取自请求参数。
type AppQuery struct {
	Actions  []string // 算在内的动作
	From, To *time.Time
	AppID    int64  // 应用的数字 ID，0 为不限
	Result   string // success、failed，空为不限
	Limit    int    // 0 为默认
	Cursor   string
}

// AppRecord 是一条记录。一条退出通知试了几次，合并成一条：ID 和时间取第一次的，内容取最近一次的。
type AppRecord struct {
	db.ListAppRecordsRow
	AppID  int64 // 没有时为 0
	Detail AppDetail
}

// AppDetail 是这些日志的 detail 里要显示的几项。
type AppDetail struct {
	AppID      int64  `json:"app_id"`
	AppName    string `json:"app_name"`
	Attempts   int    `json:"attempts"`
	ErrorCode  string `json:"error_code"`
	Event      string `json:"event"`
	HTTPStatus int    `json:"http_status"`
	LatencyMS  int    `json:"latency_ms"`
	Method     string `json:"method"`
	Protocol   string `json:"protocol"`
	RequestID  string `json:"request_id"`
	Result     string `json:"result"`
	UserID     int64  `json:"user_id"`
	Username   string `json:"username"`
}

// AppPage 是一页记录；Total、Failed 是符合条件的总条数和其中没成功的。
type AppPage struct {
	Records       []AppRecord
	AppIDs        []int64 // 这一页涉及的应用
	Next          string
	Total, Failed int
}

// AppRecords 从新到旧查记录；参数不对时返回 fields（字段名到原因）。
func AppRecords(ctx context.Context, q *db.Queries, now time.Time, v AppQuery) (page AppPage, fields map[string]string, err error) {
	fields = map[string]string{}
	if v.AppID < 0 {
		fields["app_id"] = "invalid"
	}
	if v.Result != "" && v.Result != protocol.OpenCallResultSuccess && v.Result != protocol.OpenCallResultFailed {
		fields["result"] = "invalid"
	}
	if v.Limit == 0 {
		v.Limit = pageDefault
	}
	if v.Limit < 0 || v.Limit > pageMax {
		fields["limit"] = "out_of_range"
	}
	cursorAt, cursorID, ok := ParseCursor(v.Cursor)
	if !ok {
		fields["cursor"] = "invalid"
	}
	if len(fields) > 0 {
		return page, fields, nil
	}
	now = now.UTC()
	to := now.Add(time.Second) // 刚写的也要查得到
	if v.To != nil {
		to = v.To.UTC()
	}
	from := to.Add(-recordsRecent)
	if v.From != nil {
		from = v.From.UTC()
	}
	if oldest := now.Add(-recordsOldest); from.Before(oldest) {
		from = oldest
	}
	target, mark := fmt.Sprintf("app:%d", v.AppID), fmt.Sprintf(`"app_id":%d,`, v.AppID)
	sum, err := q.CountAppRecords(ctx, db.CountAppRecordsParams{Actions: v.Actions, FromAt: from, ToAt: to, AppID: v.AppID, AppTarget: target, AppMark: mark, Result: v.Result})
	if err != nil {
		return page, nil, err
	}
	rows, err := q.ListAppRecords(ctx, db.ListAppRecordsParams{Actions: v.Actions, FromAt: from, ToAt: to, AppID: v.AppID, AppTarget: target, AppMark: mark, Result: v.Result,
		CursorAt: cursorAt, CursorID: cursorID, Limit: int32(v.Limit) + 1}) //nolint:gosec // 不超过 pageMax
	if err != nil {
		return page, nil, err
	}
	page.Total, page.Failed = int(sum.Total), int(sum.Failed)
	if len(rows) > v.Limit {
		rows = rows[:v.Limit]
		page.Next = Cursor(rows[v.Limit-1].At, rows[v.Limit-1].ID)
	}
	for _, r := range rows {
		v := appRecord(r)
		page.Records = append(page.Records, v)
		if v.AppID != 0 && !slices.Contains(page.AppIDs, v.AppID) {
			page.AppIDs = append(page.AppIDs, v.AppID)
		}
	}
	return page, nil, nil
}

// AppRecordByID 按 ID 取一条记录，不在 actions 里的不算；没有时返回 nil。
func AppRecordByID(ctx context.Context, q *db.Queries, actions []string, id int64) (*AppRecord, error) {
	rows, err := q.ListAppRecords(ctx, db.ListAppRecordsParams{Actions: actions, FromAt: minTime, ToAt: maxTime, ID: id, Result: "", CursorAt: maxTime, CursorID: math.MaxInt64, Limit: 1})
	if err != nil || id <= 0 || len(rows) == 0 {
		return nil, err
	}
	r := appRecord(rows[0])
	return &r, nil
}

func appRecord(r db.ListAppRecordsRow) AppRecord {
	v := AppRecord{ListAppRecordsRow: r}
	_ = json.Unmarshal([]byte(r.Detail), &v.Detail) // 解不开时只有日志本身的几项，不让整页查不出来
	switch {
	case strings.HasPrefix(r.Action, "open."):
		v.AppID = r.ActorID
	case r.Action == "sso.login":
		v.AppID, _ = strconv.ParseInt(strings.TrimPrefix(r.Target, "app:"), 10, 64)
	default:
		v.AppID = v.Detail.AppID
	}
	return v
}
