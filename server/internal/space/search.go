package space

import (
	"context"
	"slices"
	"strings"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 给文件搜索用的权限判断（docs/api/http/search.md「GET /api/v1/search/files」，scope 为 space）。

// Scope 是一个人能搜的范围：能访问的空间，和别人共享给他的文件夹（含下级目录）。
type Scope struct {
	Spaces  []int64
	Folders []int64
}

// SearchScope 返回 userID 能搜的范围。spaceID 不为 0 时只搜这个空间，是别人的个人空间时只有其中共享给他的文件夹；
// 空间不存在或无权访问时为 not_found。
func (s *Service) SearchScope(ctx context.Context, userID, spaceID int64) (*Scope, error) {
	v, err := s.viewer(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &Scope{}
	if spaceID != 0 {
		sp, err := load(ctx, s.q, spaceID, userID)
		if err != nil {
			return nil, err
		}
		if v.perm(sp) != "" {
			out.Spaces = []int64{spaceID}
			return out, nil
		}
	} else {
		spaces, err := s.mine(ctx, v)
		if err != nil {
			return nil, err
		}
		for _, sp := range spaces {
			out.Spaces = append(out.Spaces, sp.ID)
		}
	}
	if !v.snap.Active(userID) {
		return out, nil
	}
	shared, err := s.q.SharedWithMe(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, r := range shared {
		sp := &space{Space: r.Space}
		if (spaceID == 0 || sp.ID == spaceID) && sp.state(v.snap) == protocol.SpaceStateActive {
			out.Folders = append(out.Folders, r.SpaceEntry.ID)
		}
	}
	if spaceID != 0 && len(out.Folders) == 0 {
		return nil, errNotFound()
	}
	return out, nil
}

// Found 是搜到的一个文件；Path 是所在目录，从他看得到的一级开始，如“技术方案/评审”，在根目录时为空。
type Found struct {
	db.SpaceEntry
	Path string
}

// SearchResults 复核搜索结果：这些目录项里 userID 现在仍能在范围里看到的文件，回收站里的不算。
func (s *Service) SearchResults(ctx context.Context, userID, spaceID int64, ids []int64) (map[int64]Found, error) {
	scope, err := s.SearchScope(ctx, userID, spaceID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.LiveFileEntries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[int64]Found{}
	lines := map[int64][]int64{} // 文件 → 看得到的各级目录
	var dirs []int64
	for _, r := range rows {
		line := PathIDs(r.Path)
		if !slices.Contains(scope.Spaces, r.SpaceID) {
			i := slices.IndexFunc(line, func(id int64) bool { return slices.Contains(scope.Folders, id) })
			if i < 0 {
				continue
			}
			line = line[i:]
		}
		out[r.ID], lines[r.ID] = Found{SpaceEntry: r}, line
		dirs = append(dirs, line...)
	}
	if len(dirs) == 0 {
		return out, nil
	}
	slices.Sort(dirs)
	named, err := s.q.SpaceEntryNames(ctx, slices.Compact(dirs))
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, n := range named {
		names[n.ID] = n.Name
	}
	for id, f := range out {
		path := make([]string, len(lines[id]))
		for i, d := range lines[id] {
			path[i] = names[d]
		}
		f.Path = strings.Join(path, "/")
		out[id] = f
	}
	return out, nil
}
