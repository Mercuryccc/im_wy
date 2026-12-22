// Package estest 给集成测试连到真实 Elasticsearch（带 IK 分词插件）的 es.Client，并给一个随机的名字前缀，
// 测试结束时删掉用这个前缀建的索引和模板。
//
// 环境变量 IM_TEST_ES_URL 是地址（如 http://127.0.0.1:9200，不开认证）；没设时跳过（本机没有 Elasticsearch 时）。
// CI 里同时设 IM_TEST_ES_REQUIRED=1，没连上就失败，免得悄悄跳过。
package estest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"testing"

	"im/server/internal/es"
)

// New 返回已连通的客户端和随机前缀（形如 imtest-1a2b3c4d5e6f-）。
func New(t testing.TB) (*es.Client, string) {
	t.Helper()
	url := os.Getenv("IM_TEST_ES_URL")
	if url == "" {
		if os.Getenv("IM_TEST_ES_REQUIRED") != "" {
			t.Fatal("设置了 IM_TEST_ES_REQUIRED，但没有设置 IM_TEST_ES_URL")
		}
		t.Skip("没有设置 IM_TEST_ES_URL，跳过 Elasticsearch 集成测试")
	}
	c := es.New(url, "", "")
	ctx := context.Background()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("连接测试用 Elasticsearch：%v", err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	prefix := "imtest-" + hex.EncodeToString(b) + "-"
	t.Cleanup(func() {
		var list []struct{ Index string }
		if err := c.Do(ctx, http.MethodGet, "/_cat/indices/"+prefix+"*?format=json&h=index", nil, &list); err != nil {
			t.Errorf("列出测试索引：%v", err)
		}
		for _, i := range list {
			_ = c.Do(ctx, http.MethodDelete, "/"+i.Index, nil, nil)
		}
		if err := c.Do(ctx, http.MethodDelete, "/_index_template/"+prefix+"*", nil, nil); err != nil && !es.IsStatus(err, http.StatusNotFound) {
			t.Errorf("删除测试模板：%v", err)
		}
	})
	return c, prefix
}
