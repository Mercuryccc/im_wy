// Package settings 是系统参数（docs/api/http/admin.md「登录限制与密码策略」「消息与文件设置」「通讯录可见性」，apps.md 的群机器人全局设置）：
// 存在 MySQL 的 settings 表，每组一行 JSON。
//
// 每次使用都按主键读库，不在进程里缓存：im-server 和 im-worker 都从库里读，改了立即对两边生效。
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 各组设置在 settings 表里的名字。
const (
	groupLogin    = "login"
	groupMessages = "messages"
	groupFields   = "fields"
	groupRobots   = "robots"
	groupSSO      = "sso"
	groupAI       = "ai"
	groupAIPublic = "ai_public"
	groupAIWords  = "ai_words"
)

// Messages 提供消息与文件设置，由 *Service 实现；im、file、space 用它。
type Messages interface {
	MessageSettings(ctx context.Context) (protocol.AdminMessageSettings, error)
}

// Static 总是返回同一份消息与文件设置；没接数据库时（测试）用默认值。
type Static protocol.AdminMessageSettings

// MessageSettings 实现 Messages。
func (s Static) MessageSettings(context.Context) (protocol.AdminMessageSettings, error) {
	return protocol.AdminMessageSettings(s), nil
}

// DefaultMessages 是消息与文件设置的默认值。
func DefaultMessages() protocol.AdminMessageSettings {
	return protocol.AdminMessageSettings{
		RecallWindow: 120, GroupMaxMembers: 500, MaxFileSize: 4 << 30,
		TypeRule: protocol.AdminTypeRuleBlacklist, Extensions: []string{},
		DeptSpaceQuota: 200 << 30, GroupSpaceQuota: 20 << 30, PersonalSpaceQuota: 5 << 30, TrashKeepDays: 30,
		MessageRetention: protocol.AdminRetention{KeepYears: 3}, FileRetention: protocol.AdminRetention{KeepYears: 5},
	}
}

// RetentionCutoff 是 at 时按保留 years 年算出的截止时间，更早的到期：减去保留年数后取那一天的 0 点，
// 按服务器时区（docs/api/http/monitor.md「保留期清理」）。
func RetentionCutoff(at time.Time, years int) time.Time {
	y, m, d := at.In(time.Local).AddDate(-years, 0, 0).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// Fields 是可以单独设可见范围的资料字段，也是响应里的顺序。
var Fields = []string{protocol.OrgFieldPhone, protocol.OrgFieldExtension, protocol.OrgFieldOffice}

// DefaultFields 是资料字段可见范围的默认值：全员可见。
func DefaultFields() protocol.AdminFieldVisibilityList {
	v := protocol.AdminFieldVisibilityList{Overrides: []protocol.AdminFieldOverride{}}
	for _, f := range Fields {
		v.Items = append(v.Items, protocol.AdminFieldVisibility{Field: f, Scope: protocol.AdminFieldScopeAll})
	}
	return v
}

// Service 读写系统参数。实现 auth.Settings、org.Settings 和 Messages。
type Service struct {
	db  *sql.DB
	q   *db.Queries
	now func() time.Time
}

// New 返回 Service。
func New(conn *sql.DB) *Service { return &Service{db: conn, q: db.New(conn), now: time.Now} }

// LoginSettings 是登录限制与密码策略。
func (s *Service) LoginSettings(ctx context.Context) (protocol.AdminLoginSettings, error) {
	return get(ctx, s.q.GetSetting, groupLogin, auth.DefaultLoginSettings())
}

// MessageSettings 是消息与文件设置。
func (s *Service) MessageSettings(ctx context.Context) (protocol.AdminMessageSettings, error) {
	return get(ctx, s.q.GetSetting, groupMessages, DefaultMessages())
}

// RobotSettings 是群机器人的全局设置，用 q 读（改机器人时在事务里读它）；默认开启，所有群可用。
func (s *Service) RobotSettings(ctx context.Context, q *db.Queries) (protocol.RobotSettings, error) {
	return get(ctx, q.GetSetting, groupRobots, defaultRobots())
}

// SSOSettings 是统一认证设置，用 q 读：单点登录会话在事务里读它，不能另要一条连接。
func (s *Service) SSOSettings(ctx context.Context, q *db.Queries) (protocol.SSOSettings, error) {
	return get(ctx, q.GetSetting, groupSSO, defaultSSO())
}

// WorkbenchLogin 是“从工作台免密打开”的开关。
func (s *Service) WorkbenchLogin(ctx context.Context) (bool, error) {
	v, err := s.SSOSettings(ctx, s.q)
	return v.WorkbenchLoginEnabled, err
}

func defaultSSO() protocol.SSOSettings {
	return protocol.SSOSettings{SessionTTL: 8 * 3600, IdleTimeout: 2 * 3600, SLOEnabled: true, WorkbenchLoginEnabled: true}
}

func defaultRobots() protocol.RobotSettings {
	return protocol.RobotSettings{Enabled: true, Scope: protocol.RobotScopeAll, DeptIDs: []int64{}}
}

// AISettings 是 AI 助手的额度、排队、上下文和出网代理。
func (s *Service) AISettings(ctx context.Context, q *db.Queries) (protocol.AISettingsUpdateRequest, error) {
	return get(ctx, q.GetSetting, groupAI, defaultAI())
}

func defaultAI() protocol.AISettingsUpdateRequest {
	return protocol.AISettingsUpdateRequest{DailyTokenLimit: 200000, OnOverload: protocol.AIOverloadQueue, ContextRounds: 20}
}

// AIPublic 是公网大模型的总开关。
type AIPublic struct {
	Enabled    bool   `json:"enabled"`
	ApprovalNo string `json:"approval_no"` // 保密部门的批准文号
}

// AIPublic 是公网大模型的总开关，默认关闭。
func (s *Service) AIPublic(ctx context.Context, q *db.Queries) (AIPublic, error) {
	return get(ctx, q.GetSetting, groupAIPublic, AIPublic{})
}

// SwitchAIPublic 开启或关闭公网大模型，返回现在的状态和有没有变：已经是这样时什么也不改。关闭时留着原来的批准文号。
func (s *Service) SwitchAIPublic(ctx context.Context, by int64, v AIPublic) (now AIPublic, changed bool, err error) {
	_, err = update(ctx, s, groupAIPublic, by, AIPublic{}, func(old AIPublic) (AIPublic, bool) {
		if now = old; old.Enabled == v.Enabled {
			return old, false
		}
		if now.Enabled, changed = v.Enabled, true; v.Enabled {
			now.ApprovalNo = v.ApprovalNo
		}
		return now, true
	})
	return now, changed, err
}

// AIWords 是管理员补充的公网敏感词。
type AIWords struct {
	Custom []string `json:"custom"`
}

// AIWords 是补充的公网敏感词，默认没有。
func (s *Service) AIWords(ctx context.Context, q *db.Queries) (AIWords, error) {
	return get(ctx, q.GetSetting, groupAIWords, AIWords{Custom: []string{}})
}

// SetAIWords 整体替换补充的公网敏感词，返回原来的。
func (s *Service) SetAIWords(ctx context.Context, by int64, v AIWords) (AIWords, error) {
	return set(ctx, s, groupAIWords, by, AIWords{Custom: []string{}}, v)
}

// AIWordsChange 是补充的敏感词最近一次修改；没有改过时返回 nil。
func (s *Service) AIWordsChange(ctx context.Context) (*Change, error) {
	return s.change(ctx, groupAIWords)
}

// AIChange、AIPublicChange 是最近一次是谁、什么时候改的；没有改过时返回 nil。
func (s *Service) AIChange(ctx context.Context) (*Change, error) { return s.change(ctx, groupAI) }

func (s *Service) AIPublicChange(ctx context.Context) (*Change, error) {
	return s.change(ctx, groupAIPublic)
}

// Change 是一次修改。
type Change struct {
	By int64
	At time.Time
}

func (s *Service) change(ctx context.Context, name string) (*Change, error) {
	r, err := s.q.SettingChange(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &Change{r.UpdatedBy, r.UpdatedAt}, err
}

// MessagesUpdated 是最近一次保存消息与文件设置的时间；没有保存过时是零值。
func (s *Service) MessagesUpdated(ctx context.Context) (time.Time, error) {
	at, err := s.q.SettingUpdated(ctx, groupMessages)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return at, err
}

// FieldSettings 是资料字段的可见范围；Overrides 里不带姓名。
func (s *Service) FieldSettings(ctx context.Context) (protocol.AdminFieldVisibilityList, error) {
	return get(ctx, s.q.GetSetting, groupFields, DefaultFields())
}

// FieldScopes 实现 org.Settings。
func (s *Service) FieldScopes(ctx context.Context) (org.FieldScopes, error) {
	v, err := s.FieldSettings(ctx)
	if err != nil {
		return org.FieldScopes{}, err
	}
	out := org.FieldScopes{Default: map[string]string{}, Overrides: map[int64]map[string]string{}}
	for _, it := range v.Items {
		out.Default[it.Field] = it.Scope
	}
	for _, o := range v.Overrides {
		if out.Overrides[o.UserID] == nil {
			out.Overrides[o.UserID] = map[string]string{}
		}
		out.Overrides[o.UserID][o.Field] = o.Scope
	}
	return out, nil
}

// SetLogin 整体替换登录限制与密码策略，返回原来的值。v 须先经 CheckLogin 检查。
func (s *Service) SetLogin(ctx context.Context, by int64, v protocol.AdminLoginSettings) (protocol.AdminLoginSettings, error) {
	return set(ctx, s, groupLogin, by, auth.DefaultLoginSettings(), v)
}

// SetMessages 整体替换消息与文件设置，返回原来的值。v 须先经 CheckMessages 检查。
func (s *Service) SetMessages(ctx context.Context, by int64, v protocol.AdminMessageSettings) (protocol.AdminMessageSettings, error) {
	return set(ctx, s, groupMessages, by, DefaultMessages(), v)
}

// SetFields 整体替换资料字段的可见范围，返回原来的值。v 须先由调用方检查。
func (s *Service) SetFields(ctx context.Context, by int64, v protocol.AdminFieldVisibilityList) (protocol.AdminFieldVisibilityList, error) {
	return set(ctx, s, groupFields, by, DefaultFields(), v)
}

// SetRobots 整体替换群机器人的全局设置，返回原来的值。v 须先由调用方检查。
func (s *Service) SetRobots(ctx context.Context, by int64, v protocol.RobotSettings) (protocol.RobotSettings, error) {
	return set(ctx, s, groupRobots, by, defaultRobots(), v)
}

// SetSSO 整体替换统一认证设置，返回原来的值。v 须先由调用方检查。
func (s *Service) SetSSO(ctx context.Context, by int64, v protocol.SSOSettings) (protocol.SSOSettings, error) {
	return set(ctx, s, groupSSO, by, defaultSSO(), v)
}

// SetAI 整体替换 AI 助手的设置，返回原来的值。v 须先由调用方检查。
func (s *Service) SetAI(ctx context.Context, by int64, v protocol.AISettingsUpdateRequest) (protocol.AISettingsUpdateRequest, error) {
	return set(ctx, s, groupAI, by, defaultAI(), v)
}

// get 用 read 读出一组设置；库里没有时返回 def。
func get[T any](ctx context.Context, read func(context.Context, string) (json.RawMessage, error), name string, def T) (T, error) {
	raw, err := read(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, fmt.Errorf("读系统参数 %s：%w", name, err)
	}
	var v T // 不在默认值上解析：数组、省略的字段会和默认值混在一起
	if err := json.Unmarshal(raw, &v); err != nil {
		return def, fmt.Errorf("系统参数 %s 格式不对：%w", name, err)
	}
	return v, nil
}

func set[T any](ctx context.Context, s *Service, name string, by int64, def, v T) (old T, err error) {
	return update(ctx, s, name, by, def, func(T) (T, bool) { return v, true })
}

// update 锁住一组设置，按原来的值算出新的；next 返回 false 时不改。
func update[T any](ctx context.Context, s *Service, name string, by int64, def T, next func(old T) (T, bool)) (old T, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return old, fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if old, err = get(ctx, q.LockSetting, name, def); err != nil {
		return old, err
	}
	v, ok := next(old)
	if !ok {
		return old, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return old, err
	}
	if err := q.PutSetting(ctx, db.PutSettingParams{Name: name, Value: raw, UpdatedBy: by, UpdatedAt: s.now().UTC().Truncate(time.Millisecond)}); err != nil {
		return old, fmt.Errorf("保存系统参数 %s：%w", name, err)
	}
	return old, tx.Commit()
}
