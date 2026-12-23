package search

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"im/server/internal/org"
)

// DictPath 是扩展词典的地址。
const DictPath = "/ik/words.txt"

const (
	wordMin = 2 // 一个字的词没有意义，ngram 已经覆盖
	wordMax = 20
)

// Dict 是给 IK 分词插件拉取的扩展词典（技术设计「全文搜索」）：每行一个词，是部门名称和人员姓名。
// 插件每分钟来看一次 ETag，变了才重新取，所以组织数据改了以后一两分钟内生效，不用重启 Elasticsearch；
// 新词只影响之后写入的文档和之后的查询，以前的文档靠 ngram 子字段仍搜得到。
//
// 词典里有全部人员的姓名，只能监听在容器内网的地址上，不能放进对外的端口。
type Dict struct{ Org Directory }

func (d Dict) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != DictPath || r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	snap, err := d.Org.Snapshot(r.Context())
	if err != nil { // 插件取不到时继续用上一次的词典
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	body := []byte(strings.Join(dictWords(snap), "\n") + "\n")
	sum := sha256.Sum256(body)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

// dictWords 是词典里的词，不重复，按顺序排好（内容不变时 ETag 也不变）。
func dictWords(snap *org.Snapshot) []string {
	words := snap.DeptNames()
	for _, p := range snap.People() {
		words = append(words, p.Name) // 含已停用的：以前的消息里会提到
	}
	out := words[:0]
	for _, w := range words {
		w = strings.ToLower(strings.TrimSpace(w))
		n := utf8.RuneCountInString(w)
		// 带空格、括号等的不会被当成一个词，放进去没有用
		if n < wordMin || n > wordMax || strings.ContainsFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			continue
		}
		out = append(out, w)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
