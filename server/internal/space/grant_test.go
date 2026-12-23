package space

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"im/server/internal/file"
	"im/server/internal/protocol"
)

// put 直接在表里建一个目录（size 小于 0）或文件，min 是修改时间（t0 之后的分钟数）。
func (e *env) put(t *testing.T, space, parent int64, name string, size int64, min int) int64 {
	t.Helper()
	path := "/"
	if parent != 0 {
		if err := e.conn.QueryRowContext(context.Background(),
			"SELECT CONCAT(path, id, '/') FROM space_entries WHERE id = ?", parent).Scan(&path); err != nil {
			t.Fatal(err)
		}
	}
	file := sql.NullInt64{Int64: 7000 + size, Valid: size >= 0}
	return e.exec(t, `INSERT INTO space_entries (space_id, parent_id, path, is_dir, name, name_key, file_id, version, size, updated_by, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`, space, parent, path, size < 0, name, strings.ToLower(name), file, max(size, 0), li,
		t0.Add(time.Duration(min)*time.Minute))
}

func (e *env) share(t *testing.T, space, entry, user int64, perm string) {
	t.Helper()
	e.exec(t, "INSERT INTO space_shares (entry_id, user_id, space_id, perm, created_at) VALUES (?, ?, ?, ?, ?)", entry, user, space, perm, t0)
}

// at 是 user 对目录项 id（0 为根目录）的权限；没有权限时为空。
func (e *env) at(t *testing.T, user, spaceID, id int64) grant {
	t.Helper()
	ctx := context.Background()
	v, err := e.svc.viewer(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := load(ctx, e.svc.q, spaceID, user)
	if err != nil {
		t.Fatal(err)
	}
	_, g, err := dirAt(ctx, e.svc.q, v, sp, id)
	var fe *file.Error
	if errors.As(err, &fe) && fe.Body.Code == protocol.CodeNotFound {
		return grant{}
	} else if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGrant(t *testing.T) {
	e := newEnv(t)
	sp, dept := e.spaceID(t, li, personal), e.spaceID(t, li, dept3)
	top := e.put(t, sp, 0, "上级", -1, 1)
	a := e.put(t, sp, top, "资料", -1, 1)
	b := e.put(t, sp, a, "内层", -1, 1)
	f := e.put(t, sp, b, "说明.txt", 5, 1)
	d := e.put(t, dept, 0, "制度", -1, 1)
	e.share(t, sp, a, qian, "view")
	e.share(t, sp, b, qian, "edit")
	e.share(t, sp, b, wang, "view")
	e.share(t, sp, a, chen, "edit") // 已停用
	type item struct {
		user, space, id int64
		want            grant
	}
	check := func(items ...item) {
		t.Helper()
		for _, c := range items {
			if got := e.at(t, c.user, c.space, c.id); got != c.want {
				t.Errorf("%d 对空间 %d 的 %d = %+v，应为 %+v", c.user, c.space, c.id, got, c.want)
			}
		}
	}
	check(
		item{li, sp, b, grant{perm: "admin"}}, item{wang, dept, d, grant{perm: "readwrite"}}, item{qian, dept, d, grant{}},
		// 共享只管文件夹和其中的内容；嵌套共享取较大的权限，路径从最外层开始
		item{qian, sp, 0, grant{}}, item{qian, sp, top, grant{}},
		item{qian, sp, a, grant{"view", a}}, item{qian, sp, b, grant{"edit", a}},
		item{wang, sp, a, grant{}}, item{wang, sp, b, grant{"view", b}},
		item{chen, sp, a, grant{}}, item{zhao, sp, a, grant{}},
		// 文件不是目录；别的空间的目录
		item{li, sp, f, grant{}}, item{li, dept, a, grant{}}, item{li, sp, 99999, grant{}},
	)
	e.exec(t, "UPDATE space_entries SET trash_id = ? WHERE id IN (?, ?)", b, b, f)
	check(item{li, sp, b, grant{}}, item{qian, sp, b, grant{}}, item{qian, sp, a, grant{"view", a}})
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li) // 主人停用后谁都看不到
	check(item{qian, sp, a, grant{}}, item{li, sp, a, grant{}})
}
