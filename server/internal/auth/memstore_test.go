package auth

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"
)

// memStore 是单元测试用的内存 Store：语义与 MySQLStore 相同（工号查询不区分大小写），事务出错时回滚。
type memStore struct {
	txMu sync.Mutex // 串行化事务，相当于 FOR UPDATE
	mu   sync.Mutex
	st   memState
}

type memState struct {
	users    map[int64]User
	roles    map[int64][]Role
	devices  map[string]Device
	wiped    map[string]time.Time  // 远程擦除的送达时间
	sessions map[string]memSession // key: string(id)
	regs     map[int64]Registration
	nextUser int64
	nextReg  int64
}

type memSession struct {
	NewSession
	revokedAt time.Time
	reason    string
}

func newMemStore() *memStore {
	return &memStore{st: memState{users: map[int64]User{}, roles: map[int64][]Role{}, devices: map[string]Device{}, wiped: map[string]time.Time{},
		sessions: map[string]memSession{}, regs: map[int64]Registration{}, nextUser: 100, nextReg: 1}}
}

func (s memState) clone() memState {
	c := s
	c.users = map[int64]User{}
	for k, v := range s.users {
		c.users[k] = v
	}
	c.roles = map[int64][]Role{}
	for k, v := range s.roles {
		c.roles[k] = append([]Role{}, v...)
	}
	c.devices = map[string]Device{}
	for k, v := range s.devices {
		c.devices[k] = v
	}
	c.wiped = maps.Clone(s.wiped)
	c.sessions = map[string]memSession{}
	for k, v := range s.sessions {
		c.sessions[k] = v
	}
	c.regs = map[int64]Registration{}
	for k, v := range s.regs {
		c.regs[k] = v
	}
	return c
}

func (m *memStore) InTx(_ context.Context, fn func(Store) error) error {
	m.txMu.Lock()
	defer m.txMu.Unlock()
	m.mu.Lock()
	saved := m.st.clone()
	m.mu.Unlock()
	err := fn(m)
	if err != nil {
		m.mu.Lock()
		m.st = saved
		m.mu.Unlock()
	}
	return err
}

func (m *memStore) UserByUsername(_ context.Context, username string) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.st.users {
		if strings.EqualFold(u.Username, username) {
			return u, nil
		}
	}
	return User{}, ErrNotFound
}

func (m *memStore) UserByID(_ context.Context, id int64) (User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.st.users[id]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (m *memStore) LockUser(ctx context.Context, id int64) (User, error) { return m.UserByID(ctx, id) }

func (m *memStore) updateUser(id int64, fn func(*User)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.st.users[id]
	if !ok {
		return nil
	}
	fn(&u)
	m.st.users[id] = u
	return nil
}

func (m *memStore) SetUserFailures(_ context.Context, id int64, count int, lockedUntil time.Time, _ string, _ time.Time) error {
	return m.updateUser(id, func(u *User) { u.FailedCount, u.LockedUntil = count, lockedUntil })
}

func (m *memStore) SetUserLoggedIn(_ context.Context, id int64, _ time.Time) error {
	return m.updateUser(id, func(u *User) { u.FailedCount, u.LockedUntil = 0, time.Time{} })
}

func (m *memStore) SetUserPassword(_ context.Context, id int64, hash string, mustChange bool, _ time.Time) error {
	return m.updateUser(id, func(u *User) {
		u.PasswordHash, u.MustChangePassword, u.FailedCount, u.LockedUntil = hash, mustChange, 0, time.Time{}
	})
}

func (m *memStore) UserRoles(_ context.Context, userID int64) ([]Role, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]Role{}, m.st.roles[userID]...)
	sort.Slice(out, func(i, j int) bool { // 与 ListUserRoles 的 ORDER BY role, dept_id 一致
		if out[i].Role != out[j].Role {
			return out[i].Role < out[j].Role
		}
		return out[i].DeptID < out[j].DeptID
	})
	return out, nil
}

func (m *memStore) Device(_ context.Context, id string) (Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.st.devices[id]
	if !ok {
		return Device{}, ErrNotFound
	}
	return d, nil
}

func (m *memStore) CreateDevice(_ context.Context, d Device, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.st.devices[d.ID]; ok {
		return ErrDuplicate
	}
	m.st.devices[d.ID] = d
	return nil
}

func (m *memStore) SetDeviceLogin(_ context.Context, id, name, ip string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.st.devices[id]
	d.Name, d.IP = name, ip
	m.st.devices[id] = d
	return nil
}

func (m *memStore) SetDeviceConnected(_ context.Context, id, clientVersion, ip, name string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.st.devices[id]
	if !ok {
		return nil
	}
	d.ClientVersion, d.IP, d.Name, d.LastSeenAt = clientVersion, ip, cmp.Or(name, d.Name), &at
	m.st.devices[id] = d
	return nil
}

func (m *memStore) SetWipeDelivered(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.st.wiped[id]; !ok && m.st.devices[id].WipePending {
		m.st.wiped[id] = at
	}
	return nil
}

func (m *memStore) SetDeviceSeen(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.st.devices[id]
	if !ok {
		return nil
	}
	d.LastSeenAt = &at
	m.st.devices[id] = d
	return nil
}

func (m *memStore) CreateSession(_ context.Context, s NewSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.st.sessions {
		if bytes.Equal(o.AccessHash, s.AccessHash) {
			return ErrDuplicate
		}
	}
	m.st.sessions[string(s.ID)] = memSession{NewSession: s}
	return nil
}

func (m *memStore) LockSession(_ context.Context, id []byte) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.st.sessions[string(id)]
	if !ok {
		return Session{}, ErrNotFound
	}
	return Session{ID: s.ID, DeviceID: s.DeviceID, UserID: s.UserID, RefreshHash: s.RefreshHash, ExpiresAt: s.ExpiresAt,
		Revoked: !s.revokedAt.IsZero()}, nil
}

func (m *memStore) RotateSession(_ context.Context, id, refreshHash []byte, expiresAt time.Time, accessHash []byte, accessExpiresAt, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.st.sessions[string(id)]
	s.RefreshHash, s.ExpiresAt, s.AccessHash, s.AccessExpiresAt = refreshHash, expiresAt, accessHash, accessExpiresAt
	m.st.sessions[string(id)] = s
	return nil
}

func (m *memStore) RevokeSession(_ context.Context, id []byte, at time.Time, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.st.sessions[string(id)]
	if !ok || !s.revokedAt.IsZero() {
		return nil
	}
	s.revokedAt, s.reason = at, reason
	m.st.sessions[string(id)] = s
	return nil
}

func (m *memStore) SessionByAccess(_ context.Context, hash []byte) (AccessSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.st.sessions {
		if !bytes.Equal(s.AccessHash, hash) {
			continue
		}
		u, d := m.st.users[s.UserID], m.st.devices[s.DeviceID]
		return AccessSession{SessionID: s.ID, DeviceID: s.DeviceID, UserID: s.UserID, AccessExpiresAt: s.AccessExpiresAt,
			ExpiresAt: s.ExpiresAt, Revoked: !s.revokedAt.IsZero(), UserStatus: u.Status,
			MustChangePassword: u.MustChangePassword, Platform: d.Platform, WipePending: d.WipePending}, nil
	}
	return AccessSession{}, ErrNotFound
}

func (m *memStore) ActiveSessions(_ context.Context, userID int64, now time.Time) ([]ActiveSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ActiveSession
	for _, s := range m.st.sessions {
		if s.UserID != userID || !s.revokedAt.IsZero() || !now.Before(s.ExpiresAt) {
			continue
		}
		d := m.st.devices[s.DeviceID]
		out = append(out, ActiveSession{SessionID: s.ID, DeviceID: s.DeviceID, LoggedInAt: s.CreatedAt, Platform: d.Platform,
			Name: d.Name, IP: d.IP, ClientVersion: d.ClientVersion, LastSeenAt: d.LastSeenAt})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LoggedInAt.Equal(out[j].LoggedInAt) {
			return out[i].LoggedInAt.Before(out[j].LoggedInAt)
		}
		return bytes.Compare(out[i].SessionID, out[j].SessionID) < 0
	})
	return out, nil
}

func (m *memStore) RegistrationByUsername(_ context.Context, username string) (Registration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.st.regs {
		if strings.EqualFold(r.Username, username) {
			return r, nil
		}
	}
	return Registration{}, ErrNotFound
}

func (m *memStore) regTaken(username string, selfID int64) bool {
	for _, r := range m.st.regs {
		if r.ID != selfID && strings.EqualFold(r.Username, username) {
			return true
		}
	}
	return false
}

func (m *memStore) CreateRegistration(_ context.Context, r Registration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.regTaken(r.Username, 0) {
		return ErrDuplicate
	}
	r.ID = m.st.nextReg
	m.st.nextReg++
	m.st.regs[r.ID] = r
	return nil
}

func (m *memStore) LockRegistration(_ context.Context, id int64) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.st.regs[id]
	if !ok {
		return "", ErrNotFound
	}
	return r.Status, nil
}

func (m *memStore) UpdateRegistration(_ context.Context, r Registration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.regTaken(r.Username, r.ID) {
		return ErrDuplicate
	}
	m.st.regs[r.ID] = r
	return nil
}
