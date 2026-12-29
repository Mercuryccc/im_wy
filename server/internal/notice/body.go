// Package notice 是公告（docs/api/http/notices.md）：草稿、发布、接收人、已读和“已阅”、阅读统计、提醒未读、撤回。
package notice

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
)

const summaryLen = 100 // 摘要的字数

// bodyPolicy 是正文白名单（notices.md「正文」），和前端 web/apps/client/src/notices/body.ts 一致，改了要两边一起改。
// 属性值的范围也相同：前端会丢掉范围外的值。
var bodyPolicy = newBodyPolicy()

func newBodyPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "strong", "b", "em", "i", "u", "s", "h2", "h3", "h4", "ul", "ol", "li", "blockquote",
		"table", "thead", "tbody", "tr", "th", "td")
	p.AllowAttrs("start").Matching(regexp.MustCompile(`^(\d{1,5}|100000)$`)).OnElements("ol")
	p.AllowAttrs("colspan").Matching(regexp.MustCompile(`^([2-9]|[1-9]\d|100)$`)).OnElements("th", "td")
	p.AllowAttrs("rowspan").Matching(regexp.MustCompile(`^([2-9]|[1-9]\d{1,2}|1000)$`)).OnElements("th", "td")
	p.AllowAttrs("href").OnElements("a") // 链接不合法的 a 连标签一起去掉，留下文字
	p.RequireParseableURLs(true)
	hasHost := func(u *url.URL) bool { return u.Host != "" }
	p.AllowURLSchemeWithCustomPolicy("http", hasHost)
	p.AllowURLSchemeWithCustomPolicy("https", hasHost)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.RequireNoReferrerOnLinks(true)
	// script、style、iframe、object、noscript、title 等默认就连内容一起去掉。
	p.SkipElementsContent("template", "svg", "math", "head")
	return p
}

var tags = regexp.MustCompile(`<[^>]*>`)

// cleanBody 按白名单净化正文，返回净化后的 HTML 和它的纯文本（去掉标签、合并空白）。
func cleanBody(in string) (body, plain string) {
	body = strings.TrimSpace(bodyPolicy.Sanitize(in))
	if utf8.RuneCountInString(body) <= maxBody { // 更长的由 check 退回，不用再改表格：改表格要解析整篇
		body = limitTables(body)
	}
	return body, plainText(body, "")
}

// plainText 去掉净化过的正文里的标签（换成 sep），合并空白。净化后属性值里没有未转义的 >。
func plainText(body, sep string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(body, sep))), " ")
}

var inlineTags = regexp.MustCompile(`</?(?:a|b|em|i|s|strong|u)(?:\s[^>]*)?>`)

// Text 是净化过的正文的纯文本，建搜索索引用：段落、单元格之间隔一个空格，加粗、链接等不隔开。
func Text(body string) string { return plainText(inlineTags.ReplaceAllString(body, ""), " ") }

// summaryOf 是纯文本的前 100 字。
func summaryOf(plain string) string {
	if r := []rune(plain); len(r) > summaryLen {
		return string(r[:summaryLen])
	}
	return plain
}
