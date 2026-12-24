package open

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/httpapi"
	"im/server/internal/iprange"
	"im/server/internal/protocol"
)

// 群机器人的添加（docs/api/http/apps.md「群主和群管理员：群机器人」）。

const (
	robotNameMax = 16
	robotDescMax = 32
	robotIPMax   = 20
)

var robotFormats = []string{protocol.RobotFormatNative, protocol.RobotFormatWeCom, protocol.RobotFormatDingTalk}

// checkRobot 检查并整理机器人的设置，不对时返回 invalid_request。
func checkRobot(v *protocol.RobotCreateRequest) error {
	fields := map[string]string{}
	v.Name, v.Desc = strings.TrimSpace(v.Name), strings.TrimSpace(v.Desc)
	switch n := utf8.RuneCountInString(v.Name); {
	case n == 0:
		fields["name"] = "required"
	case n > robotNameMax:
		fields["name"] = "too_long"
	}
	if utf8.RuneCountInString(v.Desc) > robotDescMax {
		fields["desc"] = "too_long"
	}
	if !slices.Contains(robotFormats, v.Format) {
		fields["format"] = "invalid"
	}
	ips, ok := iprange.Clean(v.IPAllowlist)
	if !ok {
		fields["ip_allowlist"] = "invalid"
	} else if len(v.IPAllowlist) > robotIPMax { // 按填的条数，和文档一致
		fields["ip_allowlist"] = "too_many"
	}
	if v.IPAllowlist = ips; len(fields) > 0 {
		return invalidFields(fields)
	}
	return nil
}

// CreateRobot 在群里添加机器人，返回只显示这一次的 Webhook 地址和签名密钥。base 是本服务器的地址，如 https://im.local。
func (s *Service) CreateRobot(ctx context.Context, who Actor, convID int64, base string, req protocol.RobotCreateRequest) (*protocol.RobotCreateResponse, error) {
	resp := &protocol.RobotCreateResponse{}
	var g group
	err := s.inGroup(ctx, who, convID, func(t *Service, in group) error {
		if g = in; len(req.IPAllowlist) == 0 {
			req.IPAllowlist = []string{}
		}
		if err := checkRobot(&req); err != nil {
			return err
		}
		if err := t.notBlocked(ctx, g); err != nil {
			return err
		}
		list, err := t.robots(ctx, convID, 0)
		if err != nil {
			return err
		}
		if len(list) >= robotsMax {
			return fail(http.StatusConflict, protocol.CodeRobotLimitReached, fmt.Sprintf("一个群最多添加 %d 个机器人", robotsMax), nil)
		}
		ips, err := json.Marshal(req.IPAllowlist)
		if err != nil {
			return err
		}
		key := randomKey()
		resp.Credentials.WebhookURL = hookURL(base, key)
		id, err := t.q.InsertRobot(ctx, db.InsertRobotParams{ConvID: convID, Name: req.Name, Description: req.Desc, Format: req.Format,
			KeyHash: keyHash(key), IpAllowlist: ips, CreatedBy: who.UserID, CreatedAt: s.now()})
		if err != nil {
			return err
		}
		if req.SignEnabled {
			if resp.Credentials.SignSecret, err = t.newSign(ctx, id); err != nil {
				return err
			}
		}
		if list, err = t.robots(ctx, 0, id); err == nil {
			resp.Robot = list[0]
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.recordRobot(ctx, who, protocol.AuditActorUser, entry{"open.robot.create", "添加",
		robotFacts(resp.Robot, false)}, resp.Robot, g.name)
	return resp, nil
}

// robotFacts 是操作日志里机器人的设置，字段总是齐全：请求的结构里 false 会省略，比较改动时会写成空。名称已经是日志的对象，只在比较时带。
func robotFacts(r protocol.Robot, name bool) map[string]any {
	v := map[string]any{"desc": r.Desc, "format": r.Format, "sign_enabled": r.SignEnabled, "ip_allowlist": *r.IPAllowlist}
	if name {
		v["name"] = r.Name
	}
	return v
}

var errNotRobotAdmin = fail(http.StatusForbidden, protocol.CodeForbidden, "只有群主和群管理员可以管理机器人", nil)

// notBlocked 在群里不能用机器人时返回原因。
func (s *Service) notBlocked(ctx context.Context, g group) error {
	blocked, err := s.robotsBlocked(ctx, g)
	if err == nil && blocked != nil {
		return blocked
	}
	return err
}

// inGroup 在一个事务里锁住群、确认 who 是群主或群管理员，再执行 fn，fn 里用 t 读写。
// 锁住以前先查一次：不相干的人不能靠反复请求占住群这一行，发消息也要锁它。
func (s *Service) inGroup(ctx context.Context, who Actor, convID int64, fn func(t *Service, g group) error) error {
	if _, err := s.managedGroup(ctx, convID, who.UserID); err != nil {
		return err
	}
	return s.lockGroup(ctx, convID, func(t *Service) error {
		g, err := t.managedGroup(ctx, convID, who.UserID)
		if err != nil {
			return err
		}
		return fn(t, g)
	})
}

// managedGroup 返回 userID 是群主或群管理员的群。
func (s *Service) managedGroup(ctx context.Context, convID, userID int64) (group, error) {
	g, role, err := s.robotGroup(ctx, convID, userID)
	if err == nil && !canManage(role) {
		err = errNotRobotAdmin
	}
	return g, err
}

// lockGroup 在一个事务里锁住群再执行 fn；群不存在时照样执行，由 fn 报错。
func (s *Service) lockGroup(ctx context.Context, convID int64, fn func(t *Service) error) error {
	return s.inTx(ctx, func(t *Service) error {
		if _, err := t.q.LockConv(ctx, convID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return fn(t)
	})
}

// recordRobot 写一条管理机器人的日志；log.summary 是动作的中文名，conv 是群名。
func (s *Service) recordRobot(ctx context.Context, who Actor, role string, log entry, r protocol.Robot, conv string) {
	detail := map[string]any{"conv_id": r.ConvID, "conv_name": conv}
	maps.Copy(detail, log.detail)
	s.Auditor.Record(context.WithoutCancel(ctx), auth.AuditEntry{Action: log.action, ActorID: who.UserID, Role: role, IP: who.IP, Target: fmt.Sprintf("robot:%d", r.ID),
		TargetLabel: r.Name, Summary: fmt.Sprintf("%s群机器人 %s（%s）", log.summary, r.Name, conv), Detail: detail})
}

func hookURL(base, key string) string { return base + httpapi.HookPrefix + key }

// randomKey 是 Webhook 地址里的一段：32 字节随机数，43 个字符。
func randomKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func keyHash(key string) sql.NullString {
	sum := sha256.Sum256([]byte(key))
	return sql.NullString{String: string(sum[:]), Valid: true}
}

// newSign 给机器人换一个签名密钥（SEC 加 64 个十六进制字符），返回它。
func (s *Service) newSign(ctx context.Context, id int64) (string, error) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	secret := "SEC" + hex.EncodeToString(b)
	return secret, s.q.SetRobotSign(ctx, db.SetRobotSignParams{SignSecretEnc: sql.NullString{String: string(s.Sealer.Seal(signAD(id), []byte(secret))), Valid: true}, UpdatedAt: s.now(), ID: id})
}

// signAD 把签名密钥绑定到机器人，换到别的机器人下解不开。
func signAD(id int64) string { return fmt.Sprintf("robot_sign:%d", id) }
