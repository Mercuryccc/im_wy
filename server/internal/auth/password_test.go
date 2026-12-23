package auth

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestHasher(t *testing.T) {
	h := &Hasher{Time: 1, Memory: 64, Threads: 1}
	enc, err := h.Hash("Test1234")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Errorf("编码格式不对：%s", enc)
	}
	if enc2, _ := h.Hash("Test1234"); enc2 == enc {
		t.Error("每次哈希应使用不同的盐")
	}
	if ok, err := h.Verify(enc, "Test1234"); !ok || err != nil {
		t.Errorf("Verify 正确密码 = %v, %v", ok, err)
	}
	if ok, _ := h.Verify(enc, "test1234"); ok {
		t.Error("Verify 错误密码应为 false")
	}
	// 参数随编码保存：用另一组参数的 Hasher 也能校验旧哈希。
	if ok, _ := (&Hasher{Time: 2, Memory: 128, Threads: 2}).Verify(enc, "Test1234"); !ok {
		t.Error("应按编码里的参数校验")
	}
	if ok, err := h.Verify("", "x"); ok || err != nil {
		t.Errorf("空哈希（账号不存在）应为 false 且无错误：%v, %v", ok, err)
	}
	for _, bad := range []string{"plain", "$argon2i$v=19$m=64,t=1,p=1$c2FsdA$aGFzaA", "$argon2id$v=19$m=64,t=1,p=1$!!$aGFzaA",
		"$argon2id$v=19$m=64,t=1,p=1$c2FsdA$" + strings.Repeat("A", 100)} {
		if ok, err := h.Verify(bad, "x"); ok || err == nil {
			t.Errorf("Verify(%q) = %v, %v；应返回错误", bad, ok, err)
		}
	}
}

func TestDefaultHasherParams(t *testing.T) {
	h := NewHasher()
	if h.Time != 3 || h.Memory != 64*1024 || h.Threads != 4 {
		t.Errorf("生产参数 = %+v", h)
	}
}

func TestFailedRules(t *testing.T) {
	p := protocol.AdminPasswordPolicy{MinLength: 8, Rules: []string{"char_classes", "not_username"}, MinCharClasses: 3}
	cases := []struct {
		pw   string
		want []string
	}{
		{"abcdefgh", []string{"char_classes"}},
		{"abcdef12", []string{"char_classes"}},
		{"abcdef1!", nil},
		{"ABCDEF1中", []string{"char_classes"}}, // 中文不算任何一类
		{"Ab1!", []string{"min_length"}},
		{"密码密码密码密码", []string{"char_classes"}}, // 按字符数算长度
		{"IT0002ab", nil},
		{"it0002", []string{"min_length", "char_classes", "not_username"}},
	}
	for _, c := range cases {
		if got := failedRules(p, "IT0002", c.pw); !slices.Equal(got, c.want) {
			t.Errorf("failedRules(%q) = %v, want %v", c.pw, got, c.want)
		}
	}
	v := policyView(p)
	if v.MinCharClasses != 3 || !slices.Equal(v.Rules, p.Rules) {
		t.Errorf("policyView = %+v", v)
	}
}

func TestWeakPasswordDetails(t *testing.T) {
	p := protocol.AdminPasswordPolicy{MinLength: 10, Rules: []string{"digit", "char_classes"}, MinCharClasses: 3}
	e := weakPassword(p, []string{"min_length", "char_classes"}, "新密码不符合密码要求")
	d := e.Body.Details
	if e.Status != 400 || e.Body.Code != protocol.CodeAuthWeakPassword || e.Body.Msg != "新密码不符合密码要求" ||
		!slices.Equal(d["failed_rules"].([]any), []any{"min_length", "char_classes"}) || d["min_length"] != float64(10) ||
		d["min_char_classes"] != float64(3) {
		t.Errorf("weakPassword = %+v", e)
	}
	// 没启用 char_classes 时不带 min_char_classes。
	e = weakPassword(protocol.AdminPasswordPolicy{MinLength: 8, Rules: []string{"digit"}}, []string{"digit"}, "x")
	if _, ok := e.Body.Details["min_char_classes"]; ok {
		t.Errorf("details = %v", e.Body.Details)
	}
}

func TestTokens(t *testing.T) {
	at, h := newAccessToken()
	if !strings.HasPrefix(at, "at_") || len(at) != 3+43 || !slices.Equal(accessHash(at), h) {
		t.Errorf("访问令牌 %q", at)
	}
	if accessHash("rt_x") != nil || accessHash("at_"+strings.Repeat("a", 200)) != nil {
		t.Error("非访问令牌的哈希应为 nil")
	}
	sid := newSessionID()
	rt, rh := newRefreshToken(sid)
	gotSID, gotHash, ok := parseRefreshToken(rt)
	if !ok || !slices.Equal(gotSID, sid) || !slices.Equal(gotHash, rh) {
		t.Errorf("parseRefreshToken(%q) = %x, %x, %v", rt, gotSID, gotHash, ok)
	}
	for _, bad := range []string{"", "at_x", "rt_", "rt_abc", "rt_abc.def", "rt_" + b64.EncodeToString(sid) + ".short"} {
		if _, _, ok := parseRefreshToken(bad); ok {
			t.Errorf("parseRefreshToken(%q) 应失败", bad)
		}
	}
	if d := newDeviceID(); !strings.HasPrefix(d, "dv_") || len(d) > 32 {
		t.Errorf("设备 ID %q 超过列宽", d)
	}
}

func TestMemoryAttempts(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryAttempts()
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= 4; i++ {
		n, until, err := m.Fail(ctx, "k", now, 5, 15*time.Minute)
		if n != i || !until.IsZero() || err != nil {
			t.Fatalf("第 %d 次 Fail = %d, %v, %v", i, n, until, err)
		}
	}
	n, until, _ := m.Fail(ctx, "k", now, 5, 15*time.Minute)
	if n != 5 || !until.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("第 5 次 Fail = %d, %v", n, until)
	}
	if lu, _ := m.LockedUntil(ctx, "k", now.Add(14*time.Minute)); !lu.Equal(until) {
		t.Errorf("锁定中 LockedUntil = %v", lu)
	}
	if lu, _ := m.LockedUntil(ctx, "k", now.Add(15*time.Minute)); !lu.IsZero() {
		t.Errorf("到期后 LockedUntil = %v", lu)
	}
	if n, _, _ := m.Fail(ctx, "k", now.Add(15*time.Minute), 5, 15*time.Minute); n != 1 {
		t.Errorf("到期后重新计数，n = %d", n)
	}
	_ = m.Reset(ctx, "k")
	if n, _, _ := m.Fail(ctx, "k", now.Add(16*time.Minute), 5, 15*time.Minute); n != 1 {
		t.Errorf("Reset 后 n = %d", n)
	}
}

// 初始密码满足任何一种可设的密码策略，长度不少于 12 位，每次都不同。
func TestInitialPassword(t *testing.T) {
	p := protocol.AdminPasswordPolicy{MinLength: 8, MinCharClasses: 4, Rules: []string{protocol.AuthPwRuleUpperLower,
		protocol.AuthPwRuleDigit, protocol.AuthPwRuleCharClasses, protocol.AuthPwRuleNotUsername}}
	seen := map[string]bool{}
	for range 200 {
		pw := InitialPassword(p)
		if f := failedRules(p, "A1", pw); len(pw) != 12 || len(f) > 0 || seen[pw] {
			t.Fatalf("%q：不满足 %v", pw, f)
		}
		seen[pw] = true
	}
	p.MinLength = 32
	if pw := InitialPassword(p); len(pw) != 32 {
		t.Errorf("策略要求 32 位，得到 %d 位", len(pw))
	}
}
