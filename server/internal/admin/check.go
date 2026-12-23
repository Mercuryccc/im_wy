package admin

import "time"

// 请求字段的格式检查：不合格时把原因写进 fields，取值见 docs/api/README.md「错误」。

// checkDate 检查 YYYY-MM-DD；空表示不填。
func checkDate(fields map[string]string, key, v string) {
	if v == "" {
		return
	}
	if _, err := time.Parse(time.DateOnly, v); err != nil {
		fields[key] = "invalid"
	}
}
