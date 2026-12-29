// Package signedmsg 解析降级消息的签名原文（docs/api/offline.md「签名格式」）。
//
// 同一份原文，客户端（JS）和服务端（Go）必须读出一样的内容，否则签名有效的一条消息，直连收到的人和
// 存档里看到的会不同：Go 的 json 不分大小写、重复的键后一个算数，也不管多余的键。所以这里只收没有歧义的写法，
// 规则和客户端的 web/packages/core/src/p2p/message.ts 一致。只有长度不同：直连接收方另外不收超过紧凑写法 2 倍长的，
// 这里不查，两端读出来的内容一样，只是直连不收、恢复后照样存档。
package signedmsg

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"im/server/internal/protocol"
)

// MaxRaw 是原文最长的字节数。
const MaxRaw = 64 << 10

// 每一层认得的键；以后要加字段，先升 protocol.OfflineSignedVersion。
var (
	topKeys     = []string{"v", "id", "conv_id", "sender_id", "device_id", "cert_serial", "kind", "content", "hlc"}
	contentKeys = map[string][]string{
		protocol.MsgKindText:  {"text", "mentions", "mention_all", "quote"},
		protocol.MsgKindImage: {"file", "width", "height", "quote"},
		protocol.MsgKindFile:  {"file", "quote"},
	}
	fileKeys  = []string{"name", "size", "mime", "sha256"}
	quoteKeys = []string{"msg_id", "sender_id"}
)

// Parse 解析原文。长度、编码、JSON 或写法不合规时 ok 为 false；各字段的值由调用方检查。
func Parse(raw []byte) (m protocol.OfflineSignedMessage, ok bool) {
	if len(raw) > MaxRaw || !utf8.Valid(raw) || json.Unmarshal(raw, &m) != nil {
		return protocol.OfflineSignedMessage{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !strict(dec, "", map[string][]string{"": topKeys, "content": contentKeys[m.Kind], "content.file": fileKeys, "content.quote": quoteKeys}) {
		return protocol.OfflineSignedMessage{}, false
	}
	return m, true
}

// strict 读一个值，检查里面的写法。path 是到这个值的键，keys 是各处的对象认得的键；JSON 本身已经检查过。
func strict(dec *json.Decoder, path string, keys map[string][]string) bool {
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	switch v := tok.(type) {
	case nil: // null 在 Go 里等于没有这个字段，在 JS 里不是
		return false
	case json.Number: // 5.0、5e0 在 JS 里是整数，在 Go 里不是
		return !strings.ContainsAny(v.String(), ".eE")
	case json.Delim:
		var seen []string
		for dec.More() {
			at := path + "[]"
			if v == '{' {
				k, _ := dec.Token()
				name, _ := k.(string)
				if !slices.Contains(keys[path], name) || slices.Contains(seen, name) {
					return false
				}
				seen = append(seen, name)
				at = strings.TrimPrefix(path+"."+name, ".")
			}
			if !strict(dec, at, keys) {
				return false
			}
		}
		_, err = dec.Token() // 右括号
		return err == nil
	}
	return true
}
