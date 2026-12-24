package ca

import (
	"crypto/tls"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestAddress(t *testing.T) {
	now := time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)
	a, _ := newAuthority(t, &now)
	hosts := hostsOf(a.server.Load().Leaf)
	for host, want := range map[string]string{
		hosts[0]:                "https://" + hosts[0],
		hosts[0] + ":8443":      "https://" + hosts[0] + ":8443",
		"evil.example.com":      "https://" + hosts[0],
		"evil.example.com:8443": "https://" + hosts[0],
		hosts[len(hosts)-1]:     "https://" + hosts[len(hosts)-1],
		"":                      "https://" + hosts[0],
	} {
		if got := a.Address(&http.Request{Host: host, TLS: &tls.ConnectionState{}}); got != want {
			t.Errorf("%q = %s，应为 %s", host, got, want)
		}
	}
	if got := (*Authority)(nil).Address(&http.Request{Host: "127.0.0.1:8080"}); got != "http://127.0.0.1:8080" {
		t.Errorf("没有证书 = %s", got)
	}
}

// 没有请求可以参照时用证书里的第一个主机名，端口不是 443 时带上。
func TestPublicAddress(t *testing.T) {
	now := t0
	a, dir := newAuthority(t, &now)
	for addr, want := range map[string]string{":443": "https://im.example.internal", "0.0.0.0:8443": "https://im.example.internal:8443"} {
		if got := a.PublicAddress(addr); got != want {
			t.Errorf("%s = %s，应为 %s", addr, got, want)
		}
		if root, got, err := Public(dir, addr); err != nil || got != want || !root.Equal(a.root) {
			t.Errorf("Public(%s) = %s %v", addr, got, err)
		}
	}
	if _, _, err := Public(t.TempDir(), ""); !errors.Is(err, ErrNotInitialized) {
		t.Errorf("没有证书 = %v", err)
	}
}
