package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

// MySQLStore 是 Store 的 MySQL 实现，查询由 sqlc 根据 server/queries/auth.sql 生成。
type MySQLStore struct {
	db *sql.DB // 不在事务里时非空
	q  *db.Queries

	certs Certs
	// 本事务里吊销过设备证书，和吊销时间
	certsRevoked   bool
	certsRevokedAt time.Time

	sso   SSO
	after []func() // 本事务提交后要做的
}

// Certs 是设备证书模块（*ca.Service）：终端下线时，在同一个事务里吊销它的设备证书（docs/api/offline.md「吊销」）。
type Certs interface {
	// RevokeCerts 吊销会话所属终端的证书，reason 是 protocol.CARevoke*；返回有没有吊销。
	RevokeCerts(ctx context.Context, q *db.Queries, sessionID []byte, at time.Time, reason string) (bool, error)
	// RevokeUserCerts 吊销账号全部终端的证书，含现在没有登录的；deviceID 不为空时只吊销这一个终端的。返回有没有吊销。
	RevokeUserCerts(ctx context.Context, q *db.Queries, userID int64, deviceID string, at time.Time, reason string) (bool, error)
	// BumpCRL 更新吊销列表的版本号。
	BumpCRL(ctx context.Context, q *db.Queries, at time.Time) error
	// CertsRevoked 通知吊销已提交。
	CertsRevoked()
}

// SetCerts 接上设备证书模块；不接时下线不吊销证书。
func (s *MySQLStore) SetCerts(c Certs) { s.certs = c }

// certRevokeReason 是会话因 reason 吊销时，设备证书的吊销原因；ok 为 false 时不吊销证书。
func certRevokeReason(reason string) (r string, ok bool) {
	switch reason {
	case revokeRelogin: // 同一台机器重新登录，证书还能用
		return "", false
	case revokeLogout:
		return protocol.CARevokeLoggedOut, true
	case protocol.WSKickAccountDisabled, revokeUserDisabled:
		return protocol.CARevokeAccountDisabled, true
	case protocol.WSKickDeviceRemoved:
		return protocol.CARevokeDeviceRemoved, true
	case protocol.CARevokeDeviceWiped:
		return protocol.CARevokeDeviceWiped, true
	}
	return protocol.CARevokeKicked, true
}

// NewMySQLStore 返回用连接池 conn 的 MySQLStore。
func NewMySQLStore(conn *sql.DB) *MySQLStore {
	return &MySQLStore{db: conn, q: db.New(conn)}
}

// InTx 实现 Store。
func (s *MySQLStore) InTx(ctx context.Context, fn func(Store) error) error {
	if s.db == nil {
		return fn(s) // 已在事务里
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务：%w", err)
	}
	st := &MySQLStore{q: s.q.WithTx(tx), certs: s.certs, sso: s.sso}
	err = fn(st)
	if err == nil && st.certsRevoked {
		err = st.certs.BumpCRL(ctx, st.q, st.certsRevokedAt)
	}
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务：%w", err)
	}
	if st.certsRevoked {
		s.certs.CertsRevoked()
	}
	for _, f := range st.after {
		f()
	}
	return nil
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func nullTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: !t.IsZero()}
}

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func userFrom(id int64, username, name, hash, status string, failed int32, locked sql.NullTime, mustChange bool) User {
	u := User{ID: id, Username: username, DisplayName: name, PasswordHash: hash, Status: status,
		FailedCount: int(failed), MustChangePassword: mustChange}
	if locked.Valid {
		u.LockedUntil = locked.Time.UTC()
	}
	return u
}

// UserByUsername 实现 Store。
func (s *MySQLStore) UserByUsername(ctx context.Context, username string) (User, error) {
	r, err := s.q.GetUserByUsername(ctx, username)
	if err != nil {
		return User{}, notFound(err)
	}
	return userFrom(r.ID, r.Username, r.DisplayName, r.PasswordHash, r.Status, r.FailedCount, r.LockedUntil, r.MustChangePassword), nil
}

// UserByID 实现 Store。
func (s *MySQLStore) UserByID(ctx context.Context, id int64) (User, error) {
	r, err := s.q.GetUserByID(ctx, id)
	if err != nil {
		return User{}, notFound(err)
	}
	return userFrom(r.ID, r.Username, r.DisplayName, r.PasswordHash, r.Status, r.FailedCount, r.LockedUntil, r.MustChangePassword), nil
}

// LockUser 实现 Store。
func (s *MySQLStore) LockUser(ctx context.Context, id int64) (User, error) {
	r, err := s.q.LockUser(ctx, id)
	if err != nil {
		return User{}, notFound(err)
	}
	return userFrom(r.ID, r.Username, r.DisplayName, r.PasswordHash, r.Status, r.FailedCount, r.LockedUntil, r.MustChangePassword), nil
}

// SetUserFailures 实现 Store。
func (s *MySQLStore) SetUserFailures(ctx context.Context, id int64, count int, lockedUntil time.Time, ip string, at time.Time) error {
	lockedAt := at
	if lockedUntil.IsZero() {
		lockedAt = time.Time{}
	}
	return s.q.SetUserFailures(ctx, db.SetUserFailuresParams{
		FailedCount: int32(min(count, 1<<20)), //nolint:gosec // 已限制范围
		LockedUntil: nullTime(lockedUntil), LockedAt: nullTime(lockedAt), FailedIp: ip, UpdatedAt: at, ID: id,
	})
}

// SetUserLoggedIn 实现 Store。
func (s *MySQLStore) SetUserLoggedIn(ctx context.Context, id int64, at time.Time) error {
	return s.q.SetUserLoggedIn(ctx, db.SetUserLoggedInParams{LastLoginAt: nullTime(at), UpdatedAt: at, ID: id})
}

// SetUserPassword 实现 Store。
func (s *MySQLStore) SetUserPassword(ctx context.Context, id int64, hash string, mustChange bool, at time.Time) error {
	return s.q.SetUserPassword(ctx, db.SetUserPasswordParams{PasswordHash: hash, MustChangePassword: mustChange, UpdatedAt: at, ID: id})
}

// UserRoles 实现 Store。
func (s *MySQLStore) UserRoles(ctx context.Context, userID int64) ([]Role, error) {
	rows, err := s.q.ListUserRoles(ctx, userID)
	if err != nil {
		return nil, err
	}
	roles := make([]Role, 0, len(rows))
	for _, r := range rows {
		roles = append(roles, Role{Role: r.Role, DeptID: r.DeptID})
	}
	return roles, nil
}

// Device 实现 Store。
func (s *MySQLStore) Device(ctx context.Context, id string) (Device, error) {
	r, err := s.q.GetDevice(ctx, id)
	if err != nil {
		return Device{}, notFound(err)
	}
	return Device{ID: r.ID, UserID: r.UserID, Platform: r.Platform, Name: r.Name, ClientVersion: r.ClientVersion,
		IP: r.Ip, WipePending: r.WipePending, LastSeenAt: timePtr(r.LastSeenAt)}, nil
}

// CreateDevice 实现 Store。
func (s *MySQLStore) CreateDevice(ctx context.Context, d Device, at time.Time) error {
	return s.q.CreateDevice(ctx, db.CreateDeviceParams{ID: d.ID, UserID: d.UserID, Platform: d.Platform, Name: d.Name,
		Ip: d.IP, CreatedAt: at, UpdatedAt: at})
}

// SetDeviceLogin 实现 Store。
func (s *MySQLStore) SetDeviceLogin(ctx context.Context, id, name, ip string, at time.Time) error {
	return s.q.SetDeviceLogin(ctx, db.SetDeviceLoginParams{Name: name, Ip: ip, UpdatedAt: at, ID: id})
}

// SetDeviceConnected 实现 Store。
func (s *MySQLStore) SetDeviceConnected(ctx context.Context, id, clientVersion, ip, name string, at time.Time) error {
	return s.q.SetDeviceConnected(ctx, db.SetDeviceConnectedParams{ClientVersion: clientVersion, Ip: ip, Name: sql.NullString{String: name, Valid: name != ""},
		LastSeenAt: sql.NullTime{Time: at, Valid: true}, UpdatedAt: at, ID: id})
}

// SetDeviceSeen 实现 Store。
func (s *MySQLStore) SetDeviceSeen(ctx context.Context, id string, at time.Time) error {
	return s.q.SetDeviceSeen(ctx, db.SetDeviceSeenParams{LastSeenAt: sql.NullTime{Time: at, Valid: true}, UpdatedAt: at, ID: id})
}

// SetWipeDelivered 实现 Store。
func (s *MySQLStore) SetWipeDelivered(ctx context.Context, id string, at time.Time) error {
	return s.q.SetWipeDelivered(ctx, db.SetWipeDeliveredParams{WipeDeliveredAt: sql.NullTime{Time: at, Valid: true}, UpdatedAt: at, ID: id})
}

// CreateSession 实现 Store。
func (s *MySQLStore) CreateSession(ctx context.Context, n NewSession) error {
	return s.q.CreateSession(ctx, db.CreateSessionParams{ID: n.ID, DeviceID: n.DeviceID, UserID: n.UserID,
		RefreshHash: n.RefreshHash, ExpiresAt: n.ExpiresAt, AccessHash: n.AccessHash,
		AccessExpiresAt: n.AccessExpiresAt, CreatedAt: n.CreatedAt})
}

// LockSession 实现 Store。
func (s *MySQLStore) LockSession(ctx context.Context, id []byte) (Session, error) {
	r, err := s.q.LockSession(ctx, id)
	if err != nil {
		return Session{}, notFound(err)
	}
	return Session{ID: r.ID, DeviceID: r.DeviceID, UserID: r.UserID, RefreshHash: r.RefreshHash,
		ExpiresAt: r.ExpiresAt.UTC(), Revoked: r.RevokedAt.Valid}, nil
}

// RotateSession 实现 Store。
func (s *MySQLStore) RotateSession(ctx context.Context, id, refreshHash []byte, expiresAt time.Time, accessHash []byte, accessExpiresAt, at time.Time) error {
	return s.q.RotateSession(ctx, db.RotateSessionParams{RefreshHash: refreshHash, ExpiresAt: expiresAt,
		AccessHash: accessHash, AccessExpiresAt: accessExpiresAt, RefreshedAt: nullTime(at), ID: id})
}

// RevokeSession 实现 Store。
func (s *MySQLStore) RevokeSession(ctx context.Context, id []byte, at time.Time, reason string) error {
	if s.db != nil && s.certs != nil { // 会话和证书要一起吊销
		return s.InTx(ctx, func(tx Store) error { return tx.RevokeSession(ctx, id, at, reason) })
	}
	if err := s.q.RevokeSession(ctx, db.RevokeSessionParams{RevokedAt: nullTime(at),
		RevokeReason: sql.NullString{String: reason, Valid: reason != ""}, ID: id}); err != nil {
		return err
	}
	if r, ok := certRevokeReason(reason); ok && s.certs != nil {
		revoked, err := s.certs.RevokeCerts(ctx, s.q, id, at, r)
		if err != nil {
			return fmt.Errorf("吊销设备证书：%w", err)
		}
		if revoked {
			s.certsRevoked, s.certsRevokedAt = true, at
		}
	}
	return nil
}

// SessionByAccess 实现 Store。
func (s *MySQLStore) SessionByAccess(ctx context.Context, hash []byte) (AccessSession, error) {
	r, err := s.q.GetSessionByAccess(ctx, hash)
	if err != nil {
		return AccessSession{}, notFound(err)
	}
	return AccessSession{SessionID: r.ID, DeviceID: r.DeviceID, UserID: r.UserID,
		AccessExpiresAt: r.AccessExpiresAt.UTC(), ExpiresAt: r.ExpiresAt.UTC(), Revoked: r.RevokedAt.Valid,
		UserStatus: r.UserStatus, MustChangePassword: r.MustChangePassword, Platform: r.Platform,
		WipePending: r.WipePending}, nil
}

// ActiveSessions 实现 Store。
func (s *MySQLStore) ActiveSessions(ctx context.Context, userID int64, now time.Time) ([]ActiveSession, error) {
	rows, err := s.q.ListActiveSessions(ctx, db.ListActiveSessionsParams{UserID: userID, ExpiresAt: now})
	if err != nil {
		return nil, err
	}
	out := make([]ActiveSession, 0, len(rows))
	for _, r := range rows {
		out = append(out, ActiveSession{SessionID: r.ID, DeviceID: r.DeviceID, LoggedInAt: r.CreatedAt.UTC(),
			Platform: r.Platform, Name: r.Name, IP: r.Ip, ClientVersion: r.ClientVersion, LastSeenAt: timePtr(r.LastSeenAt)})
	}
	return out, nil
}

// RegistrationByUsername 实现 Store。
func (s *MySQLStore) RegistrationByUsername(ctx context.Context, username string) (Registration, error) {
	r, err := s.q.GetRegistrationByUsername(ctx, username)
	if err != nil {
		return Registration{}, notFound(err)
	}
	return Registration{ID: r.ID, Username: r.Username, Name: r.DisplayName, Phone: r.Phone, DeptID: r.DeptID,
		Title: r.Title, Note: r.Note, PasswordHash: r.PasswordHash, Status: r.Status, Platform: r.Platform,
		SubmittedAt: r.SubmittedAt.UTC(), ReviewerID: r.ReviewerID.Int64, ReviewerRole: r.ReviewerRole.String,
		ReviewedAt: timePtr(r.ReviewedAt), RejectReason: r.RejectReason.String}, nil
}

// CreateRegistration 实现 Store。
func (s *MySQLStore) CreateRegistration(ctx context.Context, r Registration) error {
	err := s.q.CreateRegistration(ctx, db.CreateRegistrationParams{Username: r.Username, DisplayName: r.Name,
		Phone: r.Phone, DeptID: r.DeptID, Title: r.Title, Note: r.Note, PasswordHash: r.PasswordHash,
		Status: r.Status, Platform: r.Platform, Ip: r.IP, SubmittedAt: r.SubmittedAt})
	if mysql.IsDuplicateKey(err) {
		return ErrDuplicate
	}
	return err
}

// LockRegistration 实现 Store。
func (s *MySQLStore) LockRegistration(ctx context.Context, id int64) (string, error) {
	status, err := s.q.LockRegistration(ctx, id)
	return status, notFound(err)
}

// UpdateRegistration 实现 Store。
func (s *MySQLStore) UpdateRegistration(ctx context.Context, r Registration) error {
	p := db.UpdateRegistrationParams{Username: r.Username, DisplayName: r.Name, Phone: r.Phone, DeptID: r.DeptID,
		Title: r.Title, Note: r.Note, PasswordHash: r.PasswordHash, Status: r.Status, Platform: r.Platform,
		Ip: r.IP, SubmittedAt: r.SubmittedAt, ID: r.ID,
		ReviewerID:   sql.NullInt64{Int64: r.ReviewerID, Valid: r.ReviewerID != 0},
		ReviewerRole: sql.NullString{String: r.ReviewerRole, Valid: r.ReviewerRole != ""},
		RejectReason: sql.NullString{String: r.RejectReason, Valid: r.RejectReason != ""},
	}
	if r.ReviewedAt != nil {
		p.ReviewedAt = sql.NullTime{Time: *r.ReviewedAt, Valid: true}
	}
	err := s.q.UpdateRegistration(ctx, p)
	if mysql.IsDuplicateKey(err) {
		return ErrDuplicate
	}
	return err
}
