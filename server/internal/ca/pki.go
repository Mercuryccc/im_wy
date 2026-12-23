// Package ca 是内网证书（docs/api/offline.md「证书」）：根 CA、服务 CA、设备 CA 和服务器证书的生成与保存，
// 服务器证书的自动续期，根证书下载，设备证书的签发、吊销和吊销列表。
package ca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// 证书和私钥都在数据目录的 keys/ca 下，私钥是 PKCS#8 的 PEM，只有服务账号能读：
//
//	root.crt、root.key              根 CA；im-server 只读证书，根私钥只有 imctl 用
//	service-ca.crt、service-ca.key  服务 CA，签服务器证书
//	device-ca.crt、device-ca.key    设备 CA，签设备证书
//	server.pem                      服务器证书：私钥、证书、服务 CA，放在一个文件里才能整体替换
const (
	rootName    = "root"
	serviceName = "service-ca"
	deviceName  = "device-ca"
	serverFile  = "server.pem"
)

const (
	rootYears    = 10
	subYears     = 5
	serverTTL    = 365 * 24 * time.Hour
	serverRenew  = 30 * 24 * time.Hour // 到期前多久自动续期
	backdate     = 5 * time.Minute     // not_before 提前一点，容忍终端的时钟偏差
	certPEM      = "CERTIFICATE"
	keyPEM       = "PRIVATE KEY"
	subjectBrand = "局域网聊天工作台 "
)

var (
	// ErrNotInitialized 是还没有运行 imctl ca init。
	ErrNotInitialized = errors.New("还没有生成内网证书，请先运行 imctl ca init")
	// ErrExists 是已经有证书了：换根证书会让全部终端都不信任服务器，所以从不覆盖。
	ErrExists = errors.New("内网证书已经生成过，不会覆盖；只改服务器的主机名和 IP 时用 imctl ca server-cert")

	hostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
)

func caDir(dataDir string) string { return filepath.Join(dataDir, "keys", "ca") }

// pair 是一张 CA 证书和它的私钥。
type pair struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// Init 生成根 CA、服务 CA、设备 CA 和写着 hosts（主机名或 IP）的服务器证书。已经有了时返回 ErrExists。
// 先在临时目录里写完再改名，中途打断不会留下半套证书。
func Init(dataDir string, hosts []string, now time.Time) error {
	dir := caDir(dataDir)
	if _, err := os.Stat(dir); err == nil {
		return ErrExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, _, err := splitHosts(hosts); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".ca-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	root, err := newCA(nil, subjectBrand+"内网根证书", now, rootYears, nil)
	if err != nil {
		return err
	}
	service, err := newCA(root, subjectBrand+"服务 CA", now, subYears, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	if err != nil {
		return err
	}
	device, err := newCA(root, subjectBrand+"设备 CA", now, subYears,
		[]x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth})
	if err != nil {
		return err
	}
	for name, p := range map[string]*pair{rootName: root, serviceName: service, deviceName: device} {
		key, err := encodeKey(p.key)
		if err != nil {
			return err
		}
		if err := errors.Join(writeFile(filepath.Join(tmp, name+".key"), key),
			writeFile(filepath.Join(tmp, name+".crt"), encodeCert(p.cert))); err != nil {
			return err
		}
	}
	if err := writeServer(tmp, service, hosts, now); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		if _, serr := os.Stat(dir); serr == nil { // 两个 init 同时运行，另一个先完成了
			return ErrExists
		}
		return err
	}
	return nil
}

// IssueServer 按 hosts 重新签发服务器证书；运行中的 im-server 一小时内换上。
func IssueServer(dataDir string, hosts []string, now time.Time) error {
	service, err := loadPair(caDir(dataDir), serviceName)
	if err != nil {
		return err
	}
	return writeServer(caDir(dataDir), service, hosts, now)
}

// splitHosts 把主机名和 IP 分开；一个都没有或格式不对时报错。
func splitHosts(hosts []string) (names []string, ips []net.IP, err error) {
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			ips = append(ips, ip)
		} else if len(h) <= 253 && hostName.MatchString(h) {
			names = append(names, h)
		} else {
			return nil, nil, fmt.Errorf("主机名或 IP 不对：%q", h)
		}
	}
	if len(hosts) == 0 {
		return nil, nil, errors.New("至少要给一个服务器的主机名或 IP")
	}
	return names, ips, nil
}

// newSerial 是 128 位随机正整数，最高位固定为 01，写成十六进制总是 32 位。
func newSerial() *big.Int {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[0] = b[0]&0x3f | 0x40
	return new(big.Int).SetBytes(b)
}

// create 用 parent 签发 tmpl；parent 为 nil 时自签。到期时间不晚于签发者的。
func create(tmpl *x509.Certificate, pub *ecdsa.PublicKey, parent *pair, selfKey *ecdsa.PrivateKey) (*x509.Certificate, error) {
	issuer, key := tmpl, selfKey
	if parent != nil {
		issuer, key = parent.cert, parent.key
		if tmpl.NotAfter.After(issuer.NotAfter) {
			tmpl.NotAfter = issuer.NotAfter
		}
	}
	tmpl.SerialNumber = newSerial()
	tmpl.BasicConstraintsValid = true
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer, pub, key)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

func newCA(parent *pair, name string, now time.Time, years int, usage []x509.ExtKeyUsage) (*pair, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-backdate), NotAfter: now.AddDate(years, 0, 0),
		IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, ExtKeyUsage: usage}
	if parent == nil {
		tmpl.MaxPathLen = 1
	} else {
		tmpl.MaxPathLenZero = true
	}
	cert, err := create(tmpl, &key.PublicKey, parent, key)
	return &pair{cert: cert, key: key}, err
}

// writeServer 签发服务器证书并整体替换 dir 里的 server.pem。
func writeServer(dir string, service *pair, hosts []string, now time.Time) error {
	names, ips, err := splitHosts(hosts)
	if err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	cert, err := create(&x509.Certificate{Subject: pkix.Name{CommonName: hosts[0]}, DNSNames: names, IPAddresses: ips,
		NotBefore: now.Add(-backdate), NotAfter: now.Add(serverTTL), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, &key.PublicKey, service, nil)
	if err != nil {
		return err
	}
	k, err := encodeKey(key)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, serverFile+".tmp")
	if err := writeFile(tmp, slices.Concat(k, encodeCert(cert), encodeCert(service.cert))); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, serverFile))
}

func readServer(dir string) (*tls.Certificate, error) {
	b, err := os.ReadFile(filepath.Join(dir, serverFile)) //nolint:gosec // 目录来自配置，文件名是写死的
	if err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(b, b)
	if err != nil {
		return nil, fmt.Errorf("服务器证书 %s 读不出来：%w", serverFile, err)
	}
	return &c, nil
}

func hostsOf(c *x509.Certificate) []string {
	out := slices.Clone(c.DNSNames)
	for _, ip := range c.IPAddresses {
		out = append(out, ip.String())
	}
	return out
}

func loadCert(dir, name string) (*x509.Certificate, error) {
	b, err := os.ReadFile(filepath.Join(dir, name+".crt")) //nolint:gosec // 目录来自配置，文件名是写死的
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotInitialized
	}
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != certPEM {
		return nil, fmt.Errorf("%s.crt 不是 PEM 证书", name)
	}
	return x509.ParseCertificate(block.Bytes)
}

func loadPair(dir, name string) (*pair, error) {
	cert, err := loadCert(dir, name)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, name+".key")) //nolint:gosec // 目录来自配置，文件名是写死的
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != keyPEM {
		return nil, fmt.Errorf("%s.key 不是 PEM 私钥", name) // 不带文件内容
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s.key 读不出来", name)
	}
	key, ok := k.(*ecdsa.PrivateKey)
	if !ok || !key.PublicKey.Equal(cert.PublicKey) {
		return nil, fmt.Errorf("%s 的私钥和证书不是一对", name)
	}
	return &pair{cert: cert, key: key}, nil
}

func encodeCert(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: certPEM, Bytes: c.Raw})
}

func encodeKey(k *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: keyPEM, Bytes: der}), nil
}

// writeFile 写只有本账号能读的文件并落盘。
func writeFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // 同上
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	return errors.Join(werr, f.Sync(), f.Close())
}
