package ca

import (
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2027, 1, 11, 1, 30, 0, 0, time.UTC)

func newAuthority(t *testing.T, now *time.Time) (*Authority, string) {
	t.Helper()
	dir := t.TempDir()
	if err := Init(dir, []string{"im.example.internal", "192.0.2.10"}, *now); err != nil {
		t.Fatal(err)
	}
	a, err := Open(dir, func() time.Time { return *now }, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a, dir
}

func TestInit(t *testing.T) {
	now := t0
	a, dir := newAuthority(t, &now)
	if y := a.root.NotAfter.Year(); y != 2037 {
		t.Errorf("根 CA 到期 = %d 年", y)
	}
	if a.service.cert.NotAfter.Year() != 2032 || a.device.cert.NotAfter.Year() != 2032 {
		t.Errorf("服务 CA、设备 CA 到期 = %v %v", a.service.cert.NotAfter, a.device.cert.NotAfter)
	}
	if err := Init(dir, []string{"im.example.internal"}, now); !errors.Is(err, ErrExists) {
		t.Errorf("第二次 Init = %v，应该拒绝覆盖", err)
	}
	// 服务器证书链到根证书，主机名和 IP 都认；设备 CA 签不出能用的服务 CA。
	roots, subs := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(a.root)
	subs.AddCert(a.service.cert)
	leaf := a.server.Load().Leaf
	for _, h := range []string{"im.example.internal", "192.0.2.10"} {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: h, Roots: roots, Intermediates: subs, CurrentTime: now}); err != nil {
			t.Errorf("%s：%v", h, err)
		}
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "other.example.internal", Roots: roots, Intermediates: subs, CurrentTime: now}); err == nil {
		t.Error("别的主机名也通过了")
	}
	// 没有根私钥也能启动：根私钥可以挪到别处保存。
	if err := os.Remove(filepath.Join(caDir(dir), "root.key")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, nil, nil); err != nil {
		t.Errorf("没有根私钥时 Open = %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, "keys")); len(ents) != 1 {
		t.Errorf("keys 下留有临时目录：%v", ents)
	}
}

func TestInitBadHosts(t *testing.T) {
	for _, hosts := range [][]string{nil, {""}, {"im.example.internal", "https://im.example.internal"}, {"-a"}, {"a..b"}} {
		dir := t.TempDir()
		if err := Init(dir, hosts, t0); err == nil {
			t.Errorf("%q 应该报错", hosts)
		}
		if _, err := Open(dir, nil, nil); !errors.Is(err, ErrNotInitialized) {
			t.Errorf("Open = %v", err)
		}
	}
}

// 到期前 30 天自动续期，主机名和 IP 不变；imctl 换的证书也会被换上。
func TestServerRenew(t *testing.T) {
	now := t0
	a, dir := newAuthority(t, &now)
	first := a.server.Load().Leaf
	now = first.NotAfter.Add(-serverRenew)
	if err := a.refreshServer(); err != nil || !a.server.Load().Leaf.Equal(first) {
		t.Fatalf("还有 30 天时不该续期：%v", err)
	}
	now = now.Add(time.Minute)
	if err := a.refreshServer(); err != nil {
		t.Fatal(err)
	}
	second := a.server.Load().Leaf
	if second.Equal(first) || !second.NotAfter.Equal(now.Add(serverTTL)) || !slices.Equal(hostsOf(second), hostsOf(first)) {
		t.Errorf("续期后 = %v %v", second.NotAfter, hostsOf(second))
	}
	if err := IssueServer(dir, []string{"new.example.internal"}, now); err != nil {
		t.Fatal(err)
	}
	if err := a.refreshServer(); err != nil {
		t.Fatal(err)
	}
	if h := hostsOf(a.server.Load().Leaf); !slices.Equal(h, []string{"new.example.internal"}) {
		t.Errorf("换上的 = %v", h)
	}
}

// 到期天数向下取整，过期的是负数。
func TestCerts(t *testing.T) {
	now := t0
	a, _ := newAuthority(t, &now)
	left := func(at time.Time) (days []int) {
		for _, c := range a.Certs(at) {
			days = append(days, c.DaysLeft)
			if c.Label == "" || !strings.HasPrefix(c.Subject, "CN=") {
				t.Errorf("证书 = %+v", c)
			}
		}
		return days
	}
	https := a.server.Load().Leaf.NotAfter
	if d := left(https.Add(-36 * time.Hour)); len(d) != 3 || d[0] != 1 || d[1] < 3000 || d[2] < 1000 {
		t.Errorf("还剩 = %v", d)
	}
	if d := left(https.Add(time.Hour)); d[0] != -1 {
		t.Errorf("过期后 = %v", d)
	}
}
