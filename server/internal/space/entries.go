package space

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

const (
	pageDefault = 50
	pageMax     = 200
)

// views 是目录项对象（不带 path、my_perm、link）。
func views(ctx context.Context, q *db.Queries, snap *org.Snapshot, sp *space, userID int64, rows []db.SpaceEntry) ([]protocol.SpaceEntry, error) {
	out := make([]protocol.SpaceEntry, len(rows))
	dirs, files := map[int64]*protocol.SpaceEntry{}, map[int64]*protocol.SpaceEntry{}
	var ids []int64
	for i, r := range rows {
		out[i] = protocol.SpaceEntry{ID: r.ID, SpaceID: r.SpaceID, ParentID: r.ParentID, Kind: protocol.SpaceEntryDir, Name: r.Name,
			UpdatedBy: userRef(snap, r.UpdatedBy), UpdatedAt: r.UpdatedAt.UTC()}
		if r.IsDir {
			dirs[r.ID] = &out[i]
			ids = append(ids, r.ID)
			continue
		}
		out[i].Kind, out[i].Version = protocol.SpaceEntryFile, int(r.Version)
		out[i].File = &protocol.FileRef{ID: r.FileID.Int64, Name: r.Name, Size: r.Size, Mime: file.MimeOf(r.Name)}
		files[r.ID] = &out[i]
	}
	if len(files) > 0 {
		states, err := q.IndexStates(ctx, slices.Collect(maps.Keys(files)))
		if err != nil {
			return nil, err
		}
		for _, j := range states {
			files[j.EntryID].KBStatus = j.Status
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	counts, err := q.SpaceDirCounts(ctx, db.SpaceDirCountsParams{SpaceID: sp.ID, Dirs: ids})
	if err != nil {
		return nil, err
	}
	for _, c := range counts {
		if c.IsDir {
			dirs[c.ParentID].DirCount = int(c.N)
		} else {
			dirs[c.ParentID].FileCount = int(c.N)
		}
	}
	if sp.Kind != protocol.SpaceKindPersonal || sp.OwnerRef != userID {
		return out, nil
	}
	shares, err := q.ShareCounts(ctx, ids)
	for _, c := range shares {
		dirs[c.EntryID].ShareCount = int(c.N)
	}
	return out, err
}

// pathItems 是 path 上的各级目录和它们的名称；from 不为 0 时从这一级开始（被共享的人从共享的文件夹开始）。
func pathItems(ctx context.Context, q *db.Queries, path string, from int64) ([]protocol.SpacePathItem, error) {
	ids := PathIDs(path)
	if i := slices.Index(ids, from); i > 0 {
		ids = ids[i:]
	} else if from != 0 && i < 0 { // path 是共享的文件夹自己的上级，他看不到
		ids = nil
	}
	items := make([]protocol.SpacePathItem, len(ids))
	if len(ids) == 0 {
		return items, nil
	}
	rows, err := q.SpaceEntryNames(ctx, ids)
	for _, r := range rows {
		items[slices.Index(ids, r.ID)] = protocol.SpacePathItem{ID: r.ID, Name: r.Name}
	}
	return items, err
}

// open 取 userID 的权限数据和空间；不判断权限，空间不存在时回 not_found。
func (s *Service) open(ctx context.Context, userID, spaceID int64) (*viewer, *space, error) {
	v, err := s.viewer(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	sp, err := load(ctx, s.q, spaceID, userID)
	return v, sp, err
}

// sortKey 是目录列表里一项的排序键，也是游标的内容：目录在前，再按时间或大小，再按名称的拼音，读音相同的按名称，最后按 ID。
// 拼音不放进游标，由名称算出。按拼音排序以前的游标里名称的键是 s，解出来没有名称，按游标不对处理。
type sortKey struct {
	File   bool   `json:"f,omitempty"`
	Num    int64  `json:"n,omitempty"`
	Name   string `json:"k"`
	ID     int64  `json:"i"`
	pinyin string
}

func (k sortKey) compare(o sortKey, desc bool) int {
	if k.File != o.File {
		if o.File {
			return -1
		}
		return 1
	}
	r := cmp.Or(cmp.Compare(k.Num, o.Num), strings.Compare(k.pinyin, o.pinyin), strings.Compare(k.Name, o.Name), cmp.Compare(k.ID, o.ID))
	if desc {
		return -r
	}
	return r
}

func keyOf(e *db.SpaceEntry, sort string) sortKey {
	k := sortKey{File: !e.IsDir, Name: e.NameKey.String, ID: e.ID, pinyin: org.SortKey(e.NameKey.String)}
	switch {
	case sort == protocol.SpaceSortUpdatedAt:
		k.Num = e.UpdatedAt.UnixMilli()
	case sort == protocol.SpaceSortSize && !e.IsDir:
		k.Num = e.Size
	}
	return k
}

func encodeCursor(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(s string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(raw, v) != nil {
		return invalid("cursor", "invalid")
	}
	return nil
}

// pageSize 是每页条数，不填用默认值 def。
func pageSize(limit, def, most int) (int, error) {
	switch {
	case limit == 0:
		return def, nil
	case limit < 1 || limit > most:
		return 0, invalid("limit", "out_of_range")
	}
	return limit, nil
}

// Entries 列出一个目录的直接下级（spaces.md「GET /api/v1/spaces/{space_id}/entries」）。
func (s *Service) Entries(ctx context.Context, userID, spaceID int64, req protocol.SpaceEntriesQuery) (*protocol.SpaceEntriesResponse, error) {
	sort, order := cmp.Or(req.Sort, protocol.SpaceSortUpdatedAt), req.Order
	if order == "" && sort == protocol.SpaceSortName {
		order = protocol.SpaceOrderAsc
	}
	order = cmp.Or(order, protocol.SpaceOrderDesc)
	switch {
	case !slices.Contains([]string{protocol.SpaceSortUpdatedAt, protocol.SpaceSortName, protocol.SpaceSortSize}, sort):
		return nil, invalid("sort", "invalid")
	case order != protocol.SpaceOrderAsc && order != protocol.SpaceOrderDesc:
		return nil, invalid("order", "invalid")
	}
	n, err := pageSize(req.Limit, pageDefault, pageMax)
	if err != nil {
		return nil, err
	}
	var after *sortKey
	if req.Cursor != "" {
		after = &sortKey{}
		if err := decodeCursor(req.Cursor, after); err != nil {
			return nil, err
		} else if after.Name == "" {
			return nil, invalid("cursor", "invalid")
		}
		after.pinyin = org.SortKey(after.Name)
	}
	v, sp, err := s.open(ctx, userID, spaceID)
	if err != nil {
		return nil, err
	}
	dir, g, err := dirAt(ctx, s.q, v, sp, req.ParentID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.SpaceChildren(ctx, db.SpaceChildrenParams{SpaceID: sp.ID, ParentID: req.ParentID})
	if err != nil {
		return nil, err
	}
	resp := &protocol.SpaceEntriesResponse{MyPerm: g.perm}
	desc := order == protocol.SpaceOrderDesc
	type item struct {
		key sortKey
		row *db.SpaceEntry
	}
	items := make([]item, 0, len(rows))
	for i := range rows {
		if rows[i].IsDir {
			resp.DirCount++
		}
		if k := keyOf(&rows[i], sort); after == nil || k.compare(*after, desc) > 0 {
			items = append(items, item{k, &rows[i]})
		}
	}
	resp.FileCount = len(rows) - resp.DirCount
	slices.SortFunc(items, func(a, b item) int { return a.key.compare(b.key, desc) })
	if len(items) > n {
		items = items[:n]
		resp.NextCursor = encodeCursor(items[n-1].key)
	}
	page := make([]db.SpaceEntry, len(items))
	for i, it := range items {
		page[i] = *it.row
	}
	if resp.Items, err = views(ctx, s.q, v.snap, sp, userID, page); err != nil {
		return nil, err
	}
	resp.Path, err = pathItems(ctx, s.q, childPath(dir), g.shared)
	return resp, err
}

// Entry 是目录项详情（spaces.md「GET /api/v1/spaces/{space_id}/entries/{entry_id}」），不含 link，由 HTTP 层按访问的地址补上。
func (s *Service) Entry(ctx context.Context, userID, spaceID, entryID int64) (*protocol.SpaceEntry, error) {
	v, sp, err := s.open(ctx, userID, spaceID)
	if err != nil {
		return nil, err
	}
	e, g, err := entryAt(ctx, s.q, v, sp, entryID)
	if err != nil {
		return nil, err
	}
	out, err := views(ctx, s.q, v.snap, sp, userID, []db.SpaceEntry{*e})
	if err != nil {
		return nil, err
	}
	items, err := pathItems(ctx, s.q, e.Path, g.shared)
	out[0].Path, out[0].MyPerm = &items, g.perm
	return &out[0], err
}
