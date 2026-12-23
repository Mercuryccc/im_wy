package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"im/server/internal/protocol"
)

// Hasher 用 Argon2id 哈希和校验密码（技术设计「安全设计 · 身份认证」）。
// 哈希存成 PHC 字符串：$argon2id$v=19$m=<KiB>,t=<次数>,p=<并行度>$<盐>$<哈希>，参数随哈希保存，
// 以后调整参数时旧密码照样能校验。
type Hasher struct {
	Time    uint32 // 迭代次数
	Memory  uint32 // 内存，KiB
	Threads uint8  // 并行度

	once  sync.Once
	sem   chan struct{} // 同时计算的数量上限：每次要占 Memory 大小的内存
	dummy string        // 工号不存在时拿来校验的哈希，让响应时间与工号存在时相同
}

// NewHasher 返回生产用的参数：64 MiB、3 次迭代、并行度 4（RFC 9106 推荐的第二组参数）。
func NewHasher() *Hasher {
	return &Hasher{Time: 3, Memory: 64 * 1024, Threads: 4}
}

const (
	argonSaltLen = 16
	argonKeyLen  = 32
	maxHashing   = 8 // 同时最多 8 个，最多占 8 × Memory
)

var errBadHash = errors.New("密码哈希格式不对")

func (h *Hasher) init() {
	h.once.Do(func() {
		h.sem = make(chan struct{}, maxHashing)
		salt := make([]byte, argonSaltLen)
		_, _ = rand.Read(salt)
		h.dummy = h.encode(salt, h.Time, h.Memory, h.Threads, h.key("dummy-password", salt, h.Time, h.Memory, h.Threads, argonKeyLen))
	})
}

func (h *Hasher) key(password string, salt []byte, t, m uint32, p uint8, keyLen uint32) []byte {
	h.sem <- struct{}{}
	defer func() { <-h.sem }()
	return argon2.IDKey([]byte(password), salt, t, m, p, keyLen)
}

func (h *Hasher) encode(salt []byte, t, m uint32, p uint8, key []byte) string {
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, m, t, p, b64.EncodeToString(salt), b64.EncodeToString(key))
}

// Hash 返回密码的 PHC 字符串。
func (h *Hasher) Hash(password string) (string, error) {
	h.init()
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成盐失败：%w", err)
	}
	return h.encode(salt, h.Time, h.Memory, h.Threads, h.key(password, salt, h.Time, h.Memory, h.Threads, argonKeyLen)), nil
}

// Verify 校验密码；encoded 为空时拿内置的假哈希算一遍再返回 false，让“工号不存在”和“密码错误”耗时相同。
func (h *Hasher) Verify(encoded, password string) (bool, error) {
	h.init()
	if encoded == "" {
		_, _ = h.Verify(h.dummy, password)
		return false, nil
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errBadHash
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || t == 0 || p == 0 {
		return false, errBadHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, errBadHash
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errBadHash
	}
	if len(want) > 64 {
		return false, errBadHash
	}
	got := h.key(password, salt, t, m, p, uint32(len(want))) //nolint:gosec // 上面已限制长度不超过 64
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// HashPassword 返回密码的哈希，供管理后台新建账号和重置密码；与登录共用同时计算的数量上限。
func (s *Service) HashPassword(password string) (string, error) { return s.hasher.Hash(password) }

// 初始密码用的字符：去掉容易看错的 0、O、1、l、I。
var initialSets = [...]string{"ABCDEFGHJKLMNPQRSTUVWXYZ", "abcdefghijkmnpqrstuvwxyz", "23456789", "#%+=@"}

const initialLen = 12

// InitialPassword 随机生成 12 位初始密码（策略要求更长时按策略）：四类字符都有，满足任何一种可设的密码规则。
func InitialPassword(p protocol.AdminPasswordPolicy) string {
	pick := func(set string) byte {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			panic(err) // 系统随机数不可用
		}
		return set[n.Int64()]
	}
	var b []byte
	for _, set := range initialSets {
		b = append(b, pick(set))
	}
	for all := strings.Join(initialSets[:], ""); len(b) < max(initialLen, p.MinLength); {
		b = append(b, pick(all))
	}
	for i := range b { // 打乱，不让前四位总是固定的类别
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(b)-i)))
		j := i + int(n.Int64())
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

// failedRules 按密码策略校验新密码，返回没满足的规则（docs/api/http/auth.md「密码规则」）；全部满足时为空。
func failedRules(p protocol.AdminPasswordPolicy, username, password string) []string {
	var failed []string
	if utf8.RuneCountInString(password) < p.MinLength {
		failed = append(failed, protocol.AuthPwRuleMinLength)
	}
	var upper, lower, digit, symbol bool
	for _, r := range password {
		switch {
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsLower(r):
			lower = true
		case unicode.IsDigit(r):
			digit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			symbol = true
		}
	}
	for _, rule := range p.Rules {
		switch rule {
		case protocol.AuthPwRuleUpperLower:
			if !upper || !lower {
				failed = append(failed, rule)
			}
		case protocol.AuthPwRuleDigit:
			if !digit {
				failed = append(failed, rule)
			}
		case protocol.AuthPwRuleCharClasses:
			n := 0
			for _, ok := range []bool{upper, lower, digit, symbol} {
				if ok {
					n++
				}
			}
			if n < p.MinCharClasses {
				failed = append(failed, rule)
			}
		case protocol.AuthPwRuleNotUsername:
			if strings.EqualFold(password, username) {
				failed = append(failed, rule)
			}
		}
	}
	return failed
}

// policyView 是 GET /api/v1/auth/password-policy 的响应。
func policyView(p protocol.AdminPasswordPolicy) protocol.AuthPasswordPolicy {
	v := protocol.AuthPasswordPolicy{MinLength: p.MinLength, Rules: append([]string{}, p.Rules...)}
	for _, r := range p.Rules {
		if r == protocol.AuthPwRuleCharClasses {
			v.MinCharClasses = p.MinCharClasses
		}
	}
	return v
}

func weakPassword(p protocol.AdminPasswordPolicy, failed []string, msg string) *Error {
	d := protocol.AuthWeakPasswordDetails{FailedRules: failed, MinLength: p.MinLength}
	for _, r := range p.Rules {
		if r == protocol.AuthPwRuleCharClasses {
			d.MinCharClasses = p.MinCharClasses
		}
	}
	return newError(http.StatusBadRequest, protocol.CodeAuthWeakPassword, msg, d)
}
