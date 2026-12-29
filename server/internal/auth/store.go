package auth

import (
	"context"
	"errors"
	"time"
)

// Store 是 auth 用到的数据访问，生产用 MySQLStore（sqlc 生成的查询），单元测试用内存实现。
// 时间都是 UTC、精确到毫秒（DATETIME(3)）。
type Store interface {
	// InTx 在一个事务里执行 fn；fn 返回错误时回滚，否则提交。fn 里只能用传入的 Store。
	InTx(ctx context.Context, fn func(Store) error) error

	UserByUsername(ctx context.Context, username string) (User, error)
	UserByID(ctx context.Context, id int64) (User, error)
	// LockUser 在事务里读出并锁住账号行，同一账号的登录、改密和失败计数因此串行。
	LockUser(ctx context.Context, id int64) (User, error)
	// SetUserFailures 记下连续输错的次数、锁定到期时间（没锁定为零值）和这次的来源 IP。
	SetUserFailures(ctx context.Context, id int64, count int, lockedUntil time.Time, ip string, at time.Time) error
	// SetUserLoggedIn 清零失败计数并记下登录时间。
	SetUserLoggedIn(ctx context.Context, id int64, at time.Time) error
	// SetUserPassword 换密码哈希、设置是否须改密，并清零失败计数。
	SetUserPassword(ctx context.Context, id int64, hash string, mustChange bool, at time.Time) error
	UserRoles(ctx context.Context, userID int64) ([]Role, error)

	Device(ctx context.Context, id string) (Device, error)
	CreateDevice(ctx context.Context, d Device, at time.Time) error
	SetDeviceLogin(ctx context.Context, id, name, ip string, at time.Time) error
	// SetDeviceConnected 记下终端建连时上报的客户端版本、来源 IP 和名称（为空时不改），最近在线时间设为 at。
	SetDeviceConnected(ctx context.Context, id, clientVersion, ip, name string, at time.Time) error
	// SetDeviceSeen 把终端的最近在线时间设为 at。
	SetDeviceSeen(ctx context.Context, id string, at time.Time) error
	// SetWipeDelivered 记下远程擦除的指令已送达；没有下达过或已经送达的不变。
	SetWipeDelivered(ctx context.Context, id string, at time.Time) error

	CreateSession(ctx context.Context, s NewSession) error
	// LockSession 在事务里读出并锁住会话行，同一会话的刷新因此串行。
	LockSession(ctx context.Context, id []byte) (Session, error)
	RotateSession(ctx context.Context, id, refreshHash []byte, expiresAt time.Time, accessHash []byte, accessExpiresAt, at time.Time) error
	// RevokeSession 吊销会话；已吊销的不变。
	RevokeSession(ctx context.Context, id []byte, at time.Time, reason string) error
	SessionByAccess(ctx context.Context, accessHash []byte) (AccessSession, error)
	// ActiveSessions 返回账号登录状态有效（未吊销、刷新令牌未过期）的会话，按登录时间从早到晚。
	ActiveSessions(ctx context.Context, userID int64, now time.Time) ([]ActiveSession, error)

	RegistrationByUsername(ctx context.Context, username string) (Registration, error)
	// CreateRegistration 新建申请；工号已有申请时返回 ErrDuplicate。
	CreateRegistration(ctx context.Context, r Registration) error
	// LockRegistration 在事务里锁住申请，返回它现在的状态：审核和申请人的修改不会同时进行。
	LockRegistration(ctx context.Context, id int64) (status string, err error)
	// UpdateRegistration 按 r.ID 整体改写申请；改后的工号已有申请时返回 ErrDuplicate。
	UpdateRegistration(ctx context.Context, r Registration) error
}

var (
	// ErrNotFound 是查询的记录不存在。
	ErrNotFound = errors.New("记录不存在")
	// ErrDuplicate 是唯一键冲突。
	ErrDuplicate = errors.New("记录已存在")
)

// 账号状态（users.status）。
const (
	userActive   = "active"
	userDisabled = "disabled"
)

// User 是账号里登录要用的字段。
type User struct {
	ID                 int64
	Username           string
	DisplayName        string
	PasswordHash       string
	Status             string
	FailedCount        int
	LockedUntil        time.Time // 零值表示没锁定过
	MustChangePassword bool
}

// Role 是一个管理角色；sysadmin 的 DeptID 为 0。
type Role struct {
	Role   string
	DeptID int64
}

// Device 是一个终端。
type Device struct {
	ID            string
	UserID        int64
	Platform      string
	Name          string
	ClientVersion string
	IP            string
	WipePending   bool
	LastSeenAt    *time.Time
}

// NewSession 是登录时新建的会话。
type NewSession struct {
	ID              []byte
	DeviceID        string
	UserID          int64
	RefreshHash     []byte
	ExpiresAt       time.Time
	AccessHash      []byte
	AccessExpiresAt time.Time
	CreatedAt       time.Time
}

// Session 是刷新时读出的会话。
type Session struct {
	ID          []byte
	DeviceID    string
	UserID      int64
	RefreshHash []byte
	ExpiresAt   time.Time
	Revoked     bool
}

// AccessSession 是按访问令牌找到的会话，带账号和终端的状态。
type AccessSession struct {
	SessionID          []byte
	DeviceID           string
	UserID             int64
	AccessExpiresAt    time.Time
	ExpiresAt          time.Time
	Revoked            bool
	UserStatus         string
	MustChangePassword bool
	Platform           string
	WipePending        bool
}

// ActiveSession 是终端列表里的一项：会话和它的终端。
type ActiveSession struct {
	SessionID     []byte
	DeviceID      string
	LoggedInAt    time.Time
	Platform      string
	Name          string
	IP            string
	ClientVersion string
	LastSeenAt    *time.Time
}

// Registration 是一份自助注册申请。
type Registration struct {
	ID           int64
	Username     string
	Name         string
	Phone        string
	DeptID       int64
	Title        string
	Note         string
	PasswordHash string
	Status       string
	Platform     string
	IP           string
	SubmittedAt  time.Time
	ReviewerID   int64 // 0 表示未审核
	ReviewerRole string
	ReviewedAt   *time.Time
	RejectReason string
}
