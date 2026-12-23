// Package org 是通讯录、部门、人员资料和通讯录可见性（docs/api/http/org.md）。
//
// 组织数据（部门、人员、所属关系、可见性规则）整份读进内存，可见性在内存里算：500 人、60 个部门约几百 KB，
// 每次请求先读组织变更序号，序号没变就用缓存，变了才重新读。
package org

import (
	"context"
	"errors"
	"time"
)

// 写组织数据时取变更序号的规则（写入方必须遵守，通讯录增量同步才对；docs/api/http/org.md「增量的实现」）：
//   - 改人员的姓名、资料、状态：取 NextSeq，记在人员行上；
//   - 改所属关系（加入、移出、职务、排序、主部门）：人员行、所属关系行，以及改前改后涉及的部门和它们的各级上级都记新号
//     （部门对谁可见取决于其下有没有看得到的人）；
//   - 改部门名称、排序、部门领导：部门行记新号；
//   - 改可见性规则、移动或删除部门：取 NextSeqFull（客户端随后全量同步）；
//   - 字段可见范围存在系统设置里，它的变化由同步版本里的设置摘要发现，不用取号。
//
// 事务里先锁变更序号（LockOrgState 或 LockSnapshot），再锁人员、部门的行：各处顺序一致才不会死锁。

// State 是组织变更序号（org_state）。
type State struct {
	// Seq 是最近一次变更取到的号；还没有变更时为 0。
	Seq int64
	// FullSeq 是最近一次要求全量同步的变更取到的号。
	FullSeq int64
}

// Dept 是一个部门。
type Dept struct {
	ID        int64
	ParentID  int64 // 根部门为 0
	Name      string
	Sort      int
	LeaderIDs []int64
	Seq       int64
	Deleted   bool
}

// Membership 是人员在一个部门里的职务和排序。
type Membership struct {
	DeptID  int64
	Title   string
	Primary bool
	Sort    int
}

// User 是通讯录要用的人员字段。
type User struct {
	ID          int64
	Username    string
	DisplayName string
	Disabled    bool // 账号已停用（离职）
	Builtin     bool // 系统内置管理员
	Phone       string
	Extension   string
	Office      string
	Signature   string
	AvatarVer   int64 // 头像版本；没有头像为 0
	AvatarFile  int64 // 头像的文件记录；没有为 0
	Seq         int64
	Depts       []Membership // 主部门在前，其余按部门 ID
}

// 可见性规则的种类（visibility_rules.kind）。
const (
	RuleDeptIsolation = "dept_isolation" // 两个部门（各含下级）互相隔离
	RuleUserHidden    = "user_hidden"    // 指定的人只对指定范围可见
)

// Rule 是一条可见性规则。
type Rule struct {
	ID      int64
	Kind    string
	Enabled bool
	// DeptIDs 是 dept_isolation 互相隔离的两个部门。
	DeptIDs []int64
	// HiddenUserIDs 是 user_hidden 被隐藏的人。
	HiddenUserIDs []int64
	// VisibleDeptIDs、VisibleUserIDs 是 user_hidden 能看到他们的范围：部门含下级部门。
	VisibleDeptIDs []int64
	VisibleUserIDs []int64
	UpdatedAt      time.Time
}

// Data 是某个变更序号时的全部组织数据。
type Data struct {
	State State
	Depts []Dept // 含已删除的部门，按 ID
	Users []User // 按 ID
	Rules []Rule // 按 ID
}

// Store 是 org 用到的数据访问，生产用 MySQLStore，单元测试用内存实现。
type Store interface {
	// State 返回当前的组织变更序号。
	State(ctx context.Context) (State, error)
	// Load 读出全部组织数据；State 与数据是同一时刻的。
	Load(ctx context.Context) (*Data, error)
	// UpdateProfile 改本人的个性签名、分机（nil 表示不改），并给人员行记新的变更序号。
	UpdateProfile(ctx context.Context, userID int64, signature, extension *string, now time.Time) error
	// SetAvatar 把本人的头像换成文件 fileID（0 表示删除），并给人员行记新的变更序号；返回新的头像版本（删除时为 0）
	// 和换下来的头像文件（原来没有为 0）。删除时本来就没有头像的什么都不改。版本只增不减，删除后再上传接着往上加。
	SetAvatar(ctx context.Context, userID, fileID int64, now time.Time) (ver, old int64, err error)
}

// ErrNotFound 是记录不存在。
var ErrNotFound = errors.New("记录不存在")
