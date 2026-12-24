package audit

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// viewTTL 内同一人用同样的条件翻页，不重复写查看日志。
const viewTTL = 10 * time.Minute

// NewView 报告查看列表的这次请求要不要写日志：第一页总是写；翻页时，近期没有同一人、同样条件的记录也要写，
// 不然直接从第 2 页查起就不留痕迹。filter 是筛选条件，不含页码和游标。kv 为空或 Redis 不可用时照写。
func NewView(ctx context.Context, kv KV, first bool, userID int64, action string, filter any) bool {
	if kv == nil {
		return true
	}
	raw, err := canonical(filter)
	if err != nil {
		return true
	}
	sum := sha256.Sum256(raw)
	key := fmt.Sprintf("audit:view:%d:%s:%x", userID, action, sum[:16])
	if first {
		_ = kv.Set(ctx, key, "1", viewTTL) // 从最近一次写日志算起；没设上只会多记一条
		return true
	}
	fresh, err := kv.SetNX(ctx, key, "1", viewTTL)
	return fresh || err != nil
}

// Cursor 把一条日志的位置编码成游标，接着它往更早的查。
func Cursor(at time.Time, id int64) string {
	raw, _ := json.Marshal(position{At: at.UnixMilli(), ID: id}) // 两个整数，不会失败
	return base64.RawURLEncoding.EncodeToString(raw)
}

// ParseCursor 解开 Cursor 的结果；空的是第一页，给最大的位置。不是 Cursor 编的返回 false。
func ParseCursor(cursor string) (time.Time, int64, bool) {
	if cursor == "" {
		return maxTime, math.MaxInt64, true
	}
	var p position
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || json.Unmarshal(raw, &p) != nil || p.ID < 1 {
		return time.Time{}, 0, false
	}
	return time.UnixMilli(p.At).UTC(), p.ID, true
}
