package search

import (
	"strings"
	"unicode"

	"im/server/internal/file"
)

// chunk 是一个片段。
type chunk struct {
	Page int    `json:"page,omitempty"` // 从 1 开始；没有页码的（文本文件）为 0
	Text string `json:"text"`
}

const (
	chunkSize    = 500 // 每段大约这么多字
	chunkSlack   = 100 // 最后这么多字里有句子结尾的，在那里断开
	chunkOverlap = 50
	chunksMax    = 10000 // Elasticsearch 一份文档里 nested 的默认上限
)

// split 把正文切成片段，不跨页。sheet 表示是表格。
func split(text string, sheet bool) []chunk {
	var out []chunk
	paged := strings.ContainsRune(text, file.PageEnd)
	for i, page := range strings.Split(text, string(file.PageEnd)) {
		for r := []rune(squeeze(page, paged, sheet)); len(r) > 0 && len(out) < chunksMax; {
			n := cutAt(r)
			c := chunk{Text: strings.TrimSpace(string(r[:n]))}
			if paged {
				c.Page = i + 1
			}
			out = append(out, c)
			if n == len(r) {
				break
			}
			r = r[n-chunkOverlap:]
		}
	}
	return out
}

func cutAt(r []rune) int {
	if len(r) <= chunkSize {
		return len(r)
	}
	for n := chunkSize; n > chunkSize-chunkSlack; n-- {
		if strings.ContainsRune("。！？；\n", r[n-1]) {
			return n
		}
	}
	return chunkSize
}

// squeeze 合并一页里的空白。PDF 每换一行、换一次字体都有一个换行：挨着中文的去掉，免得把词断开；表格的格子之间也只有换行，换成空格。
func squeeze(s string, paged, sheet bool) string {
	wide := func(r rune) bool { return r >= 0x2E80 }
	var b strings.Builder
	var prev, gap rune
	for _, r := range s {
		if unicode.IsSpace(r) {
			if r == '\n' || gap == 0 {
				gap = r
			}
			continue
		}
		switch {
		case gap == 0 || prev == 0:
		case gap != '\n' || paged && (sheet || !wide(prev) && !wide(r)):
			b.WriteByte(' ')
		case !paged:
			b.WriteByte('\n')
		}
		b.WriteRune(r)
		prev, gap = r, 0
	}
	return b.String()
}
