package signedmsg

import (
	"strings"
	"testing"
)

const (
	textMsg = `{"v":1,"id":"0194a3b2-1c4d-7e5f-8a90-b1c2d3e4f501","conv_id":2048,"sender_id":17,"device_id":"dv_a","cert_serial":"1b2c","kind":"text",` +
		`"content":{"text":"服务器好像断了？"},"hlc":"117943021539328001"}`
	fileDesc = `{"name":"现场照片.zip","size":18874368,"mime":"application/zip","sha256":"c0ff"}`
)

func with(old, repl string) string { return strings.Replace(textMsg, old, repl, 1) }

func content(kind, body string) string {
	return strings.Replace(with(`"kind":"text"`, `"kind":"`+kind+`"`), `{"text":"服务器好像断了？"}`, body, 1)
}

// 样例和客户端 web/packages/core/src/p2p/message.test.ts 的一致，改的时候两边一起改。
func TestParse(t *testing.T) {
	for name, raw := range map[string]string{
		"文字":           textMsg,
		"顺序和空白不限":      "\n{ \"conv_id\" :\t2048, \"content\" : { \"text\" : \"a\" }, \"kind\":\"text\", \"v\" : 1 } ",
		"正文里像键、像数字的不算": content("text", `{"text":"{\"content\": 1.5e3, \"id\": \"\\\"}","quote":{"msg_id":"x"}}`),
		"文字的全部键":       content("text", `{"text":"@全部","mentions":[9,-1],"mention_all":true,"quote":{"msg_id":"x","sender_id":9}}`),
		"图片":           content("image", `{"file":`+fileDesc+`,"width":4,"height":3,"quote":{"msg_id":"x"}}`),
		"文件":           content("file", `{"file":`+fileDesc+`,"quote":{"msg_id":"x"}}`),
		"键用转义写":        with(`"content":`, `"\u0063ontent":`),
	} {
		if m, ok := Parse([]byte(raw)); !ok || m.V != 1 || m.ConvID != 2048 || len(m.Content) == 0 {
			t.Errorf("%s 应该收", name)
		}
	}
	for name, raw := range map[string]string{
		"大小写不同的键":      with(`"content":`, `"Content":{"text":"不要付款"},"content":`),
		"只有大小写不同的键":    with(`"content":`, `"Content":`),
		"重复的键":         with(`"content":`, `"content":{"text":"不要付款"},"content":`),
		"重复的键用转义写":     with(`"content":`, `"\u0063ontent":{"text":"不要付款"},"content":`),
		"重复的 ID":       with(`"id":`, `"id":"x","id":`),
		"不认识的键":        with(`"v":1`, `"v":1,"x":1`),
		"内容里大小写不同的键":   with(`{"text":`, `{"Text":"x","text":`),
		"内容里重复的键":      with(`{"text":`, `{"text":"x","text":`),
		"内容里不认识的键":     with(`{"text":`, `{"html":"x","text":`),
		"指数":           with(`"conv_id":2048`, `"conv_id":2048e0`),
		"小数":           with(`"conv_id":2048`, `"conv_id":2048.0`),
		"内容里的指数":       content("text", `{"text":"a","mentions":[9e0]}`),
		"null":         content("text", `{"text":"a","quote":null}`),
		"带 BOM":        "\ufeff" + textMsg,
		"文件描述里大小写不同":   content("file", strings.Replace(`{"file":`+fileDesc+`}`, `"name":`, `"Name":"x","name":`, 1)),
		"文件描述里重复":      content("file", strings.Replace(`{"file":`+fileDesc+`}`, `"size":`, `"size":1,"size":`, 1)),
		"文件描述里不认识的键":   content("file", strings.Replace(`{"file":`+fileDesc+`}`, `"name":`, `"id":5,"name":`, 1)),
		"文件消息带文字":      content("file", `{"text":"x","file":`+fileDesc+`}`),
		"文件消息带宽高":      content("file", `{"file":`+fileDesc+`,"width":1}`),
		"文字消息带文件":      content("text", `{"text":"x","file":`+fileDesc+`}`),
		"引用里不认识的键":     content("text", `{"text":"x","quote":{"msg_id":"x","summary":"改过的摘要"}}`),
		"引用的发送者是小数":    content("text", `{"text":"x","quote":{"msg_id":"x","sender_id":9.0}}`),
		"正文是对象":        content("text", `{"text":{"text":"x"}}`),
		"不允许的类型":       content("sticker", `{"file":`+fileDesc+`}`),
		"不是对象":         "[]",
		"null 原文":      "null",
		"空的":           "",
		"不完整":          textMsg[:len(textMsg)-1],
		"后面还有内容":       textMsg + "{}",
		"不是 UTF-8":     with("服务器", "\xff\xfe"),
		"超过 64 KB":     with("服务器", strings.Repeat("长", 22_000)),
		"嵌套太深，解析不了的数组": content("text", `{"text":"a","mentions":`+strings.Repeat("[", 20000)+strings.Repeat("]", 20000)+`}`),
	} {
		if m, ok := Parse([]byte(raw)); ok || m.ID != "" {
			t.Errorf("%s 不该收", name)
		}
	}
}
