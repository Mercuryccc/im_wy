package open

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// picture 是 w×h 的图，中间的正方形是红色，其余是蓝色。
func picture(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	side := min(w, h)
	for y := range h {
		for x := range w {
			c := color.RGBA{B: 255, A: 255}
			if x >= (w-side)/2 && x < (w+side)/2 && y >= (h-side)/2 && y < (h+side)/2 {
				c = color.RGBA{R: 255, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func TestIcon(t *testing.T) {
	e := newEnv(t)
	e.call(t, "POST", "", inspect, 201, nil)
	e.audits = nil
	put := func(mime string, data []byte, want int, reason string) string {
		t.Helper()
		w, r := httptest.NewRecorder(), httptest.NewRequest("PUT", "/api/v1/admin/apps/1001/icon", bytes.NewReader(data))
		r.Header.Set("Content-Type", mime)
		if e.h.ServeHTTP(w, r); w.Code != want || !strings.Contains(w.Body.String(), reason) {
			t.Fatalf("上传 %s = %d %s，应为 %d %s", mime, w.Code, w.Body, want, reason)
		}
		return w.Body.String()
	}
	get := func(id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/apps/"+id+"/icon?v=1", nil))
		return w
	}
	if w := get("1001"); w.Code != 404 || w.Header().Get("Cache-Control") == "public, max-age=86400" {
		t.Errorf("没有图标 = %d %v", w.Code, w.Header())
	}
	var wide, tall, huge bytes.Buffer
	_ = png.Encode(&wide, picture(400, 200))
	_ = jpeg.Encode(&tall, picture(60, 90), nil)
	_ = png.Encode(&huge, image.NewGray(image.Rect(0, 0, iconMaxEdge+1, 1)))
	put("image/png", wide.Bytes(), 200, `{"icon_url":"/api/v1/apps/1001/icon?v=1"}`)
	w := get("1001")
	img, err := png.Decode(w.Body)
	if err != nil || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "public, max-age=86400" {
		t.Fatalf("图标 = %v %v", err, w.Header())
	}
	if img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 {
		t.Errorf("尺寸 = %v", img.Bounds())
	}
	for _, p := range []image.Point{{1, 1}, {126, 64}, {64, 126}} { // 只剩中间的正方形
		if r, _, b, _ := img.At(p.X, p.Y).RGBA(); r>>8 < 250 || b>>8 > 5 {
			t.Errorf("%v 的颜色 = %v", p, img.At(p.X, p.Y))
		}
	}
	put("image/jpeg", tall.Bytes(), 200, "?v=2")
	put("image/gif", wide.Bytes(), 400, `"content_type":"invalid"`)
	put("image/jpeg", wide.Bytes(), 400, `"body":"invalid_image"`)
	put("image/png", wide.Bytes()[:60], 400, `"body":"invalid_image"`)
	put("image/png", huge.Bytes(), 400, `"body":"size_out_of_range"`)
	scans := func(n int) []byte { // 8×8 的灰度渐进式 JPEG，每次扫描都没有内容
		b := append([]byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}, bytes.Repeat([]byte{1}, 64)...)
		b = append(b, 0xff, 0xc2, 0, 11, 8, 0, 8, 0, 8, 1, 1, 0x11, 0, 0xff, 0xc4, 0, 20, 0x10, 1)
		b = append(append(b, make([]byte, 15)...), 0)
		return append(append(b, bytes.Repeat([]byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0, 0x7f}, n)...), 0xff, 0xd9)
	}
	if _, err := makeIcon("image/jpeg", scans(100)); err != nil {
		t.Errorf("扫描 100 次 = %v", err)
	}
	put("image/jpeg", scans(101), 400, `"body":"invalid_image"`)
	put("image/png", make([]byte, iconMaxSize+1), 413, "payload_too_large")

	for range 2 { // 再删一次什么也不做
		e.call(t, "DELETE", "/1001/icon", "", 204, nil)
	}
	if w := get("1001"); w.Code != 404 {
		t.Errorf("删除后 = %d", w.Code)
	}
	put("image/png", wide.Bytes(), 200, "?v=3") // 版本号接着往上加
	e.call(t, "POST", "/1001/disable", "", 200, nil)
	if w := get("1001"); w.Code != 200 {
		t.Errorf("停用的应用 = %d", w.Code)
	}
	if len(e.audits) != 5 || e.audits[2].Action != "open.app.icon_update" || e.audits[2].Summary != "删除应用 巡检脚本 的图标" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	e.call(t, "DELETE", "/999/icon", "", 404, nil)
}

func TestGroupOptions(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "INSERT INTO conversations (id, type, name, dept_id, created_at, updated_at) VALUES (1040, 'group', '旧部门群', 5, ?, ?), (1041, 'group', 'DB 告警', 3, ?, ?)", t0, t0, t0, t0)
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_at) VALUES (1040, 9, 'member', 'active', ?), (1041, 9, 'member', 'active', ?)", t0, t0)
	for q, want := range map[string]string{"告警": "[DB 告警 1][监控告警群 2]", "db": "[DB 告警 1]", "群": "[监控告警群 2]", "%": "", "没有": ""} {
		var got protocol.OpenGroupOptionsResponse
		e.call(t, "GET", "/group-options?q="+url.QueryEscape(q), "", 200, &got)
		s := ""
		for _, g := range got.Items {
			s += "[" + g.Name + " " + strconv.Itoa(g.MemberCount) + "]"
		}
		if s != want || got.Items == nil {
			t.Errorf("%s = %s，应为 %s", q, s, want)
		}
	}
	var one protocol.OpenGroupOptionsResponse
	if e.call(t, "GET", "/group-options?limit=1&q="+url.QueryEscape("告警"), "", 200, &one); len(one.Items) != 1 {
		t.Errorf("limit=1 = %+v", one)
	}
	for _, q := range []string{"", "?q=%20", "?q=a&limit=51", "?q=a&limit=x", "?q=" + strings.Repeat("a", 33)} {
		e.call(t, "GET", "/group-options"+q, "", 400, nil)
	}
}
