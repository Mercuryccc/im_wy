package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

// 令牌与设备 ID（docs/api/http/auth.md「令牌与终端」）：都是随机串，客户端不解析；库里只存令牌的 SHA-256。
//
//	访问令牌  at_<32 字节随机数>
//	刷新令牌  rt_<会话 ID，16 字节>.<32 字节随机数>   会话 ID 用来找到会话；库里存后半段的哈希，
//	                                                     找到会话但哈希对不上，就是已换发过的旧令牌又出现了
//	设备 ID   dv_<16 字节随机数>
//
// 随机数都用 base64url 编码、不带填充。随机数有 256 位，直接存 SHA-256 足够，不需要加盐或慢哈希。

const (
	accessPrefix  = "at_"
	refreshPrefix = "rt_"
	devicePrefix  = "dv_"
	secretLen     = 32
	sessionIDLen  = 16
)

var b64 = base64.RawURLEncoding

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand 不可用：" + err.Error()) // Go 1.24 起 rand.Read 不会返回错误
	}
	return b
}

func sha(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

// newAccessToken 返回新的访问令牌和它的哈希。
func newAccessToken() (token string, hash []byte) {
	token = accessPrefix + b64.EncodeToString(randomBytes(secretLen))
	return token, sha([]byte(token))
}

// accessHash 返回访问令牌的哈希；格式不对时返回 nil。
func accessHash(token string) []byte {
	if !strings.HasPrefix(token, accessPrefix) || len(token) > 128 {
		return nil
	}
	return sha([]byte(token))
}

// newRefreshToken 返回会话的新刷新令牌和库里要存的哈希。
func newRefreshToken(sessionID []byte) (token string, hash []byte) {
	secret := randomBytes(secretLen)
	return refreshPrefix + b64.EncodeToString(sessionID) + "." + b64.EncodeToString(secret), sha(secret)
}

// parseRefreshToken 从刷新令牌里取出会话 ID 和随机数部分的哈希；格式不对时 ok 为 false。
func parseRefreshToken(token string) (sessionID, hash []byte, ok bool) {
	rest, found := strings.CutPrefix(token, refreshPrefix)
	if !found {
		return nil, nil, false
	}
	idPart, secretPart, found := strings.Cut(rest, ".")
	if !found {
		return nil, nil, false
	}
	id, err := b64.DecodeString(idPart)
	if err != nil || len(id) != sessionIDLen {
		return nil, nil, false
	}
	secret, err := b64.DecodeString(secretPart)
	if err != nil || len(secret) != secretLen {
		return nil, nil, false
	}
	return id, sha(secret), true
}

func newSessionID() []byte { return randomBytes(sessionIDLen) }

func newDeviceID() string { return devicePrefix + b64.EncodeToString(randomBytes(16)) }
