package file

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"

	"im/server/internal/protocol"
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

func TestTextPreview(t *testing.T) {
	e := newEnv(t)
	audit := &recAuditor{}
	e.svc.kv, e.svc.auditor = memKV{}, audit
	h := e.router()
	conv := e.group(t, map[int64]string{1: "active"})
	file := func(name string, data []byte) string {
		id := e.file(t, 1, "chat", conv, data)
		e.exec(t, "UPDATE files SET name = ? WHERE id = ?", name, id)
		return "/api/v1/files/" + strconv.FormatInt(id, 10) + "/preview"
	}
	gbk := func(s string) []byte {
		b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	pad := strings.Repeat("a", textMax-1)
	half := strings.Repeat("值班", textMax/4) // GBK 正好 1 MB，转成 UTF-8 是 1.5 MB，不能截掉
	for _, c := range []struct {
		name      string
		data      []byte
		want      string
		truncated bool
	}{
		{"值班表.txt", []byte("周一 王强\n"), "周一 王强\n", false},
		{"旧导出.csv", gbk("姓名,部门\n"), "姓名,部门\n", false},
		{"GBK 正好 1 MB.log", gbk(half), half, false},
		{"长日志.log", []byte(pad + "中文结尾"), pad, true},
		{"长日志 GBK.log", gbk("中" + pad + "文结尾"), "中" + pad[:textMax-2], true},
		{"长日志 GBK 截在字中间.log", gbk("中" + pad[:textMax-3] + "文结尾"), "中" + pad[:textMax-3], true},
		{"脚本.js", []byte("<script>alert(1)</script>"), "<script>alert(1)</script>", false},
	} {
		url := file(c.name, c.data)
		want := `{"kind":"text","status":"ready","content_type":"text/plain; charset=utf-8"`
		if c.truncated {
			want += `,"truncated":true`
		}
		if w := do(t, h, "GET", url, nil, nil); w.Code != 200 || w.Body.String() != want+"}" {
			t.Errorf("%s 的预览状态 = %d %s", c.name, w.Code, w.Body)
		}
		w := do(t, h, "GET", url+"/content", nil, nil)
		hd := w.Header()
		if w.Code != 200 || w.Body.String() != c.want || hd.Get("Content-Type") != "text/plain; charset=utf-8" ||
			hd.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(hd.Get("Content-Disposition"), "attachment;") ||
			hd.Get("Content-Length") != strconv.Itoa(len(c.want)) {
			t.Errorf("%s 的预览内容 = %d，%d 字节，应为 %d 字节；%v", c.name, w.Code, w.Body.Len(), len(c.want), hd)
		}
	}
	// 区间按转码后的内容算；If-Range 用原文件的 ETag 对不上，返回全部
	url := file("区间.txt", gbk("值班表"))
	w := do(t, h, "GET", url+"/content", nil, map[string]string{"Range": "bytes=3-5"})
	if w.Code != 206 || w.Body.String() != "班" || w.Header().Get("Content-Range") != "bytes 3-5/9" {
		t.Errorf("区间 = %d %q %v", w.Code, w.Body, w.Header())
	}
	orig := strings.Replace(w.Header().Get("ETag"), "-text", "", 1)
	w = do(t, h, "GET", url+"/content", nil, map[string]string{"Range": "bytes=3-5", "If-Range": orig})
	if w.Code != 200 || w.Body.String() != "值班表" {
		t.Errorf("If-Range 对不上 = %d %q", w.Code, w.Body)
	}
	if len(audit.got) != 8 || audit.got[7].Action != "file.preview" {
		t.Errorf("操作日志 %d 条，应每个文件一条", len(audit.got))
	}
	if w := do(t, h, "GET", url+"/content", nil, map[string]string{"X-User": "2"}); w.Code != 404 {
		t.Errorf("不是成员 = %d", w.Code)
	}
}

// 验收：上传的网页只能下载，不会在浏览器里打开；登录下载和票据下载一样。
func TestWebPageOnlyDownloads(t *testing.T) {
	e := newEnv(t)
	e.svc.kv = memKV{}
	e.signIn(t, 1)
	h := e.router()
	conv := e.group(t, map[int64]string{1: "active"})
	page := []byte(`<!DOCTYPE html><script>document.title = "执行了"</script>`)
	for name, status := range map[string]int{"页面.html": 409, "PAGE.HTM": 409, "图标.svg": 409, "page.xhtml": 409, "页面.mhtml": 409, "没有扩展名": 409, "假的.png": 200} {
		id := e.file(t, 1, "chat", conv, page)
		e.exec(t, "UPDATE files SET name = ? WHERE id = ?", name, id)
		url := "/api/v1/files/" + strconv.FormatInt(id, 10)
		var ticket protocol.FileDownloadTicketResponse
		if w := do(t, h, "POST", url+"/download-ticket", nil, nil); json.Unmarshal(w.Body.Bytes(), &ticket) != nil || ticket.URL == "" {
			t.Fatalf("票据 = %d %s", w.Code, w.Body)
		}
		for _, c := range []struct {
			url, user, contentType string
			status                 int
		}{
			{url + "/download", "1", "application/octet-stream", 200},
			{ticket.URL, "", "application/octet-stream", 200},
			{url + "/preview/content", "1", "image/png", status},
		} {
			w := do(t, h, "GET", c.url, nil, map[string]string{"X-User": c.user})
			hd := w.Header()
			if w.Code != c.status || hd.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(hd.Get("Content-Security-Policy"), "default-src 'none';") {
				t.Errorf("%s %s = %d %v", name, c.url, w.Code, hd)
			}
			if w.Code == 200 && (hd.Get("Content-Type") != c.contentType || !strings.HasPrefix(hd.Get("Content-Disposition"), "attachment;") || !bytes.Equal(w.Body.Bytes(), page)) {
				t.Errorf("%s %s = %v", name, c.url, hd)
			}
		}
	}
	deny := &denyLimiter{}
	e.svc.limiter = deny
	if w := do(t, h, "POST", "/api/v1/files/1/download-ticket", nil, nil); w.Code != 429 || w.Header().Get("Retry-After") != "2" || deny.got != "file.ticket 1 60 次 / 1m0s" {
		t.Errorf("申请票据超过限额 = %d %v %s", w.Code, w.Header(), deny.got)
	}
}
