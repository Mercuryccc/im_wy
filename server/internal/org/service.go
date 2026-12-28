package org

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/protocol"
)

const (
	signatureMaxLen = 30 // 个性签名最多 30 字
	extensionMaxLen = 16 // 分机最多 16 个字符
	syncFullAfter   = 7 * 24 * time.Hour
	pageDefault     = 50
	pageMax         = 200
)

var extensionPattern = regexp.MustCompile(`^[0-9-]*$`)

// Config 是 Service 的依赖；Store 必填，其余不填时用 deps.go 的默认实现。
type Config struct {
	Store    Store
	Settings Settings
	Convs    Convs
	Notifier Notifier
	// Presences 是 Redis 里的在线状态；不填时没有在线状态的三个接口。
	Presences Presences
	// Online 报告终端现在是否连着 WebSocket（网关提供）；不填时当作都不在线。
	Online func(deviceID string) bool
	// Avatars 存取头像图片（文件模块提供）；不填时没有头像的三个接口。
	Avatars Avatars
	Now     func() time.Time
	Log     *slog.Logger
}

// Service 是 org 的业务逻辑：通讯录（docs/api/http/org.md），以及给其他模块用的可见性判断。
type Service struct {
	store     Store
	cache     *Cache
	settings  Settings
	convs     Convs
	notifier  Notifier
	presences Presences
	online    func(deviceID string) bool
	avatars   Avatars
	now       func() time.Time
	log       *slog.Logger
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{store: cfg.Store, cache: NewCache(cfg.Store), settings: cfg.Settings, convs: cfg.Convs,
		notifier: cfg.Notifier, presences: cfg.Presences, online: cfg.Online, avatars: cfg.Avatars, now: cfg.Now, log: cfg.Log}
	if s.settings == nil {
		s.settings = DefaultSettings{}
	}
	if s.convs == nil {
		s.convs = NoConvs{}
	}
	if s.notifier == nil {
		s.notifier = NoNotifier{}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s
}

// Snapshot 返回当前的组织快照，供其他模块（发起单聊、地址表、开放接口）按同一套规则判断可见性。
func (s *Service) Snapshot(ctx context.Context) (*Snapshot, error) {
	return s.cache.Snapshot(ctx)
}

// CanSee 报告 viewer 能否在通讯录里看到 target；发起单聊按它判断（docs/api/http/org.md「同群成员」）。
func (s *Service) CanSee(ctx context.Context, viewerID, targetID int64) (bool, error) {
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return false, err
	}
	return v.CanSee(targetID), nil
}

// view 返回 viewer 看到的通讯录。
func (s *Service) view(ctx context.Context, viewerID int64) (*View, error) {
	snap, err := s.cache.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	v, ok := snap.View(viewerID)
	if !ok {
		return nil, fmt.Errorf("组织数据里没有已登录的用户 %d", viewerID)
	}
	return v, nil
}

// deptViews 把部门转成响应里的对象，并带上 group_conv_id；groups 是 viewer 是成员的部门群。
func deptViews(v *View, ds []*Dept, groups map[int64]int64) []protocol.OrgDept {
	out := make([]protocol.OrgDept, 0, len(ds))
	for _, d := range ds {
		od := v.Dept(d)
		od.GroupConvID = groups[d.ID]
		out = append(out, od)
	}
	return out
}

// ---- 同步 ----

// version 是通讯录同步的版本：变更序号、全量序号、viewer 的摘要（见 viewerDigest）、签发时间。
type version struct {
	seq, full int64
	digest    string
	at        int64 // Unix 秒
}

func (v version) String() string {
	return "o_" + strconv.FormatInt(v.seq, 10) + "_" + strconv.FormatInt(v.full, 10) + "_" + v.digest + "_" + strconv.FormatInt(v.at, 36)
}

func parseVersion(s string) (version, bool) {
	p := strings.Split(s, "_")
	if len(p) != 5 || p[0] != "o" {
		return version{}, false
	}
	seq, err1 := strconv.ParseInt(p[1], 10, 64)
	full, err2 := strconv.ParseInt(p[2], 10, 64)
	at, err3 := strconv.ParseInt(p[4], 36, 64)
	if err1 != nil || err2 != nil || err3 != nil || seq < 0 || full < 0 {
		return version{}, false
	}
	return version{seq: seq, full: full, digest: p[3], at: at}, true
}

// viewerDigest 是 viewer 的所属部门、所在的部门群和字段可见范围的摘要：变了就要全量同步（docs/api/http/org.md）。
// 部门群在组织数据改完以后才跟着调整，那时变更序号不再变，要靠它让客户端拿到新的 group_conv_id。
func viewerDigest(viewer *User, scopes FieldScopes, groups map[int64]int64) string {
	ids := make([]int64, 0, len(viewer.Depts))
	for _, m := range viewer.Depts {
		ids = append(ids, m.DeptID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	h := sha256.New()
	for _, id := range ids {
		h.Write(strconv.AppendInt(nil, id, 10))
		h.Write([]byte{','})
	}
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		_, _ = fmt.Fprintf(h, "%d:%d,", id, groups[id])
	}
	h.Write(scopes.digest())
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Sync 是 GET /api/v1/org/contacts/sync。
func (s *Service) Sync(ctx context.Context, viewerID int64, since string) (*protocol.OrgSyncResponse, error) {
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	scopes, err := s.settings.FieldScopes(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := s.convs.DeptGroups(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	snap := v.s
	now := s.now()
	cur := version{seq: snap.State.Seq, full: snap.State.FullSeq, digest: viewerDigest(v.Viewer, scopes, groups), at: now.Unix()}
	resp := &protocol.OrgSyncResponse{Depts: []protocol.OrgDept{}, Users: []protocol.OrgContact{},
		RemovedDeptIDs: []int64{}, RemovedUserIDs: []int64{}}

	old, ok := parseVersion(since)
	delta := ok && old.full == cur.full && old.digest == cur.digest && old.seq <= cur.seq &&
		now.Sub(time.Unix(old.at, 0)) <= syncFullAfter
	if delta && old.seq == cur.seq {
		resp.Mode, resp.Version = protocol.OrgSyncModeDelta, since // 没有变化：版本不变
		return resp, nil
	}
	resp.Version = cur.String()

	var ds []*Dept
	if delta {
		resp.Mode = protocol.OrgSyncModeDelta
		for _, d := range snap.depts {
			if d.Seq <= old.seq {
				continue
			}
			if v.CanSeeDept(d.ID) {
				ds = append(ds, d)
			} else {
				resp.RemovedDeptIDs = append(resp.RemovedDeptIDs, d.ID)
			}
		}
		sort.Slice(ds, func(i, j int) bool { return snap.rank[ds[i].ID] < snap.rank[ds[j].ID] })
		sort.Slice(resp.RemovedDeptIDs, func(i, j int) bool { return resp.RemovedDeptIDs[i] < resp.RemovedDeptIDs[j] })
		for _, u := range snap.byID {
			if u.Seq <= old.seq {
				continue
			}
			if v.CanSee(u.ID) {
				resp.Users = append(resp.Users, v.Contact(u, scopes))
			} else {
				resp.RemovedUserIDs = append(resp.RemovedUserIDs, u.ID)
			}
		}
	} else {
		resp.Mode = protocol.OrgSyncModeFull
		ds = v.Depts()
		for _, u := range v.Users() {
			resp.Users = append(resp.Users, v.Contact(u, scopes))
		}
	}
	resp.Depts = deptViews(v, ds, groups)
	return resp, nil
}

// ---- 部门 ----

// Depts 是 GET /api/v1/org/depts。
func (s *Service) Depts(ctx context.Context, viewerID int64) (*protocol.OrgDeptListResponse, error) {
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	groups, err := s.convs.DeptGroups(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	items := deptViews(v, v.Depts(), groups)
	for i := range items {
		items[i].MemberCount = v.MemberCount(items[i].ID)
	}
	return &protocol.OrgDeptListResponse{Items: items}, nil
}

// DeptMembers 是 GET /api/v1/org/depts/{dept_id}/members。
func (s *Service) DeptMembers(ctx context.Context, viewerID, deptID int64, q protocol.OrgDeptMembersQuery) (*protocol.OrgContactPage, error) {
	limit := q.Limit
	switch {
	case limit == 0:
		limit = pageDefault
	case limit < 1 || limit > pageMax:
		return nil, invalidRequest(map[string]string{"limit": "out_of_range"})
	}
	start := 0
	if q.Cursor != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(q.Cursor, "c"))
		if err != nil || !strings.HasPrefix(q.Cursor, "c") || n < 0 {
			return nil, invalidRequest(map[string]string{"cursor": "invalid"})
		}
		start = n
	}
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	if !v.CanSeeDept(deptID) {
		return nil, notFound("部门不存在")
	}
	scopes, err := s.settings.FieldScopes(ctx)
	if err != nil {
		return nil, err
	}
	// 游标是偏移量：成员在两页之间有变化时可能重复或漏一个，客户端只应原样传回。
	members := v.Members(deptID, q.DirectOnly)
	page := &protocol.OrgContactPage{Items: []protocol.OrgContact{}}
	if start >= len(members) {
		return page, nil
	}
	end := min(start+limit, len(members))
	for _, u := range members[start:end] {
		page.Items = append(page.Items, v.Contact(u, scopes))
	}
	if end < len(members) {
		page.NextCursor = "c" + strconv.Itoa(end)
	}
	return page, nil
}

// ---- 人员 ----

// User 是 GET /api/v1/org/users/{user_id}：看得到时给完整资料；看不到但同在某个会话里时只给姓名（limited）；
// 其他情况 not_found。
func (s *Service) User(ctx context.Context, viewerID, userID int64) (*protocol.OrgContact, error) {
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	target, ok := v.s.User(userID)
	if !ok {
		return nil, notFound("人员不存在")
	}
	if v.CanSee(userID) {
		scopes, err := s.settings.FieldScopes(ctx)
		if err != nil {
			return nil, err
		}
		c := v.Contact(target, scopes)
		return &c, nil
	}
	shares, err := s.convs.SharesConv(ctx, viewerID, userID)
	if err != nil {
		return nil, err
	}
	if !shares {
		return nil, notFound("人员不存在")
	}
	c := LimitedContact(target)
	return &c, nil
}

// Me 是 GET /api/v1/org/me：本人资料，不做字段可见范围的过滤。
func (s *Service) Me(ctx context.Context, viewerID int64) (*protocol.OrgContact, error) {
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	c := v.Contact(v.Viewer, FieldScopes{})
	return &c, nil
}

// UpdateMe 是 PATCH /api/v1/org/me：改个性签名、分机，只改请求里出现的字段。
func (s *Service) UpdateMe(ctx context.Context, viewerID int64, req protocol.OrgUpdateMeRequest) (*protocol.OrgContact, error) {
	fields := map[string]string{}
	if req.Signature != nil && utf8.RuneCountInString(*req.Signature) > signatureMaxLen {
		fields["signature"] = "too_long"
	}
	if req.Extension != nil {
		switch {
		case len(*req.Extension) > extensionMaxLen:
			fields["extension"] = "too_long"
		case !extensionPattern.MatchString(*req.Extension):
			fields["extension"] = "invalid"
		}
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}
	if req.Signature != nil || req.Extension != nil {
		err := s.store.UpdateProfile(ctx, viewerID, req.Signature, req.Extension, s.now().UTC())
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("改资料时没有已登录的用户 %d", viewerID)
		} else if err != nil {
			return nil, err
		}
		s.notifier.OrgChanged(ctx)
	}
	return s.Me(ctx, viewerID)
}
