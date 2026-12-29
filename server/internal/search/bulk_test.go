package search

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/im"
)

// 重建时按编码后的字节数分批：一页里都是编码后变长的消息，每次写入也不会太大。控制字符换成空格，换行和制表留着。
func TestReindexLongText(t *testing.T) {
	e := newKBEnv(t)
	e.store = im.NewStore(e.conn)
	a := e.group(t, 1)
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at)
		WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 400)
		SELECT ?, i, UUID_TO_BIN(UUID()), 'user', 1, 'text', '{}', IF(i % 2, REPEAT('"', 60000), REPEAT('<', 60000)), i, ? FROM n`, a, t0)
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at)
		VALUES (?, 401, UUID_TO_BIN('0193f2c4-0000-7000-8000-000000000001'), 'user', 1, 'text', '{}', ?, 401, ?)`, a, "评审\x01\x02安排\r\n\t三楼\u0085", t0)
	e.es.limit = bulkBytes + 1<<20
	if res, err := e.runReindex(t); err != nil || res.Partial {
		t.Fatalf("重建 = %+v，%v", res, err)
	}
	docs := e.es.live("im-msg")
	if got := docs["0193f2c4-0000-7000-8000-000000000001"]; len(docs) != 401 || !strings.Contains(got, `"text":"评审  安排 \n\t三楼 "`) {
		t.Errorf("%d 份文档，%s", len(docs), got)
	}
	if len(e.es.batches) < 2 || e.es.refused != 0 {
		t.Errorf("写了 %v，有 %d 次太大", e.es.batches, e.es.refused)
	}
}

// Elasticsearch 嫌请求太大时对半拆开再写：写进几个索引的同一份文档不拆开，只有单独也太大的那份算失败。
func TestBulkTooLarge(t *testing.T) {
	f, x := newFakeES(t)
	names := []string{"a", "b", "c"}
	for _, n := range names {
		f.docs[n] = map[string]fdoc{}
	}
	docs := make([]document, 50)
	for i := range docs {
		docs[i] = document{family: messages, id: fmt.Sprint(i), body: obj{"text": strings.Repeat("长", 100)}}
	}
	docs[0].body = nil // 删除
	docs[13].body = obj{"text": strings.Repeat("长", 5000)}
	f.limit = 3000 // 三份的三倍放不下
	errs, err := x.bulk(context.Background(), docs, func(context.Context, document) ([]string, error) { return names, nil })
	if err != nil {
		t.Fatal(err)
	}
	for i, err := range errs {
		if (err != nil) != (i == 13) || err != nil && !strings.Contains(err.Error(), "文档 13 太大") {
			t.Errorf("第 %d 份 = %v", i, err)
		}
		if n := f.writes[fmt.Sprint(i)]; i != 13 && n != 3 {
			t.Errorf("第 %d 份写了 %d 次", i, n)
		}
	}
	if slices.ContainsFunc(f.batches, func(n int) bool { return n%3 != 0 }) || len(f.docs["b"]) != 49 {
		t.Errorf("每次写入 %v 项，b 里 %d 份", f.batches, len(f.docs["b"]))
	}
}
