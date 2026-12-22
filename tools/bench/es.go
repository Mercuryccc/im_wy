package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ES 是 Elasticsearch 的最小客户端：直接用 HTTP 调。
type ES struct {
	url, password string
	http          *http.Client
}

// newES 从环境变量取地址和 elastic 用户的口令；口令不打印。
func newES() *ES {
	url := os.Getenv("IM_BENCH_ES_URL")
	if url == "" {
		url = "http://127.0.0.1:9200"
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 64
	return &ES{url: strings.TrimRight(url, "/"), password: os.Getenv("IM_BENCH_ES_PASSWORD"),
		http: &http.Client{Timeout: 5 * time.Minute, Transport: tr}}
}

// statusError 是 Elasticsearch 返回的失败响应。
type statusError struct {
	status int
	msg    string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("Elasticsearch 返回 %d：%s", e.status, e.msg)
}

func isStatus(err error, status int) bool {
	var se *statusError
	return errors.As(err, &se) && se.status == status
}

// do 发一个请求，把 JSON 响应解析到 out（可为 nil）。body 是 []byte 时按 NDJSON 原样发，其余序列化成 JSON。
func (e *ES) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	typ := "application/json"
	switch b := body.(type) {
	case nil:
	case []byte:
		rd, typ = bytes.NewReader(b), "application/x-ndjson"
	default:
		data, err := json.Marshal(b)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.url+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", typ)
	if e.password != "" {
		req.SetBasicAuth("elastic", e.password)
	}
	resp, err := e.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &statusError{resp.StatusCode, string(data[:min(len(data), 500)])}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// 索引名带 bench- 前缀，不会碰到正式的 messages-*、files。
const (
	messagesAlias = "bench-messages"
	filesIndex    = "bench-files"
	stateIndex    = "bench-state"
	liveIndex     = "bench-messages-live" // 查询时边查边写的新消息
)

// messageIndex 是消息所在的按月索引。
func messageIndex(d Doc) string {
	return messagesAlias + "-" + time.UnixMilli(d.CreatedAt).UTC().Format("2006.01")
}

type obj = map[string]any

// settings 是索引设置（技术设计「索引与一致性」）：1 个主分片、0 副本；正文用 ik_max_word 建索引、ik_smart 查询，
// 另有 n 元子字段。refresh_interval 必须明写：不写时 30 秒没人搜的索引会停止刷新，新消息要等下一次搜索才开始可见。
func settings(minGram int, refresh string) obj {
	return obj{
		"number_of_shards": 1, "number_of_replicas": 0, "refresh_interval": refresh,
		"analysis": obj{
			"tokenizer": obj{"gram": obj{"type": "ngram", "min_gram": minGram, "max_gram": 2, "token_chars": []string{"letter", "digit"}}},
			"analyzer":  obj{"gram": obj{"type": "custom", "tokenizer": "gram", "filter": []string{"lowercase"}}},
		},
	}
}

// mappings 是字段。indexOptions 非空时用于正文：文件正文很长，search 模块把位置存进索引（offsets），取命中片段时不用重新分词。
func mappings(indexOptions string) obj {
	text := obj{"type": "text", "analyzer": "ik_max_word", "search_analyzer": "ik_smart",
		"fields": obj{"ngram": obj{"type": "text", "analyzer": "gram"}}}
	if indexOptions != "" {
		text["index_options"], text["fields"].(obj)["ngram"].(obj)["index_options"] = indexOptions, indexOptions
	}
	return obj{"dynamic": "strict", "properties": obj{
		"id": obj{"type": "keyword"}, "conv_id": obj{"type": "long"}, "seq": obj{"type": "long"}, "sender_id": obj{"type": "long"},
		"created_at": obj{"type": "date"}, "recalled": obj{"type": "boolean"}, "name": text, "text": text,
	}}
}

// createIndexes 建消息索引模板、文件索引和进度索引；已存在的文件索引不动。
func (e *ES) createIndexes(ctx context.Context, minGram int) error {
	tpl := obj{"index_patterns": []string{messagesAlias + "-*"}, "template": obj{
		"settings": settings(minGram, "-1"), "mappings": mappings(""), "aliases": obj{messagesAlias: obj{}}}}
	if err := e.do(ctx, "PUT", "/_index_template/"+messagesAlias, tpl, nil); err != nil {
		return err
	}
	return e.do(ctx, "PUT", "/"+filesIndex, obj{"settings": settings(minGram, "-1"), "mappings": mappings("offsets")}, nil)
}

// reset 删掉本工具建的全部索引和模板。
func (e *ES) reset(ctx context.Context) error {
	var list []struct{ Index string }
	if err := e.do(ctx, "GET", "/_cat/indices/bench-*?format=json&h=index", nil, &list); err != nil {
		return err
	}
	for _, i := range list {
		if err := e.do(ctx, "DELETE", "/"+i.Index, nil, nil); err != nil {
			return err
		}
	}
	err := e.do(ctx, "DELETE", "/_index_template/"+messagesAlias, nil, nil)
	if isStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

// bulk 写一批文档；同一 ID 重复写只是覆盖，所以整批重试是安全的。繁忙（429、503）时等一会儿重试。
func (e *ES) bulk(ctx context.Context, body []byte) error {
	for wait := time.Second; ; wait *= 2 {
		var res struct {
			Errors bool
			Items  []map[string]struct {
				Status int
				Error  json.RawMessage
			}
		}
		err := e.do(ctx, "POST", "/_bulk?filter_path=errors,items.*.status,items.*.error", body, &res)
		busy := isStatus(err, http.StatusTooManyRequests) || isStatus(err, http.StatusServiceUnavailable)
		if err != nil && !busy {
			return err
		}
		if err == nil && !res.Errors {
			return nil
		}
		for _, item := range res.Items {
			for _, r := range item {
				if r.Status == http.StatusTooManyRequests {
					busy = true
				} else if r.Status >= 300 {
					return fmt.Errorf("写入失败（%d）：%s", r.Status, r.Error)
				}
			}
		}
		if wait > 30*time.Second {
			return errors.New("elasticsearch 一直繁忙，放弃")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// appendDoc 往 bulk 请求体里加一条。
func appendDoc(buf *bytes.Buffer, index string, d Doc) {
	fmt.Fprintf(buf, `{"index":{"_index":%q,"_id":%q}}`+"\n", index, d.ID)
	enc := json.NewEncoder(buf) // Encode 自带换行
	enc.SetEscapeHTML(false)
	_ = enc.Encode(d) // Doc 只有数字和字符串，不会失败
}
