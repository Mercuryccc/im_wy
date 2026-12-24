package open

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 应用访问令牌（docs/api/open.md「POST /open/v1/auth/token」）：oat_ 加 32 字节随机数，库里只存 SHA-256，所以主备切换后仍有效。

const (
	tokenPrefix  = "oat_"
	tokenOverlap = 5 * time.Minute // 换了新令牌以后，以前的最多再用多久
)

func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// tokenApp 返回令牌对应的应用；令牌不对或过期时为 0。
func (s *Service) tokenApp(ctx context.Context, token string) (int64, error) {
	id, err := s.q.AppOfToken(ctx, db.AppOfTokenParams{TokenHash: tokenHash(token), ExpiresAt: s.Now()})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// issueToken 核对凭证，签发新的访问令牌。
func (s *Service) issueToken(x *call) (int, any, error) {
	var req protocol.OpenTokenRequest
	if err := x.bind(&req); err != nil {
		return 0, nil, err
	}
	if req.AppID == "" || req.AppSecret == "" {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "app_id 和 app_secret 都必填", nil)
	}
	bad := fail(http.StatusUnauthorized, protocol.CodeOpenInvalidCredentials, "app_id 或 app_secret 不对，或旧凭证已过期", nil)
	r, err := s.secrets(x.ctx, req.AppID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, bad
	} else if err != nil {
		return 0, nil, err
	}
	if err := s.load(x, r.ID); err != nil {
		return 0, nil, err
	}
	ok, err := s.secretOK(req.AppID, req.AppSecret, r)
	if err != nil {
		return 0, nil, err
	}
	if !ok {
		return 0, nil, bad
	}
	if err := s.admit(x, ""); err != nil {
		return 0, nil, err
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token := tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	if err := s.saveToken(x.ctx, r.ID, token); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, protocol.OpenTokenResponse{AccessToken: token, TokenType: "Bearer", ExpiresIn: int(tokenTTL / time.Second)}, nil
}

// secrets 按 app_id 取应用的凭证，没有时返回 sql.ErrNoRows。app_id 列是 ASCII 的，拿别的字符去比 MySQL 会报错。
func (s *Service) secrets(ctx context.Context, appID string) (db.AppSecretsRow, error) {
	if strings.ContainsFunc(appID, func(r rune) bool { return r > unicode.MaxASCII }) {
		return db.AppSecretsRow{}, sql.ErrNoRows
	}
	return s.q.AppSecrets(ctx, appID)
}

// secretOK 核对凭证：现在的，或轮换后还没失效的旧凭证。
func (s *Service) secretOK(appID, secret string, r db.AppSecretsRow) (bool, error) {
	sealed := [][]byte{r.SecretEnc}
	if r.OldSecretEnc.Valid && r.OldSecretExpiresAt.Valid && s.Now().Before(r.OldSecretExpiresAt.Time) {
		sealed = append(sealed, []byte(r.OldSecretEnc.String))
	}
	for _, enc := range sealed {
		plain, err := s.Sealer.Open("app_secret:"+appID, enc)
		if err != nil {
			return false, fmt.Errorf("解不开应用 %s 的凭证：%w", appID, err)
		}
		if subtle.ConstantTimeCompare(plain, []byte(secret)) == 1 {
			return true, nil
		}
	}
	return false, nil
}

// saveToken 存新令牌，以前的最多再用 5 分钟，过期的顺便删掉。锁住应用：同时换几个令牌时，后换的也要缩短先换的。
func (s *Service) saveToken(ctx context.Context, appID int64, token string) error {
	now := s.now()
	return s.inApp(ctx, appID, func(t *Service) error {
		return errors.Join(
			t.q.DeleteAppTokens(ctx, db.DeleteAppTokensParams{AppID: appID, Before: now}),
			t.q.ShortenAppTokens(ctx, db.ShortenAppTokensParams{ExpiresAt: now.Add(tokenOverlap), AppID: appID}),
			t.q.InsertAppToken(ctx, db.InsertAppTokenParams{TokenHash: tokenHash(token), AppID: appID, ExpiresAt: now.Add(tokenTTL)}))
	})
}
