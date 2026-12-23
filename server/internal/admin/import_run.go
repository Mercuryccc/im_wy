package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/task"
	"im/server/internal/xlsx"
)

// 导入的写入：im-server 确认后投递任务，im-worker 在一个事务里写入（RegisterTasks）。

const (
	hashWorkers     = 4 // 同时计算几个密码哈希，每个占 64 MB 内存
	importFailedMsg = "写入时出错，已全部撤销，请重新上传"
)

type importJob struct {
	ID int64 `json:"id"`
}

// KindImport 是写入导入的人员和部门的任务。
var KindImport = task.Kind{Name: "admin.import_users", Queue: "admin.import", Summary: func(p []byte) string {
	var job importJob
	_ = json.Unmarshal(p, &job)
	return fmt.Sprintf("导入 %d", job.ID)
}}

// Sealer 加密暂存的初始密码，由 file.KEK 实现；ad 绑定用途，密文不能挪给别的记录。
type Sealer interface {
	Seal(ad string, plain []byte) []byte
	Open(ad string, sealed []byte) ([]byte, error)
}

func passwordsAD(id int64) string { return fmt.Sprintf("user_imports.passwords/%d", id) }

func (h *Handler) confirmImport(c *gin.Context, a *Actor) (int, any, error) {
	v, err := h.svc.ConfirmImport(c.Request.Context(), a, pathID(c, "import_id"))
	return http.StatusAccepted, v, err
}

// ConfirmImport 确认写入：标为写入中并投递任务。同一时间只有一次导入在写入。
func (s *Service) ConfirmImport(ctx context.Context, a *Actor, id int64) (*protocol.AdminImport, error) {
	err := s.change(ctx, a, sysOnly, func(x *change) error {
		v, err := s.importView(ctx, x.q, id)
		if err != nil {
			return err
		}
		if v.Status != protocol.AdminImportChecked {
			return fail(http.StatusGone, protocol.CodeAdminImportExpired, "校验结果已过期或已经导入，请重新上传", nil)
		}
		running, err := x.q.GetRunningImport(ctx)
		if err == nil {
			return fail(http.StatusConflict, protocol.CodeConflict, "另一次导入正在写入，请稍后再试", map[string]any{"import_id": running})
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if v.OKRows == 0 {
			return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "没有可导入的行", nil)
		}
		if err := x.q.StartImport(ctx, db.StartImportParams{ConfirmedBy: nullID(a.UserID), ConfirmedIp: a.IP, ConfirmedAt: nullTime(x.now), ID: id}); err != nil {
			return err
		}
		x.log(entry{action: "admin.import.confirm", target: importTarget(id), label: v.FileName, summary: "确认导入 " + v.FileName,
			detail: map[string]any{"ok_rows": v.OKRows}})
		_, err = task.EnqueueTo(ctx, x.q, KindImport, importJob{ID: id}, x.now)
		return err
	})
	if err != nil {
		return nil, err
	}
	select {
	case s.importWake <- struct{}{}:
	default:
	}
	return s.importView(ctx, s.q, id)
}

// RegisterTasks 登记导入任务，由 im-worker 执行。
func (s *Service) RegisterTasks(reg *task.Registry) {
	reg.AddQueue(task.QueueConfig{Name: KindImport.Queue, Label: "人员导入", Concurrency: 1, Timeout: 20 * time.Minute})
	reg.Handle(KindImport, func(ctx context.Context, t *task.Task) error {
		var job importJob
		if err := t.Decode(&job); err != nil {
			return err
		}
		return s.runImport(ctx, job.ID, func() (*sql.Tx, error) { return t.Tx(ctx) })
	})
}

// secret 是给一行人员生成的初始密码。
type secret struct {
	password, hash string
	mustChange     bool
}

// runImport 写入一次导入。写入出错时撤销全部写入并标为 failed，不重试；连数据库都用不了时返回错误，由任务框架重试。
func (s *Service) runImport(ctx context.Context, id int64, begin func() (*sql.Tx, error)) error {
	v, err := s.importView(ctx, s.q, id)
	if err != nil {
		return err
	}
	if v.Status != protocol.AdminImportImporting {
		return nil // 已经写入，或等太久作废了
	}
	d, err := s.importData(ctx, s.q, id)
	if err != nil {
		return err
	}
	skip, skipDepts := map[int]bool{}, map[int]bool{} // 上传时有问题的行：和校验报告一致，后来没有问题了也不导入
	for _, i := range v.Issues {
		if i.Sheet == protocol.AdminSheetUsers {
			skip[i.Row] = true
		} else {
			skipDepts[i.Row] = true
		}
	}
	d.Depts = slices.DeleteFunc(d.Depts, func(r xlsx.Row) bool { return skipDepts[r.N] })
	secrets, err := s.importSecrets(ctx, d, skip) // 几千个哈希要算一分钟左右，放在事务之前
	if err != nil {
		return err
	}
	tx, err := begin()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "SAVEPOINT user_import"); err != nil {
		return err
	}
	q := s.q.WithTx(tx)
	err = s.writeImport(ctx, q, id, d, secrets)
	if err == nil {
		return nil
	}
	s.log.ErrorContext(ctx, "导入人员失败", "import_id", id, "err", err)
	if _, e := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT user_import"); e != nil {
		return errors.Join(err, e)
	}
	msg := importFailedMsg
	var known *Error
	if errors.As(err, &known) {
		msg = known.Body.Msg
	}
	return q.FailImport(ctx, db.FailImportParams{Error: msg, ID: id})
}

// importSecrets 给可以导入的每一行生成初始密码和哈希。
func (s *Service) importSecrets(ctx context.Context, d *importData, skip map[int]bool) (map[int]secret, error) {
	st, err := s.settings.LoginSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int]secret{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	rows := make(chan int)
	for range hashWorkers {
		wg.Go(func() {
			for n := range rows {
				sec := secret{password: auth.InitialPassword(st.Password), mustChange: st.Password.ForceChangeAfterReset}
				var e error
				sec.hash, e = s.accounts.HashPassword(sec.password)
				mu.Lock()
				err = errors.Join(err, e)
				out[n] = sec
				mu.Unlock()
			}
		})
	}
	for _, r := range d.Users {
		if !skip[r.N] && ctx.Err() == nil {
			rows <- r.N
		}
	}
	close(rows)
	wg.Wait()
	return out, errors.Join(err, ctx.Err())
}

// writeImport 在事务 q 里按现在的数据重新校验并写入：先建部门，再建人员；上传后才有问题的行（工号被占用等）跳过。
func (s *Service) writeImport(ctx context.Context, q *db.Queries, id int64, d *importData, secrets map[int]secret) error {
	snap, err := org.LockSnapshot(ctx, q)
	if err != nil {
		return err
	}
	run, err := q.LockImport(ctx, id)
	if err != nil {
		return err
	}
	if run.Status != protocol.AdminImportImporting {
		return nil
	}
	x := &change{q: q, a: &Actor{UserID: run.ConfirmedBy.Int64, IP: run.ConfirmedIp}, now: s.now()}
	if err := x.a.load(ctx, q, snap); err != nil {
		return err
	}
	if !x.a.sysadmin {
		return forbidden("确认导入的人已经不是系统管理员，没有写入")
	}
	p, err := d.check(ctx, q, snap)
	if err != nil {
		return err
	}
	if err := x.importDepts(ctx, p); err != nil {
		return err
	}
	list := [][]string{} // 初始密码清单
	sorts := map[int64]int{}
	for _, u := range p.users {
		sec, ok := secrets[u.row]
		if !ok {
			continue
		}
		n := u.newUser
		n.passwordHash, n.mustChange = sec.hash, sec.mustChange
		for i, key := range u.depts {
			m := protocol.OrgMembership{DeptID: p.existing[key], Primary: i == 0}
			if m.Primary {
				m.Title = u.title
			}
			if sorts[m.DeptID] == 0 {
				sorts[m.DeptID] = x.a.snap.LastSort(m.DeptID, 0)
			}
			m.Sort = sorts[m.DeptID]
			sorts[m.DeptID] = min(sorts[m.DeptID]+1, org.SortMax)
			n.depts = append(n.depts, m)
		}
		if _, err := x.insertUser(ctx, n); err != nil {
			var known *Error
			if errors.As(err, &known) {
				return fail(known.Status, known.Body.Code, fmt.Sprintf("「人员」表第 %d 行：%s。已全部撤销，请改好后重新上传", u.row, known.Body.Msg), nil)
			}
			return err
		}
		dept, _ := x.a.snap.Dept(n.depts[0].DeptID)
		list = append(list, []string{n.name, n.no, dept.Name, sec.password})
	}
	done := s.now()
	late := slices.DeleteFunc(p.issues, func(i protocol.AdminImportIssue) bool { // 校验报告里已经有的行不再说一遍
		_, ok := secrets[i.Row]
		return i.Sheet == protocol.AdminSheetUsers && !ok
	})
	result, err := json.Marshal(protocol.AdminImportResult{CreatedDepts: len(p.depts), CreatedUsers: len(list), SkippedRows: len(d.Users) - len(list),
		LateIssues: late, FinishedAt: done})
	if err != nil {
		return err
	}
	row := db.FinishImportParams{Result: result, PasswordsExpireAt: nullTime(done.Add(importTTL)), ID: id}
	if len(list) > 0 {
		plain, err := json.Marshal(list)
		if err != nil {
			return err
		}
		row.Passwords = nullString(string(s.sealer.Seal(passwordsAD(id), plain)))
	}
	return q.FinishImport(ctx, row)
}

// importDepts 建部门，把它们的 ID 记进 p.existing，并让 x.a.snap 含有新部门。
func (x *change) importDepts(ctx context.Context, p *importPlan) error {
	if len(p.depts) == 0 {
		return nil
	}
	paths, sorts := map[int64]string{}, map[int64]int{}
	for _, d := range p.depts {
		parent := p.existing[d.parent]
		if paths[parent] == "" {
			paths[parent], sorts[parent] = deptPath(x.a.snap, parent), lastDeptSort(x.a.snap, parent)
		}
		id, path, err := x.insertDept(ctx, parent, paths[parent], d.name, d.code, sorts[parent], protocol.AdminSourceImport)
		if err != nil {
			return err
		}
		sorts[parent]++
		p.existing[d.path], paths[id], sorts[id] = id, path, 1
	}
	snap, err := org.LockSnapshot(ctx, x.q)
	if err != nil {
		return err
	}
	x.a.snap = snap
	return nil
}
