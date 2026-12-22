package file

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

func TestPreview(t *testing.T) {
	e := newEnv(t)
	audit := &recAuditor{}
	e.svc.kv, e.svc.auditor = memKV{}, audit
	h := e.router()
	conv := e.group(t, map[int64]string{1: "active"})
	data := randBytes(2*SegmentSize + 7)
	file := func(name string) string {
		id := e.file(t, 1, "chat", conv, data)
		e.exec(t, "UPDATE files SET name = ? WHERE id = ?", name, id)
		return "/api/v1/files/" + strconv.FormatInt(id, 10)
	}
	png, pdf, docx, html := file("截图.png"), file("说明.pdf"), file("方案.docx"), file("页面.html")

	for url, want := range map[string]string{
		png:  `{"kind":"image","status":"ready","content_type":"image/png"}`,
		pdf:  `{"kind":"pdf","status":"ready","content_type":"application/pdf"}`,
		docx: `{"kind":"office","status":"unsupported","reason":"type_unsupported"}`,
		html: `{"kind":"none","status":"unsupported","reason":"unsafe_type"}`,
	} {
		if w := do(t, h, "GET", url+"/preview", nil, nil); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s 的预览状态 = %d %s", url, w.Code, w.Body)
		}
	}
	// 图片、PDF 返回原文件；PDF.js 的区间请求同一终端 10 分钟内只记一条操作日志
	w := do(t, h, "GET", png+"/preview/content", nil, nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), data) ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("图片预览内容 = %d %v", w.Code, w.Header())
	}
	for range 2 {
		w = do(t, h, "GET", pdf+"/preview/content", nil, map[string]string{"Range": "bytes=10-19"})
		if w.Code != 206 || w.Header().Get("Content-Type") != "application/pdf" || !bytes.Equal(w.Body.Bytes(), data[10:20]) {
			t.Fatalf("PDF 区间 = %d %v", w.Code, w.Header())
		}
	}
	if len(audit.got) != 2 || audit.got[0].Action != "file.preview" || audit.got[1].Action != "file.preview" {
		t.Fatalf("操作日志 = %+v", audit.got)
	}
	for url, want := range map[string]string{docx: "type_unsupported", html: "unsafe_type"} {
		if w := do(t, h, "GET", url+"/preview/content", nil, nil); w.Code != 409 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s 的预览内容 = %d %s", url, w.Code, w.Body)
		}
	}
	if w := do(t, h, "GET", png+"/preview/content", nil, map[string]string{"X-User": "2"}); w.Code != 404 {
		t.Errorf("不是成员 = %d", w.Code)
	}

	// 缩略图：按 blob 的状态；生成好的从派生 blob 读，不记操作日志
	thumb := randBytes(300)
	tid, wrapped, err := e.disk.PutBlob(thumb)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?)", tid[:], len(thumb), wrapped, t0)
	for _, c := range []struct{ status, code, want string }{
		{"none", "409", "type_unsupported"}, {"pending", "409", `"status":"pending"`}, {"failed", "409", "convert_failed"},
		{"ready", "200", ""},
	} {
		e.exec(t, "UPDATE blobs b JOIN files f ON f.blob_id = b.id SET b.thumb_status = ?, b.thumb_blob_id = ? WHERE f.name = '截图.png'",
			c.status, tid[:])
		w := do(t, h, "GET", png+"/thumbnail", nil, nil)
		if strconv.Itoa(w.Code) != c.code || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("缩略图 %s = %d %s", c.status, w.Code, w.Body)
		}
		if c.status == "ready" && (!bytes.Equal(w.Body.Bytes(), thumb) || w.Header().Get("Content-Type") != "image/jpeg") {
			t.Errorf("缩略图内容不对：%v", w.Header())
		}
	}
	if len(audit.got) != 2 {
		t.Errorf("缩略图不应记操作日志：%+v", audit.got)
	}
}
