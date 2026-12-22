package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// 用真实的上传接口造缩略图任务：每上传一张图片，im-server 在事务里写一条 outbox，im-worker 解密、缩小、加密存回去。
// Office 转换还没有实现，拿它代替“大量耗时的转换任务排队”。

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

// upload 上传 n 张不同的图片，各个终端轮流传。every 大于 0 时逐张上传、每张间隔这么久。
func upload(ctx context.Context, base, dir string, n, width int, every time.Duration) error {
	data, err := os.ReadFile(filepath.Join(dir, "devices.json"))
	if err != nil {
		return err
	}
	var devices []Device
	if err := json.Unmarshal(data, &devices); err != nil {
		return err
	}
	pic, err := testImage(width)
	if err != nil {
		return err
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
				tail := make([]byte, 16)
				_, _ = rand.Read(tail)
				if err := uploadOne(ctx, base, devices[i%len(devices)], append(bytes.Clone(pic), tail...)); err != nil {
					cancel(fmt.Errorf("第 %d 张：%w", i, err))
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
	fmt.Printf("- 上传 %d 张 %d×%d 的图片，用时 %.0f 秒\n", n, width, width*3/4, time.Since(start).Seconds())
	return nil
}

func uploadOne(ctx context.Context, base string, d Device, data []byte) error {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	call := func(method, path, typ string, body []byte, status int, out any) error {
		req, err := http.NewRequestWithContext(ctx, method, base+"/api/v1/files/uploads"+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+d.Token)
		req.Header.Set("Content-Type", typ)
		req.Header.Set("X-Chunk-SHA256", hash) // 只有一块，块的哈希就是整个文件的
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
			return fmt.Errorf("%s %s 返回 %d：%s", method, path, resp.StatusCode, b[:min(len(b), 300)])
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(b, out)
	}
	body, err := json.Marshal(obj{"name": "压测图片.png", "size": len(data), "sha256": hash, "purpose": "chat", "conv_id": d.Convs[0].ID})
	if err != nil {
		return err
	}
	var up struct {
		ID string `json:"upload_id"`
	}
	if err := call("POST", "", "application/json", body, http.StatusCreated, &up); err != nil {
		return err
	}
	if err := call("PUT", "/"+up.ID+"/chunks/0", "application/octet-stream", data, http.StatusOK, nil); err != nil {
		return err
	}
	return call("POST", "/"+up.ID+"/complete", "application/json", nil, http.StatusOK, nil)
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
