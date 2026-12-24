package audit

import (
	"encoding/json"
	"reflect"
)

// Changes 是改设置的日志里 detail.changes 的内容：{字段: [旧值, 新值]}，只列有变化的；嵌套对象的字段写成“a.b”。
func Changes(before, after any) map[string]any {
	a, b := flatten("", before, map[string]any{}), flatten("", after, map[string]any{})
	out := map[string]any{}
	for k, v := range b {
		if !reflect.DeepEqual(a[k], v) {
			out[k] = []any{a[k], v}
		}
	}
	for k, v := range a {
		if _, ok := b[k]; !ok {
			out[k] = []any{v, nil}
		}
	}
	return out
}

// flatten 把 v 的 JSON 字段展开进 out。
func flatten(prefix string, v any, out map[string]any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		raw, _ := json.Marshal(v) // 都是协议结构，不会出错
		_ = json.Unmarshal(raw, &m)
	}
	for k, x := range m {
		if sub, ok := x.(map[string]any); ok {
			flatten(prefix+k+".", sub, out)
		} else {
			out[prefix+k] = x
		}
	}
	return out
}
