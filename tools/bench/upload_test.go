package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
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
	if err := upload(context.Background(), hs.URL, dir, "image", 40, 40, 0); err != nil {
		t.Fatal(err)
	}
	if len(hashes) != 40 || done != 40 {
		t.Errorf("不同的图片 %d 张，完成 %d 张，都应为 40", len(hashes), done)
	}
	_ = os.Remove(filepath.Join(dir, "devices.json"))
	if err := upload(context.Background(), hs.URL, dir, "image", 1, 40, 0); err == nil {
		t.Error("没有账号时应报错")
	}
}

// Word 文档、文本文件：名称和内容各不相同，传完存进部门空间；Word 文档打得开，里面有字。
func TestUploadSpace(t *testing.T) {
	dir := t.TempDir()
	if err := seed(dir); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"docx", "text"} {
		var mu sync.Mutex
		names, contents, added := map[string]bool{}, map[string]bool{}, 0
		hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			b, _ := io.ReadAll(r.Body)
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v1/spaces":
				_, _ = io.WriteString(w, `{"items":[{"id":3,"kind":"personal"},{"id":7,"kind":"dept"}]}`)
			case "POST /api/v1/files/uploads":
				var up struct {
					Name, Purpose string
					Space         int64 `json:"space_id"`
				}
				if err := json.Unmarshal(b, &up); err != nil || up.Purpose != "space" || up.Space != 7 {
					t.Errorf("创建上传 = %s", b)
				}
				names[up.Name] = true
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"upload_id":"up_1"}`)
			case "PUT /api/v1/files/uploads/up_1/chunks/0":
				contents[r.Header.Get("X-Chunk-SHA256")] = true
				if kind == "text" {
					if n := utf8.RuneCount(b); n < 500 {
						t.Errorf("正文只有 %d 字", n)
					}
					return
				}
				z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
				if err != nil {
					t.Errorf("文档打不开：%v", err)
					return
				}
				var doc struct {
					Text []string `xml:"body>p>r>t"`
				}
				f, err := z.Open("word/document.xml")
				if err != nil {
					t.Error(err)
				} else if err := xml.NewDecoder(f).Decode(&doc); err != nil || utf8.RuneCountInString(strings.Join(doc.Text, "")) < 8000 {
					t.Errorf("文档里有 %d 段，%v", len(doc.Text), err)
				}
			case "POST /api/v1/files/uploads/up_1/complete":
				_, _ = io.WriteString(w, `{"file":{"id":9}}`)
			case "POST /api/v1/spaces/7/files":
				if string(b) != `{"file_id":9,"parent_id":0}` {
					t.Errorf("登记 = %s", b)
				}
				added++
				w.WriteHeader(http.StatusCreated)
			default:
				t.Errorf("多余的请求 %s %s", r.Method, r.URL)
			}
		}))
		defer hs.Close()
		if err := upload(context.Background(), hs.URL, dir, kind, 20, 0, 0); err != nil {
			t.Fatal(err)
		}
		if len(names) != 20 || len(contents) != 20 || added != 20 {
			t.Errorf("%s：名称 %d 个、内容 %d 份、登记 %d 次，都应为 20", kind, len(names), len(contents), added)
		}
	}
	if err := upload(context.Background(), "", dir, "xlsx", 1, 0, 0); err == nil {
		t.Error("没有的种类应报错")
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
