package auth

import "testing"

func TestRefreshSubject(t *testing.T) {
	tok, _ := newRefreshToken([]byte("0123456789abcdef"))
	tok2, _ := newRefreshToken([]byte("0123456789abcdef"))
	if a, b := refreshSubject(tok, "10.0.0.1"), refreshSubject(tok2, "10.0.0.2"); a != b || a == "ip:10.0.0.1" {
		t.Errorf("同一会话的两个刷新令牌应计在一起：%q %q", a, b)
	}
	if got := refreshSubject("garbage", "10.0.0.1"); got != "ip:10.0.0.1" {
		t.Errorf("格式不对的令牌 = %q", got)
	}
}
