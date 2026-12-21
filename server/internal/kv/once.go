package kv

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"
)

// 一次性码：授权码、CAS 票据、工作台一次性登录码、浏览器下载票据等（技术设计「统一认证」：5 分钟有效、只能用一次）。
// 写入时带过期时间，取用即删除，第二次取用失败。
//
// 键：otc:{用途}:{码的 SHA-256}，值是码对应的内容（由调用方序列化）。Redis 里不存码的原文。

// ErrCodeExists 是写入的一次性码已存在（随机生成的码几乎不会撞上）。
var ErrCodeExists = errors.New("kv: 一次性码已存在")

// NewCode 返回 32 字节随机数的 base64url 编码（43 个字符）。
func NewCode() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read 不会返回错误
	return base64.RawURLEncoding.EncodeToString(b)
}

func onceKey(kind, code string) string {
	sum := sha256.Sum256([]byte(code))
	return "otc:" + kind + ":" + hex.EncodeToString(sum[:])
}

// PutOnce 保存一次性码 code 对应的 value，ttl 后过期。kind 是用途，如 oidc_code、cas_ticket、workbench、download。
func (c *Client) PutOnce(ctx context.Context, kind, code, value string, ttl time.Duration) error {
	ok, err := c.SetNX(ctx, onceKey(kind, code), value, ttl)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCodeExists
	}
	return nil
}

// TakeOnce 取出一次性码对应的内容并删除；码不存在、已过期或已被取用时 ok 为 false。
func (c *Client) TakeOnce(ctx context.Context, kind, code string) (value string, ok bool, err error) {
	return c.GetDel(ctx, onceKey(kind, code))
}
