package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// 用真实的上传接口造异步任务：每上传一张图片做一份缩略图；存进文件库的 Word 文档要转成 PDF，文本文件要抽取正文、进搜索和知识库。
// im-server 在事务里写 outbox，im-worker 来做。

// samples 返回造第 i 份内容的函数和这一种的叫法。图片当作发到聊天里的，其余存进文件库。
func samples(kind string, n, width int) (label string, next func(i int) (name string, data []byte, err error), err error) {
	w := NewWorld(1)
	switch kind {
	case "image":
		pic, err := testImage(width)
		return fmt.Sprintf("张 %d×%d 的图片", width, width*3/4), func(int) (string, []byte, error) {
			tail := make([]byte, 16)
			_, _ = rand.Read(tail)
			return "压测图片.png", append(bytes.Clone(pic), tail...), nil
		}, err
	case "docx":
		return "份 Word 文档", func(i int) (string, []byte, error) {
			data, err := testDocx(w, i)
			return fmt.Sprintf("压测文档%05d.docx", i), data, err
		}, nil
	case "text":
		return "份文本文件", func(i int) (string, []byte, error) {
			return fmt.Sprintf("压测文件%05d.txt", i), []byte(w.File(int64(i), int64(n)).Text), nil
		}, nil
	}
	return "", nil, fmt.Errorf("没有 %q 这一种文件", kind)
}

// testImage 返回一张 width×width*3/4 的 PNG；每张在末尾加随机数，内容不同就不会被秒传去重（解码器不看结尾之后的字节）。
func testImage(width int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, width, width*3/4))
	for y := range width * 3 / 4 {
		for x := range width {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(x * y >> 8), 255})
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, img)
	return buf.Bytes(), err
}

// testDocx 返回第 i 份 Word 文档：约 8000 字，转成 PDF 有好几页。只有打开它必须的三个部分。
func testDocx(w *World, i int) ([]byte, error) {
	var text strings.Builder
	w.words(rng(saltDocx, uint64(i)), &text, func(_, chars int) bool { return chars < 8000 })
	var body strings.Builder
	for part := range slices.Chunk([]rune(text.String()), 200) {
		body.WriteString("<w:p><w:r><w:t>" + string(part) + "</w:t></w:r></w:p>") // 造的文字里没有要转义的字符
	}
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range [][2]string{
		{"[Content_Types].xml", head + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{"_rels/.rels", head + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/document.xml", head + `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body.String() + `</w:body></w:document>`},
	} {
		part, err := z.Create(f[0])
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(part, f[1]); err != nil {
			return nil, err
		}
	}
	err := z.Close()
	return buf.Bytes(), err
}

// upload 上传 n 份不同的文件，各个终端轮流传。kind 见 samples，width 是图片的宽度。every 大于 0 时逐份上传、每份间隔这么久。
func upload(ctx context.Context, base, dir, kind string, n, width int, every time.Duration) error {
	data, err := os.ReadFile(filepath.Join(dir, "devices.json"))
	if err != nil {
		return err
	}
	var devices []Device
	if err := json.Unmarshal(data, &devices); err != nil {
		return err
	}
	label, next, err := samples(kind, n, width)
	if err != nil {
		return err
	}
	var space int64
	if kind != "image" {
		if space, err = deptSpace(ctx, base, devices[0]); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	workers := 16
	if every > 0 {
		workers = 1
	}
	start := time.Now()
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range jobs {
				name, data, err := next(i)
				if err == nil {
					err = uploadOne(ctx, base, devices[i%len(devices)], space, name, data)
				}
				if err != nil {
					cancel(fmt.Errorf("第 %d 份：%w", i, err))
					return
				}
			}
		})
	}
	for i := range n {
		select {
		case jobs <- i:
			time.Sleep(every)
			continue
		case <-ctx.Done():
		}
		break
	}
	close(jobs)
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	fmt.Printf("- 上传 %d %s，用时 %.0f 秒\n", n, label, time.Since(start).Seconds())
	return nil
}

// call 调一次接口。body 是 []byte 时当作文件的一块，其余按 JSON；状态不是 status 时返回错误。
func (d Device) call(ctx context.Context, method, url string, body any, status int, out any) error {
	data, chunk := body.([]byte)
	if !chunk && body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.Token)
	req.Header.Set("Content-Type", "application/json")
	if chunk {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Chunk-SHA256", hexSum(data))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != status {
		return fmt.Errorf("%s %s 返回 %d：%s", method, req.URL.Path, resp.StatusCode, b[:min(len(b), 300)])
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func hexSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// deptSpace 返回压测单位的部门空间，全部账号都能往里存。
func deptSpace(ctx context.Context, base string, d Device) (int64, error) {
	var list struct {
		Items []struct {
			ID   int64  `json:"id"`
			Kind string `json:"kind"`
		} `json:"items"`
	}
	if err := d.call(ctx, "GET", base+"/api/v1/spaces", nil, http.StatusOK, &list); err != nil {
		return 0, err
	}
	for _, s := range list.Items {
		if s.Kind == "dept" {
			return s.ID, nil
		}
	}
	return 0, errors.New("没有部门空间")
}

// uploadOne 上传一份内容，只有一块；space 大于 0 时存进这个空间，否则当作发到聊天里的。
func uploadOne(ctx context.Context, base string, d Device, space int64, name string, data []byte) error {
	want := obj{"name": name, "size": len(data), "sha256": hexSum(data), "purpose": "chat", "conv_id": d.Convs[0].ID}
	if space > 0 {
		want = obj{"name": name, "size": len(data), "sha256": hexSum(data), "purpose": "space", "space_id": space}
	}
	var up struct {
		ID string `json:"upload_id"`
	}
	uploads := base + "/api/v1/files/uploads"
	if err := d.call(ctx, "POST", uploads, want, http.StatusCreated, &up); err != nil {
		return err
	}
	if err := d.call(ctx, "PUT", uploads+"/"+up.ID+"/chunks/0", data, http.StatusOK, nil); err != nil {
		return err
	}
	var done struct {
		File struct {
			ID int64 `json:"id"`
		} `json:"file"`
	}
	end := uploads + "/" + up.ID + "/complete"
	if space == 0 {
		return d.call(ctx, "POST", end, nil, http.StatusOK, nil)
	}
	if err := d.call(ctx, "POST", end, nil, http.StatusOK, &done); err != nil {
		return err
	}
	return d.call(ctx, "POST", fmt.Sprintf("%s/api/v1/spaces/%d/files", base, space), obj{"parent_id": 0, "file_id": done.File.ID}, http.StatusCreated, nil)
}

// messagesSQL 把 n 条消息写成 SQL，用来量全量重建时从 MySQL 读出来有多快。
func messagesSQL(n int64, to io.Writer) error {
	w := NewWorld(n)
	out := bufio.NewWriterSize(to, 1<<20)
	_, _ = fmt.Fprintln(out, "SET NAMES utf8mb4; SET SESSION sql_log_bin = 0;")
	for i := range n {
		d := w.Message(i)
		if i%1000 == 0 {
			_, _ = fmt.Fprint(out, "INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at) VALUES\n")
		}
		end := ","
		if i%1000 == 999 || i == n-1 {
			end = ";"
		}
		// 造的文字里没有引号和反斜杠，不用转义
		_, _ = fmt.Fprintf(out, "(%d,%d,UUID_TO_BIN('%s'),'user',%d,'text','{\"text\":\"%s\"}','%s',%d,FROM_UNIXTIME(%d.%03d))%s\n",
			d.ConvID, d.Seq, d.ID, d.SenderID, d.Text, d.Text, d.CreatedAt<<16, d.CreatedAt/1000, d.CreatedAt%1000, end)
	}
	return out.Flush() // 前面写出错时这里会报
}
