package sso

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

// 签名密钥（docs/api/sso.md「签名密钥」）：RSA 2048、RS256，私钥用主密钥加密存在 sso_keys。

const (
	signAlg = "RS256"
	keyBits = 2048
)

// zone 是密钥编号里的日期用的时区。
var zone = time.FixedZone("UTC+8", 8*3600)

type key struct {
	kid       string
	priv      *rsa.PrivateKey
	createdAt time.Time
	expiresAt time.Time // 只有旧密钥有：从 JWKS 删除的时间
}

// keys 返回还能验签的密钥，正在用的排第一；一把都没有时生成。每次都查库：在另一个进程里轮换了，这边马上用新的。
func (s *Service) keys(ctx context.Context) ([]*key, error) {
	rows, err := s.q.SSOKeys(ctx, nullTime(s.now()))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		if err := s.addKey(ctx, s.q, 1); err != nil {
			return nil, err
		}
		if rows, err = s.q.SSOKeys(ctx, nullTime(s.now())); err != nil {
			return nil, err
		}
	}
	list := make([]*key, len(rows))
	for i, r := range rows {
		if list[i], err = s.parse(r); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// parse 解开一把密钥；解开过的直接用。
func (s *Service) parse(r db.SsoKey) (*key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.parsed[r.Kid]
	if k == nil {
		der, err := s.Sealer.Open(keyAD(r.Kid), r.PrivateEnc)
		if err != nil {
			return nil, fmt.Errorf("解不开签名密钥 %s：%w", r.Kid, err)
		}
		v, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			return nil, fmt.Errorf("签名密钥 %s：%w", r.Kid, err)
		}
		priv, ok := v.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("签名密钥 %s 不是 RSA 密钥", r.Kid)
		}
		k = &key{kid: r.Kid, priv: priv}
		s.parsed[r.Kid] = k
	}
	return &key{kid: k.kid, priv: k.priv, createdAt: r.CreatedAt, expiresAt: r.ExpiresAt.Time}, nil
}

func keyAD(kid string) string { return "sso_key:" + kid }

// addKey 生成今天的第 n 把密钥。两个进程同时生成同一把时只有一个写得进去，另一个也用它的。
func (s *Service) addKey(ctx context.Context, q *db.Queries, n int) error {
	priv, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}
	now := s.now()
	kid := fmt.Sprintf("k-%s-%02d", now.In(zone).Format("20060102"), n)
	err = q.InsertSSOKey(ctx, db.InsertSSOKeyParams{Kid: kid, PrivateEnc: s.Sealer.Seal(keyAD(kid), der), CreatedAt: now})
	if mysql.DuplicateKey(err) != "" {
		return nil
	}
	return err
}

// jwks 是验签公钥。
func (s *Service) jwks(ctx context.Context) (*protocol.SSOJWKS, error) {
	list, err := s.keys(ctx)
	if err != nil {
		return nil, err
	}
	out := &protocol.SSOJWKS{}
	for _, k := range list {
		out.Keys = append(out.Keys, protocol.SSOJWK{Kty: "RSA", Use: "sig", Alg: signAlg, Kid: k.kid, N: b64(k.priv.N.Bytes()),
			E: b64(big.NewInt(int64(k.priv.E)).Bytes())})
	}
	return out, nil
}

// sign 用正在用的密钥签一个 JWT；typ 是头部的 typ。
func (s *Service) sign(ctx context.Context, typ string, claims any) (string, error) {
	list, err := s.keys(ctx)
	if err != nil {
		return "", err
	}
	k := list[0]
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64(fmt.Appendf(nil, `{"alg":%q,"kid":%q,"typ":%q}`, signAlg, k.kid, typ)) + "." + b64(body)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, k.priv, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return input + "." + b64(sig), nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }
