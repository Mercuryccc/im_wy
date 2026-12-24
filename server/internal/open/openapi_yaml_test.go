package open

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 只为写出 open/openapi.yaml 的一小段 YAML 输出，不引入 YAML 库：键按给的顺序，内容短的对象和列表写成一行。

type (
	kvPair struct {
		k string
		v any
	}
	object []kvPair // 按顺序输出的对象
	list   []any
)

const yamlWidth = 180 // 一行最多多少个字符，写不下就分行

// plainText 是不加引号也不会有歧义的文字。
var plainText = regexp.MustCompile(`^[A-Za-z$/][A-Za-z0-9_$/.{}-]*$`)

func scalar(v any) string {
	s, ok := v.(string)
	if !ok {
		return fmt.Sprint(v) // 数字和 true、false
	}
	if low := strings.ToLower(s); plainText.MatchString(s) && !strings.Contains("|true|false|null|yes|no|on|off|y|n|", "|"+low+"|") {
		return s
	}
	var b bytes.Buffer // JSON 的字符串写法在 YAML 里同样成立
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSpace(b.String())
}

// flow 写成一行：{a: 1, b: [x, y]}。
func flow(v any) string {
	var parts []string
	switch v := v.(type) {
	case object:
		for _, p := range v {
			parts = append(parts, inFlow(p.k)+": "+flow(p.v))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case list:
		for _, x := range v {
			parts = append(parts, flow(x))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return inFlow(v)
}

// inFlow 同 scalar，花括号在一行的写法里要加引号。
func inFlow(v any) string {
	if s := scalar(v); !strings.HasPrefix(s, `"`) && strings.ContainsAny(s, "{}") {
		return `"` + s + `"`
	} else {
		return s
	}
}

// writeYAML 从 indent 列开始写 v；对象的每个键一行，写得下的值放在同一行。
func writeYAML(b *strings.Builder, v any, indent int) {
	pad := strings.Repeat(" ", indent)
	put := func(head string, v any, deeper int) {
		if line := flow(v); reflect.ValueOf(v).Kind() != reflect.Slice || indent > 0 && utf8.RuneCountInString(pad+head+line) <= yamlWidth {
			if reflect.ValueOf(v).Kind() != reflect.Slice {
				line = scalar(v)
			}
			b.WriteString(pad + head + " " + line + "\n")
			return
		}
		b.WriteString(pad + head + "\n")
		writeYAML(b, v, indent+deeper)
	}
	switch v := v.(type) {
	case object:
		for _, p := range v {
			put(scalar(p.k)+":", p.v, 2)
		}
	case list:
		for _, x := range v {
			put("-", x, 2)
		}
	}
}
