package im

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"regexp"
	"time"
)

// MsgID 是消息 ID：发送端生成的 UUIDv7，库里存 BINARY(16)，协议里是小写带连字符的字符串。
type MsgID [16]byte

var msgIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// ParseMsgID 解析协议里的消息 ID；不是小写的 UUIDv7 时返回 false。
func ParseMsgID(s string) (MsgID, bool) {
	var id MsgID
	if !msgIDPattern.MatchString(s) {
		return id, false
	}
	b, err := hex.DecodeString(s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:36])
	if err != nil {
		return id, false
	}
	copy(id[:], b)
	return id, true
}

// NewMsgID 生成服务端写入的消息（system 事件）的 ID：UUIDv7，前 48 位是毫秒时间，其余随机。
func NewMsgID(now time.Time) MsgID {
	var id MsgID
	_, _ = rand.Read(id[6:])                                                                       // crypto/rand.Read 不会失败
	binary.BigEndian.PutUint64(id[:8], uint64(now.UnixMilli())<<16|uint64(id[6])<<8|uint64(id[7])) //nolint:gosec // 毫秒时间不会是负数
	id[6] = id[6]&0x0f | 0x70
	id[8] = id[8]&0x3f | 0x80
	return id
}

func (id MsgID) String() string {
	h := hex.EncodeToString(id[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
