package org

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"im/server/internal/db"
)

// MySQLStore 是 Store 的 MySQL 实现，查询由 sqlc 根据 server/queries/org.sql 生成。
type MySQLStore struct {
	db *sql.DB
	q  *db.Queries
}

// NewMySQLStore 返回用连接池 conn 的 MySQLStore。
func NewMySQLStore(conn *sql.DB) *MySQLStore {
	return &MySQLStore{db: conn, q: db.New(conn)}
}

// State 实现 Store。
func (s *MySQLStore) State(ctx context.Context) (State, error) {
	return state(ctx, s.q)
}

func state(ctx context.Context, q *db.Queries) (State, error) {
	r, err := q.GetOrgState(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return State{}, nil // 还没有任何变更
	case err != nil:
		return State{}, fmt.Errorf("读组织变更序号：%w", err)
	}
	return State{Seq: r.Seq, FullSeq: r.FullSeq}, nil
}

// Load 实现 Store：在一个可重复读的只读事务里读，序号和数据是同一时刻的。
func (s *MySQLStore) Load(ctx context.Context) (*Data, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	d, err := load(ctx, s.q.WithTx(tx))
	if err != nil {
		return nil, err
	}
	return d, tx.Commit()
}

func load(ctx context.Context, q *db.Queries) (d *Data, err error) {
	d = &Data{}
	if d.State, err = state(ctx, q); err != nil {
		return nil, err
	}
	if d.Depts, err = loadDepts(ctx, q); err != nil {
		return nil, err
	}
	if d.Users, err = loadUsers(ctx, q); err != nil {
		return nil, err
	}
	if d.Rules, err = loadRules(ctx, q); err != nil {
		return nil, err
	}
	return d, nil
}

func loadDepts(ctx context.Context, q *db.Queries) ([]Dept, error) {
	rows, err := q.ListDepartments(ctx)
	if err != nil {
		return nil, fmt.Errorf("读部门：%w", err)
	}
	out := make([]Dept, 0, len(rows))
	for _, r := range rows {
		d := Dept{ID: r.ID, ParentID: r.ParentID.Int64, Name: r.Name, Sort: int(r.Sort), Seq: r.OrgSeq, Deleted: r.DeletedAt.Valid}
		if len(r.LeaderIds) > 0 && string(r.LeaderIds) != "null" {
			if err := json.Unmarshal(r.LeaderIds, &d.LeaderIDs); err != nil {
				return nil, fmt.Errorf("部门 %d 的 leader_ids 格式不对：%w", r.ID, err)
			}
		}
		out = append(out, d)
	}
	return out, nil
}

func loadUsers(ctx context.Context, q *db.Queries) ([]User, error) {
	rows, err := q.ListOrgUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("读人员：%w", err)
	}
	ms, err := q.ListUserDepartments(ctx)
	if err != nil {
		return nil, fmt.Errorf("读所属部门：%w", err)
	}
	byUser := map[int64][]Membership{}
	for _, m := range ms {
		byUser[m.UserID] = append(byUser[m.UserID], Membership{DeptID: m.DeptID, Title: m.Title, Primary: m.IsPrimary, Sort: int(m.Sort)})
	}
	out := make([]User, 0, len(rows))
	for _, r := range rows {
		u := User{
			ID: r.ID, Username: r.Username, DisplayName: r.DisplayName,
			Disabled: r.Status != "active", Builtin: r.Source == "builtin",
			Phone: r.Phone, Extension: r.Extension, Office: r.Office, Signature: r.Signature, Seq: r.OrgSeq,
			Depts: byUser[r.ID],
		}
		if r.AvatarFileID.Valid {
			u.AvatarVer, u.AvatarFile = r.AvatarVer, r.AvatarFileID.Int64
		}
		sort.SliceStable(u.Depts, func(i, j int) bool { return u.Depts[i].Primary && !u.Depts[j].Primary })
		out = append(out, u)
	}
	return out, nil
}

// ruleScope 是 visibility_rules.scope 的 JSON。
type ruleScope struct {
	DeptIDs []int64 `json:"dept_ids"`
	UserIDs []int64 `json:"user_ids"`
}

// Encode 换算出 visibility_rules 的 subject 和 scope 两列；部门隔离没有 scope。
func (r Rule) Encode() (subject, scope json.RawMessage) {
	if r.Kind == RuleDeptIsolation {
		subject, _ = json.Marshal(r.DeptIDs)
		return subject, nil
	}
	subject, _ = json.Marshal(r.HiddenUserIDs)
	scope, _ = json.Marshal(ruleScope{DeptIDs: append([]int64{}, r.VisibleDeptIDs...), UserIDs: append([]int64{}, r.VisibleUserIDs...)})
	return subject, scope
}

func loadRules(ctx context.Context, q *db.Queries) ([]Rule, error) {
	rows, err := q.ListVisibilityRules(ctx)
	if err != nil {
		return nil, fmt.Errorf("读可见性规则：%w", err)
	}
	out := make([]Rule, 0, len(rows))
	for _, r := range rows {
		rule := Rule{ID: r.ID, Kind: r.Kind, Enabled: r.Enabled, UpdatedAt: r.UpdatedAt}
		var subject []int64
		if err := json.Unmarshal(r.Subject, &subject); err != nil {
			return nil, fmt.Errorf("可见性规则 %d 的 subject 格式不对：%w", r.ID, err)
		}
		switch r.Kind {
		case RuleDeptIsolation:
			if len(subject) != 2 {
				return nil, fmt.Errorf("可见性规则 %d 是部门隔离，subject 应正好两个部门", r.ID)
			}
			rule.DeptIDs = subject
		case RuleUserHidden:
			var sc ruleScope
			if len(r.Scope) > 0 && string(r.Scope) != "null" {
				if err := json.Unmarshal(r.Scope, &sc); err != nil {
					return nil, fmt.Errorf("可见性规则 %d 的 scope 格式不对：%w", r.ID, err)
				}
			}
			rule.HiddenUserIDs, rule.VisibleDeptIDs, rule.VisibleUserIDs = subject, sc.DeptIDs, sc.UserIDs
		default:
			// 不认识的规则不能忽略（会漏挡），宁可报错。
			return nil, fmt.Errorf("可见性规则 %d 的种类 %q 不认识", r.ID, r.Kind)
		}
		out = append(out, rule)
	}
	return out, nil
}

// UpdateProfile 实现 Store。
func (s *MySQLStore) UpdateProfile(ctx context.Context, userID int64, signature, extension *string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)

	if err := q.LockOrgState(ctx); err != nil { // 先锁序号再锁人员行，与管理后台的写事务顺序一致
		return fmt.Errorf("锁组织变更序号：%w", err)
	}
	cur, err := q.LockUserProfile(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if signature != nil {
		cur.Signature = *signature
	}
	if extension != nil {
		cur.Extension = *extension
	}
	seq, err := q.NextOrgSeq(ctx)
	if err != nil {
		return fmt.Errorf("取组织变更序号：%w", err)
	}
	if err := q.UpdateUserProfile(ctx, db.UpdateUserProfileParams{
		Signature: cur.Signature, Extension: cur.Extension, OrgSeq: seq, UpdatedAt: now, ID: userID,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// SetAvatar 实现 Store。
func (s *MySQLStore) SetAvatar(ctx context.Context, userID, fileID int64, now time.Time) (ver, old int64, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)

	if err := q.LockOrgState(ctx); err != nil {
		return 0, 0, fmt.Errorf("锁组织变更序号：%w", err)
	}
	cur, err := q.LockUserAvatar(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrNotFound
	} else if err != nil {
		return 0, 0, err
	}
	if fileID == 0 && !cur.AvatarFileID.Valid {
		return 0, 0, nil
	}
	next := cur.AvatarVer
	if fileID != 0 {
		next, ver = cur.AvatarVer+1, cur.AvatarVer+1
	}
	seq, err := q.NextOrgSeq(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("取组织变更序号：%w", err)
	}
	if err := q.UpdateUserAvatar(ctx, db.UpdateUserAvatarParams{AvatarFileID: sql.NullInt64{Int64: fileID, Valid: fileID != 0},
		AvatarVer: next, OrgSeq: seq, UpdatedAt: now, ID: userID}); err != nil {
		return 0, 0, err
	}
	return ver, cur.AvatarFileID.Int64, tx.Commit()
}
