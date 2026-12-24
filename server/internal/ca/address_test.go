package ca

import (
	"crypto/tls"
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
