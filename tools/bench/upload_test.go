package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestUpload(t *testing.T) {
	dir := t.TempDir()
	if err := seed(dir); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	hashes, done := map[string]bool{}, 0
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		switch {
		case !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer at_"):
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == "PUT":
			if _, err := png.Decode(bytes.NewReader(b)); err != nil {
				t.Errorf("图片解不开：%v", err)
			}
			hashes[r.Header.Get("X-Chunk-SHA256")] = true
		case strings.HasSuffix(r.URL.Path, "/complete"):
			done++
		default:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(obj{"upload_id": "up_1"})
		}
	}))
	defer hs.Close()
	if err := upload(context.Background(), hs.URL, dir, 40, 40, 0); err != nil {
		t.Fatal(err)
	}
	if len(hashes) != 40 || done != 40 {
		t.Errorf("不同的图片 %d 张，完成 %d 张，都应为 40", len(hashes), done)
	}
	_ = os.Remove(filepath.Join(dir, "devices.json"))
	if err := upload(context.Background(), hs.URL, dir, 1, 40, 0); err == nil {
		t.Error("没有账号时应报错")
	}
}

func TestMessagesSQL(t *testing.T) {
	var b strings.Builder
	if err := messagesSQL(2500, &b); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	if strings.Count(s, "INSERT INTO") != 3 || strings.Count(s, "UUID_TO_BIN") != 2500 || strings.Count(s, ";\n") != 4 {
		t.Errorf("SQL 不对：%d 条 INSERT、%d 行、%d 个结尾", strings.Count(s, "INSERT INTO"), strings.Count(s, "UUID_TO_BIN"), strings.Count(s, ";\n"))
	}
	for _, word := range append(append([]string{}, commonWords...), workWords...) {
		if strings.ContainsAny(word, `'"\`) {
			t.Errorf("词 %q 要转义", word)
		}
	}
}
