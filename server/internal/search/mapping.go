package search

import (
	"strings"
	"unicode"
)

type obj = map[string]any

// family 是一类索引：消息按月分索引，其他的只有一个索引；都经别名 name 查询。
type family struct {
	name     string // 别名，也是索引名和模板名的开头
	monthly  bool
	mappings obj

	fields    []string // 查询的文字字段
	timeField string   // 时间筛选和排序的字段
	tieField  string   // 时间相同时的排序字段，不重复
}

// 索引名见 docs/api/http/monitor.md「全文搜索状态」。
var (
	messages = &family{name: "im-msg", monthly: true, fields: []string{"text"}, timeField: "created_at", tieField: "id", mappings: properties(obj{
		"id": keyword, "conv_id": long, "seq": long, "sender_kind": keyword, "sender_id": long,
		"created_at": date, "recalled": boolean, "text": text(""),
	})}
	// 聊天文件和文件库的文件用 scope 区分；at 是消息时间或最后修改时间，recalled 是撤回了或在回收站里，dirs 是所在的各级目录。
	// 文件正文最长 1 MB，取命中片段时现场重新分词太慢，所以把位置存进索引。
	files = &family{name: "im-file", fields: []string{"name", "text"}, timeField: "at", tieField: "file_id", mappings: properties(obj{
		"scope": keyword, "file_id": long, "conv_id": long, "msg_id": keyword, "seq": long, "sender_kind": keyword,
		"sender_id": long, "space_id": long, "dirs": long, "at": date, "recalled": boolean, "name": text(""), "text": text("offsets"),
	})}
	// readers 是接收人和发布人的用户 ID。
	notices = &family{name: "im-notice", fields: []string{"title", "text"}, timeField: "at", tieField: "notice_id", mappings: properties(obj{
		"notice_id": long, "at": date, "recalled": boolean, "readers": long, "title": text(""), "text": text("offsets"),
	})}
	// 人员不多，没有时间字段：不用来筛选和预热。
	people = &family{name: "im-user", fields: []string{"name", "depts"}, mappings: properties(obj{
		"id": long, "username": keyword, "name": text(""), "pinyin": keyword, "initials": keyword, "depts": text(""), "dept_ids": long,
	})}
	families = []*family{messages, files, notices, people, kb}
)

var (
	keyword = obj{"type": "keyword"}
	long    = obj{"type": "long"}
	date    = obj{"type": "date"}
	boolean = obj{"type": "boolean"}
)

// text 是可搜索的文字：建索引用 ik_max_word，查询用 ik_smart；ngram 子字段是一元加二元，单字和词典里没有的词靠它搜到
// （docs/verification「搜索、异步任务与并发」：只用二元时单字大多搜不到）。
func text(indexOptions string) obj {
	ngram := obj{"type": "text", "analyzer": "gram"}
	f := obj{"type": "text", "analyzer": "ik_max_word", "search_analyzer": "ik_smart", "fields": obj{"ngram": ngram}}
	if indexOptions != "" {
		f["index_options"], ngram["index_options"] = indexOptions, indexOptions
	}
	return f
}

func properties(p obj) obj { return obj{"dynamic": "strict", "properties": p} }

// settings 是索引设置：1 个主分片、0 个副本。refresh_interval 必须明写：不写时 30 秒没人搜的索引会停止刷新，
// 新消息要等下一次搜索才开始可见。
func settings(refresh string) obj {
	return obj{
		"number_of_shards": 1, "number_of_replicas": 0, "refresh_interval": refresh,
		"analysis": obj{
			"tokenizer": obj{"gram": obj{"type": "ngram", "min_gram": 1, "max_gram": 2, "token_chars": []string{"letter", "digit"}}},
			"filter":    obj{"kb_stop": obj{"type": "stop", "stopwords": kbStop}},
			"analyzer": obj{
				"gram": obj{"type": "custom", "tokenizer": "gram", "filter": []string{"lowercase"}},
				"kb":   obj{"type": "custom", "tokenizer": "ik_max_word", "filter": []string{"lowercase", "kb_stop"}},
			},
		},
	}
}

const refreshInterval = "1s"

// template 是一类索引的模板。allow_auto_create 为 false：写到刚删掉的旧索引时报错重试，而不是悄悄建出一个没有别名的索引。
func (f *family) template(prefix string) obj {
	return obj{
		"index_patterns": []string{prefix + f.name + "-*"}, "priority": 200, "allow_auto_create": false,
		"template": obj{"settings": settings(refreshInterval), "mappings": f.mappings},
	}
}

// clean 去掉原文里本来就有的高亮标记字符（U+E000、U+E001），免得和命中标记混淆。
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\uE000' || r == '\uE001' {
			return -1
		}
		return r
	}, s)
}

// plain 用在消息和文件的正文上：在 clean 以外，把 keep 以外的控制字符换成空格。它们搜不到，编码成 JSON 却要占 6 个字节。
func plain(s, keep string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !strings.ContainsRune(keep, r) {
			return ' '
		}
		return r
	}, clean(s))
}
