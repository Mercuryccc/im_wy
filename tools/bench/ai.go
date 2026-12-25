package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// 量用 AI 时多久出第一个字、每秒出多少字：n 个人同时用写作辅助，结果从任务接口里看。
// 模型服务先在后台登记好（写作辅助的首选），并发上限不小于 n；这里不碰地址和密钥。
// 没有真实的模型服务时用 aiModel 代替，那时量到的是我方这一段多花的时间。

const (
	aiPoll     = 100 * time.Millisecond // 多久看一次写到哪里，结果的误差也就这么大
	aiFirstMax = 3 * time.Second
	aiSpeedMin = 15.0 // 字每秒
)

// aiShot 是一次生成的结果。
type aiShot struct {
	first time.Duration // 从发起到看见第一个字
	speed float64       // 看见第一个字以后每秒出多少字
}

func aiLoad(ctx context.Context, base, dir string, n, rounds int) error {
	data, err := os.ReadFile(filepath.Join(dir, "devices.json"))
	if err != nil {
		return err
	}
	var devices []Device
	if err := json.Unmarshal(data, &devices); err != nil {
		return err
	}
	var tokens []string
	seen := map[int]bool{}
	for _, d := range devices {
		if !seen[d.User] && len(tokens) < n { // 每人只用一个终端
			seen[d.User] = true
			tokens = append(tokens, d.Token)
		}
	}
	if len(tokens) < n {
		return fmt.Errorf("只有 %d 个账号", len(tokens))
	}
	var mu sync.Mutex
	var shots []aiShot
	var failed []error
	var wg sync.WaitGroup
	for _, token := range tokens {
		wg.Go(func() {
			for range rounds {
				s, err := aiOne(ctx, base, token)
				mu.Lock()
				if err != nil {
					failed = append(failed, err)
				} else {
					shots = append(shots, s)
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return aiReport(os.Stdout, n, shots, failed)
}

func aiReport(to io.Writer, n int, shots []aiShot, failed []error) error {
	_, _ = fmt.Fprintf(to, "- %d 人同时用写作辅助，生成 %d 次，失败 %d 次\n", n, len(shots)+len(failed), len(failed))
	for _, err := range failed[:min(len(failed), 3)] {
		_, _ = fmt.Fprintf(to, "  - %v\n", err)
	}
	if len(shots) == 0 {
		return errors.New("一次都没有成功")
	}
	var first []time.Duration
	var speed []float64
	for _, s := range shots {
		first, speed = append(first, s.first), append(speed, s.speed)
	}
	slices.Sort(speed)
	slow := speed[len(speed)/20] // 95% 的都不比它慢
	fast, quick := quantile(first, .95) <= aiFirstMax, slow >= aiSpeedMin
	_, _ = fmt.Fprintf(to, "- 首字：P50 %.1f 秒，P95 %.1f 秒，最长 %.1f 秒（P95 ≤ 3 秒：%s）\n", quantile(first, .5).Seconds(), quantile(first, .95).Seconds(), quantile(first, 1).Seconds(), verdict(fast))
	_, _ = fmt.Fprintf(to, "- 输出速度：中位数每秒 %.0f 字，95%% 的不低于每秒 %.0f 字（≥ 15 字：%s）\n", speed[len(speed)/2], slow, verdict(quick))
	if !fast || !quick || len(failed) > 0 {
		return errors.New("实测没有达标")
	}
	return nil
}

// aiOne 生成一次，看着它写完；没看到结束就走的，让服务端停下。
func aiOne(ctx context.Context, base, token string) (aiShot, error) {
	call := func(ctx context.Context, method, path string, body, out any) error {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, method, base+"/api/v1/ai"+path, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s %s 返回 %d：%s", method, path, resp.StatusCode, b[:min(len(b), 300)])
		}
		return json.Unmarshal(b, out)
	}
	begin := time.Now()
	var t struct {
		ID    string          `json:"task_id"`
		State string          `json:"state"`
		Text  string          `json:"text"`
		Err   json.RawMessage `json:"err"`
	}
	if err := call(ctx, http.MethodPost, "/writing", obj{"scene": "chat", "action": "expand", "text": "放假七天，各部门排好值班，离开前关好水电和门窗。", "instruction": "写成约 300 字的通知"}, &t); err != nil {
		return aiShot{}, err
	}
	defer func() {
		if t.State != "queued" && t.State != "streaming" {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second) // 不停下它会接着写，占着模型服务的并发，马上重跑的首字会偏大
		defer cancel()
		_ = call(ctx, http.MethodPost, "/tasks/"+t.ID+"/stop", nil, &t)
	}()
	var s aiShot
	var seen time.Time // 看见第一个字的时刻
	early := 0         // 那时已经有几个字
	for path := "/tasks/" + t.ID; ; {
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-time.After(aiPoll):
		}
		if err := call(ctx, http.MethodGet, path, nil, &t); err != nil {
			return s, err
		}
		now, chars := time.Now(), utf8.RuneCountInString(t.Text)
		if seen.IsZero() && chars > 0 {
			s.first, seen, early = now.Sub(begin), now, chars
		}
		switch t.State {
		case "queued", "streaming":
			continue
		case "done":
			if d := now.Sub(seen); chars > early {
				s.speed = float64(chars-early) / d.Seconds()
				return s, nil
			}
			return s, fmt.Errorf("只写了 %d 个字，量不出速度", chars)
		}
		return s, fmt.Errorf("任务结束于 %s：%s", t.State, t.Err)
	}
}

// aiModel 是代替模型服务的假服务（OpenAI 兼容）：等 first 才出第一个字，以后每秒 speed 个字，一共 chars 个。
func aiModel(first time.Duration, speed, chars int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		out := http.NewResponseController(w)
		_ = out.Flush()
		const every = 100 * time.Millisecond
		begin := time.Now().Add(first)
		for i, sent := 1, 0; sent < chars; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Until(begin)):
			}
			begin = begin.Add(every)
			n := min((speed*i+9)/10, chars) - sent // 到这一次一共该出几个字，减去已经出的
			if n == 0 {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%s\"}}]}\n\n", strings.Repeat("字", n))
			_ = out.Flush()
			sent += n
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":%d}}\n\ndata: [DONE]\n\n", chars)
	})
}
