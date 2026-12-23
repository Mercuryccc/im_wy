package space

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// grant 是一个人对一个目录项（或根目录）的权限；shared 不为 0 时权限来自共享，是他看得到的最外层共享文件夹。
type grant struct {
	perm   string
	shared int64
}

func (g grant) writable() bool {
	return g.perm == protocol.SpacePermAdmin || g.perm == protocol.SpacePermReadWrite || g.perm == protocol.SpaceSharePermEdit
}

// PathIDs 是 path 里的各级目录，从根目录下第一级开始。
func PathIDs(path string) []int64 {
	var out []int64
	for p := range strings.SplitSeq(strings.Trim(path, "/"), "/") {
		if id, err := strconv.ParseInt(p, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// childPath 是目录 e 的下级的 path；e 为 nil 表示根目录。
func childPath(e *db.SpaceEntry) string {
	if e == nil {
		return "/"
	}
	return ChildPath(e.Path, e.ID)
}

// ChildPath 是 path 里的目录 id 的下级的 path。
func ChildPath(path string, id int64) string { return path + strconv.FormatInt(id, 10) + "/" }

// grantOn 是 v 对 e（nil 表示根目录）的权限：先看整个空间的，没有时看个人空间里 e 和它的各级上级有没有共享给他，
// 嵌套共享取较大的权限。没有权限时 perm 为空。
func grantOn(ctx context.Context, q *db.Queries, v *viewer, sp *space, e *db.SpaceEntry) (grant, error) {
	if p := v.perm(sp); p != "" {
		return grant{perm: p}, nil
	}
	if e == nil || sp.Kind != protocol.SpaceKindPersonal || sp.state(v.snap) != protocol.SpaceStateActive || !v.snap.Active(v.id) {
		return grant{}, nil
	}
	line := append(PathIDs(e.Path), e.ID)
	rows, err := q.MyShares(ctx, db.MySharesParams{UserID: v.id, EntryIds: line})
	if err != nil {
		return grant{}, err
	}
	var g grant
	for _, id := range line {
		for _, r := range rows {
			if r.EntryID != id {
				continue
			}
			if g.shared == 0 {
				g.shared = id
			}
			if g.perm != protocol.SpaceSharePermEdit {
				g.perm = r.Perm
			}
		}
	}
	return g, nil
}

// entryAt 取空间里的目录项和 v 对它的权限；不存在、在回收站里、没有权限的一律 not_found。
func entryAt(ctx context.Context, q *db.Queries, v *viewer, sp *space, id int64) (*db.SpaceEntry, grant, error) {
	e, err := q.GetSpaceEntry(ctx, db.GetSpaceEntryParams{ID: id, SpaceID: sp.ID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && e.TrashID.Valid {
		return nil, grant{}, errNotFound()
	} else if err != nil {
		return nil, grant{}, err
	}
	g, err := grantOn(ctx, q, v, sp, &e)
	if err == nil && g.perm == "" {
		err = errNotFound()
	}
	return &e, g, err
}

// dirAt 同 entryAt，但要求是目录；id 为 0 是根目录，返回 nil。
func dirAt(ctx context.Context, q *db.Queries, v *viewer, sp *space, id int64) (*db.SpaceEntry, grant, error) {
	if id == 0 {
		g, err := grantOn(ctx, q, v, sp, nil)
		if err == nil && g.perm == "" {
			err = errNotFound()
		}
		return nil, g, err
	}
	e, g, err := entryAt(ctx, q, v, sp, id)
	if err == nil && !e.IsDir {
		err = errNotFound()
	}
	return e, g, err
}
