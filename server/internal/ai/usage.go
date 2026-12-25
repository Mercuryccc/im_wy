package ai

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// 用量统计（docs/api/http/ai.md「用量」）。

const (
	usageDays    = 366 // from、to 最多相隔几天
	usageDefault = 50
	usageMax     = 200
	noDeptName   = "未分配部门" // 同公告的阅读统计
)

// period 是一次统计的范围：[since, until)，at 是截止到的时刻。
type period struct {
	since, until, at time.Time
	days             int
}

// period 检查日期范围；at 是统计截止到的时刻，更晚的不算。
func (s *Service) period(q protocol.AIUsageQuery, at time.Time, bad map[string]string) period {
	date := func(field, v string) time.Time {
		t, err := time.ParseInLocation(time.DateOnly, v, zone)
		if v == "" {
			bad[field] = "required"
		} else if err != nil {
			bad[field] = "invalid"
		}
		return t
	}
	from, to := date("from", q.From), date("to", q.To)
	days := int(to.Sub(from) / (24 * time.Hour))
	switch {
	case bad["from"] != "" || bad["to"] != "":
	case days < 0:
		bad["to"] = "before_from"
	case days > usageDays:
		bad["to"] = "out_of_range"
	}
	p := period{since: from.UTC(), until: to.Add(24 * time.Hour).UTC(), at: at, days: days + 1}
	if end := at.Add(time.Millisecond); end.Before(p.until) {
		p.until = end
	}
	return p
}

// usageCursor 是上一页的位置。At 把各页固定在同一个时刻：翻页时又有新的请求，也不会漏掉或者重复。
type usageCursor struct {
	At int64 `json:"t"` // 毫秒
	N  int   `json:"n"` // 已经列出多少行
}

// Usage 按 group_by 统计，token 多的在前。
func (s *Service) Usage(ctx context.Context, q protocol.AIUsageQuery) (*protocol.AIUsageListResponse, error) {
	bad, at := map[string]string{}, usageCursor{At: s.now().UnixMilli()}
	if q.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil || json.Unmarshal(raw, &at) != nil || at.N < 1 || at.At < 1 {
			bad["cursor"] = "invalid"
		}
	}
	if q.Limit == 0 {
		q.Limit = usageDefault
	}
	if q.Limit < 0 || q.Limit > usageMax {
		bad["limit"] = "out_of_range"
	}
	rows, err := s.usageRows(ctx, q, time.UnixMilli(at.At).UTC(), bad)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AIUsageListResponse{Items: rows[min(at.N, len(rows)):]}
	if len(resp.Items) > q.Limit {
		at.N += q.Limit
		raw, _ := json.Marshal(at)
		resp.Items, resp.NextCursor = resp.Items[:q.Limit], base64.RawURLEncoding.EncodeToString(raw)
	}
	return resp, nil
}

// usageKey 是一行按什么分的：人或部门的 ID，或者能力，或者模型。
type usageKey struct {
	id      int64
	feature string
	model   ref
}

// usageRows 统计全部的行。bad 是已经查出的参数错误，和这里查出的一起返回。
func (s *Service) usageRows(ctx context.Context, q protocol.AIUsageQuery, at time.Time, bad map[string]string) ([]protocol.AIUsageRow, error) {
	p := s.period(q, at, bad)
	if !slices.Contains([]string{protocol.AIUsageByUser, protocol.AIUsageByDept, protocol.AIUsageByFeature, protocol.AIUsageByModel}, q.GroupBy) {
		bad["group_by"] = "invalid"
	}
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := s.q.AIUsageGroups(ctx, db.AIUsageGroupsParams{Since: p.since, Ending: p.until})
	if err != nil {
		return nil, err
	}
	byPerson := q.GroupBy == protocol.AIUsageByUser || q.GroupBy == protocol.AIUsageByDept
	person := func(uid int64) usageKey {
		if q.GroupBy == protocol.AIUsageByUser {
			return usageKey{id: uid}
		}
		return usageKey{id: mainDept(snap, uid).ID}
	}
	rows, users, kinds := map[usageKey]*protocol.AIUsageRow{}, map[usageKey]map[int64]bool{}, map[ref]string{}
	for _, g := range groups {
		m := ref{g.ProviderID, g.Model}
		k := usageKey{model: m}
		if byPerson {
			k = person(g.UserID)
		} else if q.GroupBy == protocol.AIUsageByFeature {
			k = usageKey{feature: g.Feature}
		}
		r := rows[k]
		if r == nil {
			r = &protocol.AIUsageRow{}
			rows[k], users[k] = r, map[int64]bool{}
		}
		users[k][g.UserID] = true
		r.Requests += g.Requests
		r.TokensIn += g.TokensIn
		r.TokensOut += g.TokensOut
		r.Tokens += g.TokensIn + g.TokensOut
		if kinds[m] = protocol.AIProviderIntranet; g.IsPublic {
			kinds[m] = protocol.AIProviderPublic
			r.PublicRequests += g.Requests
		}
	}
	if byPerson { // 上限是按人算的，说不清是哪项能力、哪个模型用完的
		hits, err := s.q.AIQuotaHits(ctx, db.AIQuotaHitsParams{Since: p.since, Ending: p.until})
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if r := rows[person(h.UserID)]; r != nil {
				r.QuotaHits += int(h.Days)
			}
		}
	}

	list, err := s.q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	keys, out := make([]usageKey, 0, len(rows)), make([]protocol.AIUsageRow, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b usageKey) int {
		return cmp.Or(cmp.Compare(rows[b].Tokens, rows[a].Tokens), cmp.Compare(rows[b].Requests, rows[a].Requests),
			cmp.Compare(a.id, b.id), cmp.Compare(a.feature, b.feature), cmp.Compare(a.model.provider, b.model.provider), cmp.Compare(a.model.model, b.model.model))
	})
	for _, k := range keys {
		r := rows[k]
		switch q.GroupBy {
		case protocol.AIUsageByUser:
			r.User, r.Dept = userRef(snap, k.id), mainDept(snap, k.id)
		case protocol.AIUsageByDept:
			r.Dept = deptRef(snap, k.id)
		case protocol.AIUsageByFeature:
			r.Feature = k.feature
		default:
			r.Model = modelRef(k.model, list)
			r.Model.ProviderKind = kinds[k.model] // 提供方删掉以后也知道
			if r.Model.ProviderName == "" {
				r.Model.ProviderName = fmt.Sprintf("已删除的提供方（%d）", k.model.provider) // 几家用过同名模型时分得清
			}
		}
		if q.GroupBy != protocol.AIUsageByUser {
			r.Users = len(users[k])
		}
		out = append(out, *r)
	}
	return out, nil
}

func mainDept(snap *org.Snapshot, uid int64) *protocol.DeptRef {
	if u, ok := snap.User(uid); ok && len(u.Depts) > 0 {
		return deptRef(snap, u.Depts[0].DeptID)
	}
	return deptRef(snap, 0)
}

func deptRef(snap *org.Snapshot, id int64) *protocol.DeptRef {
	if d, ok := snap.Dept(id); ok {
		return &protocol.DeptRef{ID: id, Name: d.Name}
	}
	return &protocol.DeptRef{Name: noDeptName}
}

// deptPath 从上级写起，不含根部门，如“信息技术部/运维组”，和人员导入的写法一样：不同上级下可以有同名的部门。
func deptPath(snap *org.Snapshot, d *protocol.DeptRef) string {
	ids := snap.Ancestors(d.ID)
	if len(ids) < 2 { // 根部门自己，或“未分配部门”
		return d.Name
	}
	var names []string
	for _, id := range slices.Backward(ids[:len(ids)-1]) {
		up, _ := snap.Dept(id)
		names = append(names, up.Name)
	}
	return strings.Join(names, "/")
}

// UsageOverview 是一段时间的总数。
func (s *Service) UsageOverview(ctx context.Context, q protocol.AIUsageQuery) (*protocol.AIUsageOverview, error) {
	bad, now := map[string]string{}, s.now()
	p := s.period(q, now, bad)
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.Settings.AISettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	pub, err := s.Settings.AIPublic(ctx, s.q)
	if err != nil {
		return nil, err
	}
	groups, err := s.q.AIUsageGroups(ctx, db.AIUsageGroupsParams{Since: p.since, Ending: p.until})
	if err != nil {
		return nil, err
	}
	hits, err := s.q.AIQuotaHits(ctx, db.AIQuotaHitsParams{Since: p.since, Ending: p.until})
	if err != nil {
		return nil, err
	}
	today, err := s.q.AIUsageDays(ctx, db.AIUsageDaysParams{Since: dayStart(now), Ending: now.Add(time.Millisecond)})
	if err != nil {
		return nil, err
	}
	v := &protocol.AIUsageOverview{From: q.From, To: q.To, UsersTotal: len(snap.ActiveUsers()), PublicEnabled: pub.Enabled, DailyTokenLimit: set.DailyTokenLimit, AsOf: now}
	users := map[int64]bool{}
	for _, g := range groups {
		v.Tokens += g.TokensIn + g.TokensOut
		v.Requests += g.Requests
		if users[g.UserID] = true; g.IsPublic {
			v.PublicRequests += g.Requests
		}
	}
	v.UsersUsed = len(users)
	for _, h := range hits {
		v.QuotaHits += int(h.Days)
	}
	for _, d := range today {
		v.TodayRequests += d.Requests
	}
	return v, nil
}

// UsageDaily 是每天的请求次数和 token 数，没有请求的天也列出。
func (s *Service) UsageDaily(ctx context.Context, q protocol.AIUsageQuery) (*protocol.AIUsageDailyResponse, error) {
	bad := map[string]string{}
	p := s.period(q, s.now(), bad)
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	rows, err := s.q.AIUsageDays(ctx, db.AIUsageDaysParams{Since: p.since, Ending: p.until})
	if err != nil {
		return nil, err
	}
	v := &protocol.AIUsageDailyResponse{Items: make([]protocol.AIUsageDay, p.days)}
	for i := range v.Items {
		v.Items[i].Date = p.since.In(zone).AddDate(0, 0, i).Format(time.DateOnly)
	}
	for _, r := range rows {
		v.Items[r.Day].Requests, v.Items[r.Day].Tokens = r.Requests, r.Tokens
	}
	return v, nil
}

var featureNames = map[string]string{protocol.AIFeatureChat: "对话助手", protocol.AIFeatureSummary: "会话总结", protocol.AIFeatureWriting: "写作辅助", protocol.AIFeatureKB: "知识库问答"}

// ExportUsage 把 Usage 的全部行做成 Excel，返回文件名和内容。
func (s *Service) ExportUsage(ctx context.Context, who Actor, q protocol.AIUsageQuery) (string, []byte, error) {
	rows, err := s.usageRows(ctx, q, s.now(), map[string]string{})
	if err != nil {
		return "", nil, err
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return "", nil, err
	}
	var name string
	var head []string
	switch q.GroupBy {
	case protocol.AIUsageByUser:
		name, head = "人员", []string{"姓名", "工号", "部门"}
	case protocol.AIUsageByDept:
		name, head = "部门", []string{"部门"}
	case protocol.AIUsageByFeature:
		name, head = "能力", []string{"能力"}
	default:
		name, head = "模型", []string{"提供方", "类型", "模型"}
	}
	texts := len(head)
	head = append(head, "请求次数", "输入 token", "输出 token", "token 合计", "发往公网的请求")
	if q.GroupBy != protocol.AIUsageByUser {
		head = append(head, "使用人数")
	}
	byPerson := q.GroupBy == protocol.AIUsageByUser || q.GroupBy == protocol.AIUsageByDept
	if byPerson {
		head = append(head, "触达上限人次")
	}
	sheet := xlsx.Sheet{Name: "AI 用量", Rows: [][]string{head}}
	for i := texts; i < len(head); i++ {
		sheet.Numbers = append(sheet.Numbers, i)
	}
	for _, r := range rows {
		var line []string
		switch q.GroupBy {
		case protocol.AIUsageByUser:
			number := ""
			if u, ok := snap.User(r.User.ID); ok {
				number = u.Username
			}
			line = []string{r.User.DisplayName, number, deptPath(snap, r.Dept)}
		case protocol.AIUsageByDept:
			line = []string{deptPath(snap, r.Dept)}
		case protocol.AIUsageByFeature:
			line = []string{cmp.Or(featureNames[r.Feature], r.Feature)}
		default:
			kind := "内网"
			if r.Model.ProviderKind == protocol.AIProviderPublic {
				kind = "公网"
			}
			line = []string{r.Model.ProviderName, kind, r.Model.Model}
		}
		numbers := []int64{r.Requests, r.TokensIn, r.TokensOut, r.Tokens, r.PublicRequests}
		if q.GroupBy != protocol.AIUsageByUser {
			numbers = append(numbers, int64(r.Users))
		}
		if byPerson {
			numbers = append(numbers, int64(r.QuotaHits))
		}
		for _, n := range numbers {
			line = append(line, strconv.FormatInt(n, 10))
		}
		sheet.Rows = append(sheet.Rows, line)
	}
	s.Auditor.Record(context.WithoutCancel(ctx), who.entry("ai.usage.export", "", "", fmt.Sprintf("导出 AI 用量：%s 至 %s，按%s", q.From, q.To, name),
		map[string]any{"from": q.From, "to": q.To, "group_by": q.GroupBy}))
	return fmt.Sprintf("AI用量-按%s-%s-%s.xlsx", name, q.From, q.To), xlsx.Write(sheet), nil
}
