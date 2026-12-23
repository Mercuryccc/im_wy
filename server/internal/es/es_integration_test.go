package es_test

import (
	"context"
	"testing"

	"im/server/internal/es"
	"im/server/internal/es/estest"
)

// 对着真实的 Elasticsearch：旧版本不盖掉新版本，删除不存在的文档不算错，IK 分词器可用。
func TestBulkVersions(t *testing.T) {
	c, prefix := estest.New(t)
	ctx := context.Background()
	index := prefix + "a"
	write := func(version int64, doc any) error {
		t.Helper()
		errs, err := c.Bulk(ctx, []es.Op{{Index: index, ID: "1", Version: version, Doc: doc}})
		if err != nil {
			t.Fatal(err)
		}
		return errs[0]
	}
	for _, step := range []struct {
		version int64
		n       int
	}{{2, 2}, {1, 1}, {2, 3}} { // 版本 2 写入后，版本 1 晚到
		if err := write(step.version, map[string]int{"n": step.n}); err != nil {
			t.Fatalf("写版本 %d：%v", step.version, err)
		}
	}
	var got struct {
		Source struct{ N int } `json:"_source"`
	}
	if err := c.Do(ctx, "GET", "/"+index+"/_doc/1", nil, &got); err != nil || got.Source.N != 3 {
		t.Errorf("文档 = %+v，%v，应为最后写入的版本 2", got, err)
	}
	if err := write(3, nil); err != nil {
		t.Errorf("删除：%v", err)
	}
	if err := write(3, nil); err != nil {
		t.Errorf("再删一次：%v", err)
	}
	if err := c.Do(ctx, "GET", "/"+index+"/_doc/1", nil, nil); !es.IsStatus(err, 404) {
		t.Errorf("删除后 err = %v，应为 404", err)
	}

	var tokens struct {
		Tokens []struct{ Token string }
	}
	if err := c.Do(ctx, "POST", "/_analyze", map[string]string{"analyzer": "ik_smart", "text": "中华人民共和国国歌"}, &tokens); err != nil ||
		len(tokens.Tokens) != 2 {
		t.Errorf("ik_smart = %+v，%v，应分成 2 个词", tokens, err)
	}
}
