package space

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
)

// 名称和目录的限制（spaces.md「名称规则」）。
const (
	nameMax  = 128
	maxDepth = 20
)

func errReadOnly() error {
	return fail(http.StatusForbidden, protocol.CodeSpaceReadOnly, "你在这里只有只读权限", nil)
}

// change 是对一个空间的一次写操作，在锁住空间的事务里进行；推送和操作日志在提交后发出。
type change struct {
	tx      *sql.Tx
	q       *db.Queries
	actor   Actor
	v       *viewer
	sp      *space
	now     time.Time
	dirs    []int64 // 内容有变化的目录，推 space_entries_changed
	updated []int64 // 推 space_updated 的人
	role    string  // 写进日志的身份；系统管理员在后台操作时填，空表示普通用户
	audits  []auth.AuditEntry
}

// write 锁住空间 spaceID 后执行 fn，成功才提交；锁住后重新取权限数据，同一空间的写操作排队。
func (s *Service) write(ctx context.Context, a Actor, spaceID int64, fn func(c *change) error) error {
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return err
	}
	c := &change{actor: a, now: s.now()}
	err = s.inTx(ctx, func(tx *sql.Tx, q *db.Queries) error {
		c.tx, c.q = tx, q
		row, err := q.LockSpace(ctx, spaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound()
		} else if err != nil {
			return err
		}
		if c.v, err = newViewer(ctx, q, snap, a.UserID); err != nil {
			return err
		}
		all, err := withGroups(ctx, q, []db.Space{row}, a.UserID)
		if err != nil {
			return err
		}
		c.sp = &all[0]
		return fn(c)
	})
	if err != nil {
		return err
	}
	for _, e := range c.audits {
		s.auditor.Record(ctx, e)
	}
	s.changes.add(spaceID, c.dirs)
	s.pushUpdated(spaceID, c.updated)
	return nil
}

// record 记一条操作日志，对象是目录项 entry，为 0 时是空间本身；what 说明做了什么。
func (c *change) record(action string, entry int64, what string, detail map[string]any) {
	detail["space_id"] = c.sp.ID
	target := "space:" + strconv.FormatInt(c.sp.ID, 10)
	if entry != 0 {
		target = "space_entry:" + strconv.FormatInt(entry, 10)
	}
	name := c.sp.name(c.v.snap)
	c.audits = append(c.audits, auth.AuditEntry{Action: action, ActorID: c.actor.UserID, Role: c.role, Target: target, TargetLabel: name,
		Summary: name + "：" + what, IP: c.actor.IP, Detail: detail})
}

// writableDir 取要写入的目录（0 为根目录，返回 nil）：能访问但只有只读权限时回 space_readonly。
func (c *change) writableDir(ctx context.Context, id int64) (*db.SpaceEntry, error) {
	d, g, err := dirAt(ctx, c.q, c.v, c.sp, id)
	if err == nil && !g.writable() {
		err = errReadOnly()
	}
	return d, err
}

// touch 记下目录的修改（直接下级有增减或改名），并推给正在看它的人；根目录没有修改时间。
func (c *change) touch(ctx context.Context, dirID int64) error {
	if !slices.Contains(c.dirs, dirID) {
		c.dirs = append(c.dirs, dirID)
	}
	if dirID == 0 {
		return nil
	}
	return c.q.TouchSpaceEntry(ctx, db.TouchSpaceEntryParams{UpdatedBy: c.actor.UserID, UpdatedAt: c.now, ID: dirID})
}

// view 是改完以后的目录项对象。
func (c *change) view(ctx context.Context, id int64) (*protocol.SpaceEntry, error) {
	e, err := c.q.GetSpaceEntry(ctx, db.GetSpaceEntryParams{ID: id, SpaceID: c.sp.ID})
	if err != nil {
		return nil, err
	}
	out, err := views(ctx, c.q, c.v.snap, c.sp, c.actor.UserID, []db.SpaceEntry{e})
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

// dropBidi 去掉改变文字方向的字符，给 strings.Map 用。
func dropBidi(r rune) rune {
	if unicode.Is(unicode.Bidi_Control, r) {
		return -1
	}
	return r
}

// cleanName 去掉首尾空白后按名称规则检查；fields 里的字段名固定是 name。
func cleanName(name string) (string, error) {
	n := strings.TrimSpace(name)
	reason := file.NameProblem(n)
	switch {
	case n == "." || n == "..":
		reason = "invalid"
	case utf8.RuneCountInString(n) > nameMax && reason != "invalid_char":
		reason = "too_long"
	}
	if reason != "" {
		return "", invalid("name", reason)
	}
	return n, nil
}

// nameKey 是比较名称用的键：不区分大小写。
func nameKey(name string) sql.NullString {
	return sql.NullString{String: strings.ToLower(name), Valid: true}
}

// sameName 返回目录里与 name 同名的目录项，没有时为 nil。
func (c *change) sameName(ctx context.Context, parentID int64, name string) (*db.SpaceEntry, error) {
	e, err := c.q.SpaceEntryByName(ctx, db.SpaceEntryByNameParams{SpaceID: c.sp.ID, ParentID: parentID, NameKey: nameKey(name)})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &e, err
}

// nameFree 检查目录里没有与 name 同名的（except 除外），有时回 space_name_exists，带建议的新名称。
func (c *change) nameFree(ctx context.Context, parentID int64, name string, isDir bool, except int64) error {
	same, err := c.sameName(ctx, parentID, name)
	if err != nil || same == nil || same.ID == except {
		return err
	}
	return c.nameTaken(ctx, parentID, name, isDir)
}

func (c *change) nameTaken(ctx context.Context, parentID int64, name string, isDir bool) error {
	keys, err := c.q.SpaceNameKeys(ctx, db.SpaceNameKeysParams{SpaceID: c.sp.ID, ParentID: parentID})
	if err != nil {
		return err
	}
	return fail(http.StatusConflict, protocol.CodeSpaceNameExists, "这个目录里已有同名的文件或目录",
		map[string]any{"suggested_name": freeName(name, isDir, keys)})
}

// freeName 是不与 taken 重复的名称：“技术方案 (1)”“报告 (1).docx”；太长时截短主名。
func freeName(name string, isDir bool, taken []sql.NullString) string {
	base, ext := name, ""
	if !isDir && path.Ext(name) != name { // “.gitignore” 整个是主名
		ext = path.Ext(name)
		base = strings.TrimSuffix(name, ext)
	}
	used := make(map[sql.NullString]bool, len(taken))
	for _, k := range taken {
		used[k] = true
	}
	for i := 1; ; i++ {
		tail := fmt.Sprintf(" (%d)%s", i, ext)
		b := []rune(base)
		if over := len(b) + utf8.RuneCountInString(tail) - nameMax; over > 0 {
			b = b[:max(len(b)-over, 0)]
		}
		if n := string(b) + tail; !used[nameKey(n)] {
			return n
		}
	}
}

// Mkdir 新建目录（spaces.md「POST /api/v1/spaces/{space_id}/dirs」）。
func (s *Service) Mkdir(ctx context.Context, a Actor, spaceID int64, req protocol.SpaceMkdirRequest) (out *protocol.SpaceEntry, err error) {
	name, err := cleanName(req.Name)
	if err != nil {
		return nil, err
	}
	err = s.write(ctx, a, spaceID, func(c *change) error {
		dir, err := c.writableDir(ctx, req.ParentID)
		if err != nil {
			return err
		}
		at := childPath(dir)
		if len(PathIDs(at)) >= maxDepth {
			return invalid("parent_id", "too_deep")
		}
		if err := c.nameFree(ctx, req.ParentID, name, true, 0); err != nil {
			return err
		}
		id, err := c.q.InsertSpaceEntry(ctx, db.InsertSpaceEntryParams{SpaceID: spaceID, ParentID: req.ParentID, Path: at, IsDir: true,
			Name: name, NameKey: nameKey(name), UpdatedBy: a.UserID, UpdatedAt: c.now})
		if err != nil {
			return err
		}
		c.record("space.mkdir", id, "新建文件夹“"+name+"”", map[string]any{"entry_id": id, "name": name, "parent_id": req.ParentID})
		if err := c.touch(ctx, req.ParentID); err != nil {
			return err
		}
		out, err = c.view(ctx, id)
		return err
	})
	return out, err
}
