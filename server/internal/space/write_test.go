package space

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// mkdir 经接口新建目录，返回 ID。
func (e *env) mkdir(t *testing.T, user, space, parent int64, name string) int64 {
	t.Helper()
	var out protocol.SpaceEntry
	e.call(t, user, "POST", fmt.Sprintf("/%d/dirs", space), fmt.Sprintf(`{"parent_id": %d, "name": %q}`, parent, name), 201, &out)
	if out.ID == 0 || out.ParentID != parent || out.Kind != "dir" || out.UpdatedBy.ID != user {
		t.Fatalf("新建目录 = %+v", out)
	}
	return out.ID
}

func TestMkdir(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	path := fmt.Sprintf("/%d/dirs", sp)
	a := e.mkdir(t, wang, sp, 0, "  技术方案 ")
	e.now = t0.Add(time.Hour)
	b := e.mkdir(t, li, sp, a, "Report")
	if got := e.names(t, wang, sp, fmt.Sprintf("parent_id=%d", a)); !slices.Equal(got, []string{"Report"}) {
		t.Errorf("下级 = %v", got)
	}
	var up protocol.SpaceEntry
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, a), "", 200, &up)
	if up.Name != "技术方案" || up.UpdatedBy.ID != li || !up.UpdatedAt.Equal(e.now) || up.DirCount != 1 {
		t.Errorf("上级目录 = %+v", up)
	}
	if len(e.audits) != 2 || e.audits[1].Action != "space.mkdir" || e.audits[1].Detail["name"] != "Report" || e.audits[1].Detail["entry_id"] != b {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	if got, want := e.flush(), []string{fmt.Sprintf("[9 17 19 21 50] [0 %d]", a)}; !slices.Equal(got, want) {
		t.Errorf("推送 = %v，应为 %v", got, want)
	}

	// 同名（不区分大小写）时建议新名称
	e.mkdir(t, wang, sp, a, "report (1)")
	err := e.call(t, wang, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "REPORT"}`, a), 409, nil)
	if wantCode(t, err, protocol.CodeSpaceNameExists); err.Details["suggested_name"] != "REPORT (2)" {
		t.Errorf("建议的名称 = %v", err.Details)
	}
	e.mkdir(t, wang, sp, a, "报告①") // 和“报告1”不算同名
	e.mkdir(t, wang, sp, a, "报告1")

	for _, c := range []struct {
		user int64
		body string
		want string
		code int
	}{
		{wang, `{"name": "x"}`, "map[parent_id:required]", 400},
		{wang, `{"parent_id": 0, "name": null}`, "map[name:required]", 400},
		{wang, `{"parent_id": 0, "name": " "}`, "map[name:required]", 400},
		{wang, `{"parent_id": 0, "name": ".."}`, "map[name:invalid]", 400},
		{wang, `{"parent_id": 0, "name": "a/b"}`, "map[name:invalid_char]", 400},
		{wang, `{"parent_id": 0, "name": "` + strings.Repeat("字", 129) + `"}`, "map[name:too_long]", 400},
		{wang, `[]`, "map[body:invalid_json]", 400},
	} {
		if err := e.call(t, c.user, "POST", path, c.body, c.code, nil); fmt.Sprint(err.Details["fields"]) != c.want {
			t.Errorf("%s = %v，应为 %s", c.body, err.Details, c.want)
		}
	}
	e.mkdir(t, wang, sp, 0, strings.Repeat("字", 128))

	// 只读成员不能写，不是成员的当作不存在
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", sp, wu, t0)
	wantCode(t, e.call(t, wu, "POST", path, `{"parent_id": 0, "name": "x"}`, 403, nil), protocol.CodeSpaceReadOnly)
	wantCode(t, e.call(t, qian, "POST", path, `{"parent_id": 0, "name": "x"}`, 404, nil), protocol.CodeNotFound)
	wantCode(t, e.call(t, wang, "POST", path, `{"parent_id": 99999, "name": "x"}`, 404, nil), protocol.CodeNotFound)

	// 最多 20 级
	parent := int64(0)
	for i := range maxDepth {
		parent = e.mkdir(t, wang, sp, parent, fmt.Sprintf("第%d级", i+1))
	}
	err = e.call(t, wang, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "x"}`, parent), 400, nil)
	if fmt.Sprint(err.Details["fields"]) != "map[parent_id:too_deep]" {
		t.Errorf("第 21 级 = %v", err)
	}
}

// 被共享的人按共享权限写，推送只含他看得到的目录。
func TestSharedMkdir(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, li, personal)
	a := e.mkdir(t, li, sp, 0, "资料")
	other := e.mkdir(t, li, sp, 0, "其他")
	e.share(t, sp, a, qian, "edit")
	e.share(t, sp, a, wang, "view")
	path := fmt.Sprintf("/%d/dirs", sp)
	b := e.mkdir(t, qian, sp, a, "钱敏建的")
	e.mkdir(t, li, sp, other, "x")
	wantCode(t, e.call(t, wang, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "x"}`, a), 403, nil), protocol.CodeSpaceReadOnly)
	for _, dir := range []int64{0, other} {
		wantCode(t, e.call(t, qian, "POST", path, fmt.Sprintf(`{"parent_id": %d, "name": "x"}`, dir), 404, nil), protocol.CodeNotFound)
	}
	want := []string{fmt.Sprintf("[%d] [%d]", wang, a), fmt.Sprintf("[%d] [0 %d %d]", li, a, other), fmt.Sprintf("[%d] [%d]", qian, a)}
	slices.Sort(want)
	if got := e.flush(); !slices.Equal(got, want) {
		t.Errorf("推送 = %v，应为 %v", got, want)
	}
	e.mkdir(t, qian, sp, b, "下级")
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li) // 主人停用后不再推给任何人
	if got := e.flush(); len(got) != 0 {
		t.Errorf("主人停用后的推送 = %v", got)
	}
}

// 同时新建同名目录只有一个成功。
func TestMkdirConcurrent(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	done := make(chan error)
	for range 8 {
		go func() {
			_, err := e.svc.Mkdir(context.Background(), Actor{UserID: wang}, sp, protocol.SpaceMkdirRequest{Name: "同名"})
			done <- err
		}()
	}
	ok := 0
	for range 8 {
		if <-done == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Errorf("成功了 %d 个", ok)
	}
}

func TestFreeName(t *testing.T) {
	taken := []sql.NullString{nameKey("报告 (1).docx")}
	for _, c := range []struct {
		name, want string
		dir        bool
	}{
		{"报告.docx", "报告 (2).docx", false}, {"方案", "方案 (1)", true}, {"v1.2", "v1.2 (1)", true}, {".gitignore", ".gitignore (1)", false},
		{strings.Repeat("字", 128), strings.Repeat("字", 124) + " (1)", true},
	} {
		if got := freeName(c.name, c.dir, taken); got != c.want {
			t.Errorf("%s → %s，应为 %s", c.name, got, c.want)
		}
	}
	// 编号用掉很多时也很快：这时锁着空间，占着连接。
	many := make([]sql.NullString, 40000)
	for i := range many {
		many[i] = nameKey(fmt.Sprintf("%s (%d)", strings.Repeat("报", 120), i+1))
	}
	start := time.Now()
	if got := freeName(strings.Repeat("报", 120), true, many); !strings.HasSuffix(got, " (40001)") || time.Since(start) > time.Second {
		t.Errorf("%s，用了 %v", got, time.Since(start))
	}
}

// 窗口内的变化合并成一次推出，之后的重新计时。
func TestChangeBatch(t *testing.T) {
	got := make(chan string, 4)
	b := &changeBatch{window: 20 * time.Millisecond, pending: map[int64][]int64{}, flush: func(id int64, dirs []int64) { got <- fmt.Sprint(id, dirs) }}
	b.add(1, []int64{0, 5})
	b.add(1, []int64{5, 7})
	b.add(1, nil)
	if s := <-got; s != "1 [0 5 7]" {
		t.Errorf("合并后 = %s", s)
	}
	b.add(1, []int64{9})
	if s := <-got; s != "1 [9]" {
		t.Errorf("第二次 = %s", s)
	}
}

// accessors 与逐人判断权限的结果一致。
func TestAccessors(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, "项目周会", wang, li, qian)
	id := e.exec(t, "INSERT INTO spaces (kind, owner_ref, quota_bytes, created_at) VALUES ('group', ?, 100, ?)", conv, t0)
	snap, err := e.svc.org.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{id, e.spaceID(t, wang, dept3), e.spaceID(t, qian, protocol.SpaceListQuery{DeptID: 4}), e.spaceID(t, wang, personal)} {
		sp, err := load(ctx, e.svc.q, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := accessors(ctx, e.svc.q, snap, sp)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		var want []int64
		for _, u := range []int64{wang, zhang, wu, li, qian, chen, zhao, admin} {
			if e.get(t, u, id) != nil {
				want = append(want, u)
			}
		}
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("空间 %d 能访问的人 = %v，应为 %v", id, got, want)
		}
	}
}

// slots 按 name 和 subject 数同时进行的，和 kv 里的一样，只是在内存里。
type slots struct {
	mu   sync.Mutex
	held map[string]int
}

func (s *slots) Acquire(_ context.Context, name, subject string, limit int, _ time.Duration, _ time.Time) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := name + " " + subject
	if s.held[k] >= limit {
		return "", false, nil
	}
	s.held[k]++
	return k, true, nil
}

func (s *slots) Release(_ context.Context, _, _, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held[token]--
	return nil
}

// 一个人同时发很多写请求：只有 6 个在等空间的锁，其余马上拒绝，占不满数据库连接，别人照常用。
func TestWriteConcurrency(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	r := gin.New()
	h := NewHandler(e.svc, func(*gin.Context) {}, func(c *gin.Context) int64 { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); return id })
	h.SetLimiter(ratelimit.New(allowed{"space.writes " + strconv.Itoa(wang): 1000, "space.writes " + strconv.Itoa(li): 1000}, &slots{held: map[string]int{}}, nil))
	h.Register(r)
	e.h = r
	e.conn.SetMaxOpenConns(10)
	tx, err := e.conn.Begin() // 别的写操作正锁着这个空间
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := db.New(tx).LockSpace(t.Context(), sp); err != nil {
		t.Fatal(err)
	}
	const n = 60
	codes := make(chan int, n)
	for range n {
		go func() {
			req := httptest.NewRequest("POST", fmt.Sprintf("/api/v1/spaces/%d/dirs", sp), strings.NewReader(`{"parent_id":0,"name":"报告"}`))
			req.Header.Set("X-User", strconv.Itoa(wang))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	got := map[int]int{}
	wait := func(k int) {
		t.Helper()
		for range k {
			select {
			case c := <-codes:
				got[c]++
			case <-time.After(20 * time.Second):
				t.Fatalf("一直没有返回，已经返回的 %v", got)
			}
		}
	}
	if wait(n - writeConcurrency); got[429] != n-writeConcurrency {
		t.Fatalf("锁着的时候返回 %v", got)
	}
	e.call(t, li, "GET", "", "", 200, nil) // 连接没有占满
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if wait(writeConcurrency); got[201] != 1 || got[409] != writeConcurrency-1 {
		t.Errorf("一共返回 %v", got)
	}
}

// allowed 是每个名称还能用几次。
type allowed map[string]int

var allowMu sync.Mutex

func (a allowed) Allow(_ context.Context, name, subject string, _ kv.Limit, _ time.Time) (bool, time.Duration, error) {
	allowMu.Lock()
	defer allowMu.Unlock()
	a[name+" "+subject]--
	return a[name+" "+subject] >= 0, 90 * time.Second, nil
}

// 移动、删除、恢复目录合起来限频，按人计，超过时什么都不改；移动文件不算。
func TestDirLimit(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	a, b := e.mkdir(t, wang, sp, 0, "甲"), e.mkdir(t, wang, sp, 0, "乙")
	f, _ := e.add(t, wang, sp, 0, e.upload(t, wang, sp, "1.txt", "one"), "", 201)
	left := allowed{"space.dirs " + strconv.Itoa(wang): 3}
	e.svc.limiter = left
	move := func(id, to int64, want int) protocol.Error {
		t.Helper()
		return e.call(t, wang, "POST", fmt.Sprintf("/%d/entries/%d/move", sp, id), fmt.Sprintf(`{"parent_id": %d}`, to), want, nil)
	}
	move(b, a, 200)
	e.del(t, wang, sp, b)
	e.call(t, wang, "POST", fmt.Sprintf("/%d/trash/%d/restore", sp, b), "", 200, nil)
	if err := move(b, 0, 429); err.Code != protocol.CodeRateLimited || err.Details["retry_after"] != 90.0 {
		t.Errorf("超过时 = %+v", err)
	}
	e.call(t, wang, "DELETE", fmt.Sprintf("/%d/entries/%d", sp, b), "", 429, nil)
	var parent int64
	if e.one(t, &parent, "SELECT parent_id FROM space_entries WHERE id = ? AND trash_id IS NULL", b); parent != a {
		t.Errorf("超过时还是改了：在 %d 里", parent)
	}
	move(f.ID, a, 200)
	if len(left) != 1 || left["space.dirs "+strconv.Itoa(wang)] != -2 {
		t.Errorf("剩下的次数不对：%v", left)
	}
}
