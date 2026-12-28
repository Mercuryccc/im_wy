package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// chatDevice 是 chat.js 里一个终端打印的原始数据；时间都是毫秒。
type chatDevice struct {
	Device   string         `json:"device"`
	Sent     int            `json:"sent"`
	Acked    int            `json:"acked"`
	Expected int            `json:"expected"`
	Pushed   int            `json:"pushed"`
	Ack      []int64        `json:"ack"`  // 发出到收到响应
	Push     []int64        `json:"push"` // 发送者发出到这个终端收到推送
	Down     []int64        `json:"down"` // 断开的时刻
	Up       []int64        `json:"up"`   // 每次认证成功的时刻
	Errors   map[string]int `json:"errors"`
	Read     *readDevice    `json:"read"`
}

// readDevice 是“大群里同时上报已读”那几次多出来的数据，字段的意思见 chat.js。
type readDevice struct {
	Open    bool    `json:"open"`
	Sample  bool    `json:"sample"`
	Notices int     `json:"notices"`
	Marks   int     `json:"marks"`
	Mark    []int64 `json:"mark"`
	Reads   int     `json:"reads"`
	Bytes   int64   `json:"bytes"`
	Full    []int64 `json:"full"`
}

// readReport 汇总已读：上报一次不少，打开着会话的每个终端收到成员已读的次数不少于通知数，抽查的终端每条通知都等到了全部已读，没打开会话的一次成员已读也没收到。
// 用时没有定过标准，只列出来。
func readReport(devices []chatDevice) bool {
	var mark, full []int64
	var open, sample, notices, marks, reads, leaked, few int
	var bytes int64
	for _, d := range devices {
		r := d.Read
		if r == nil {
			return true
		}
		notices += r.Notices
		marks += r.Marks
		mark, full = append(mark, r.Mark...), append(full, r.Full...)
		if r.Sample {
			sample++
		}
		if r.Open {
			open++
			reads += r.Reads
			bytes += r.Bytes
		} else {
			leaked += r.Reads
		}
	}
	for _, d := range devices {
		if d.Read.Open && d.Read.Reads < notices {
			few++
		}
	}
	line := func(label string, v []int64) {
		d := millis(v)
		fmt.Printf("- %s：P50 %d 毫秒，P95 %d 毫秒，P99 %d 毫秒，最长 %d 毫秒\n", label, quantile(d, .5).Milliseconds(),
			quantile(d, .95).Milliseconds(), quantile(d, .99).Milliseconds(), quantile(d, 1).Milliseconds())
	}
	fmt.Printf("- %d 个终端打开着这个群，来了 %d 条通知；上报已读 %d 次，确认 %d 次\n", open, notices, marks, len(mark))
	line("上报已读到收到确认", mark)
	line(fmt.Sprintf("通知发出到看见全部已读（抽查 %d 个终端，应有 %d 次，实际 %d 次；含客户端等的 1 秒，服务端每 2 秒合并推一次）", sample, notices*sample, len(full)), full)
	fmt.Printf("- 成员已读推送 %d 次，平均每次 %.1f KB；打开着的终端里收到的次数比通知少的有 %d 个（应为 0）；没打开这个群的 %d 个终端收到 %d 次（应为 0）\n",
		reads, float64(bytes)/1e3/float64(max(1, reads)), few, len(devices)-open, leaked)
	ok := notices > 0 && marks > 0 && len(mark) == marks && len(full) == notices*sample && few == 0 && leaked == 0
	fmt.Printf("- 已读一次不少，只推给打开着的终端：%s\n", verdict(ok))
	return ok
}

// restart 是一次重启：停掉旧进程、启动新进程、新进程就绪的时刻。
type restart struct {
	how                  string
	killed, start, ready int64
}

// readChat 读 k6 的输出，挑出 chat.js 打印的行。
func readChat(path string) ([]chatDevice, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []chatDevice
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, `{"device"`) {
			var d chatDevice
			if err := json.Unmarshal([]byte(line), &d); err != nil {
				return nil, fmt.Errorf("k6 的输出读不出来：%w", err)
			}
			out = append(out, d)
		}
	}
	return out, sc.Err()
}

// readRestarts 读 server.sh 记下的重启：每行“方式 停止 启动 就绪”。
func readRestarts(path string) ([]restart, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []restart
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var r restart
		if _, err := fmt.Sscan(line, &r.how, &r.killed, &r.start, &r.ready); err != nil {
			return nil, fmt.Errorf("重启记录 %q：%w", line, err)
		}
		out = append(out, r)
	}
	return out, nil
}

// reconnected 返回停掉之后重新连上的终端数，和最后一个连上的时刻。
func (r restart) reconnected(devices []chatDevice) (n int, last int64) {
	for _, d := range devices {
		for _, up := range d.Up {
			if up > r.killed {
				n++
				last = max(last, up)
				break
			}
		}
	}
	return n, last
}

func millis(v []int64) []time.Duration {
	out := make([]time.Duration, len(v))
	for i, x := range v {
		out[i] = time.Duration(x) * time.Millisecond
	}
	return out
}

// chatReport 汇总一次 k6 运行。没有重启时，应收到的推送必须一条不少。没达标时全部打印完再返回错误。
func chatReport(k6Log, restartLog string) error {
	devices, err := readChat(k6Log)
	if err != nil {
		return err
	}
	restarts, err := readRestarts(restartLog)
	if err != nil {
		return err
	}
	if len(devices) != 2*numUsers {
		return fmt.Errorf("应有 %d 个终端的数据，只有 %d 个", 2*numUsers, len(devices))
	}
	var ack, push []int64
	var sum chatDevice
	sum.Errors = map[string]int{}
	online := 0
	for _, d := range devices {
		ack, push = append(ack, d.Ack...), append(push, d.Push...)
		sum.Sent += d.Sent
		sum.Acked += d.Acked
		sum.Expected += d.Expected
		sum.Pushed += d.Pushed
		if len(d.Up) > 0 {
			online++
		}
		for k, n := range d.Errors {
			sum.Errors[k] += n
		}
	}
	fmt.Printf("- 连上 %d 个终端；发出 %d 条、确认 %d 条；应收到推送 %d 次，实际 %d 次；出错 %v\n",
		online, sum.Sent, sum.Acked, sum.Expected, sum.Pushed, sum.Errors)
	ok := true
	for _, x := range []struct {
		label string
		v     []int64
	}{{"发出到收到确认", ack}, {"发出到对方收到", push}} {
		d := millis(x.v)
		fast := len(d) > 0 && quantile(d, .95) < time.Second
		ok = ok && fast
		fmt.Printf("- %s：P50 %d 毫秒，P95 %d 毫秒，P99 %d 毫秒，最长 %d 毫秒（P95 < 1 秒：%s）\n", x.label, quantile(d, .5).Milliseconds(),
			quantile(d, .95).Milliseconds(), quantile(d, .99).Milliseconds(), quantile(d, 1).Milliseconds(), verdict(fast))
	}
	for _, r := range restarts {
		n, last := r.reconnected(devices)
		back := n == len(devices) && last-r.start <= 10_000
		ok = ok && back
		sec := func(ms int64) float64 { return float64(ms) / 1000 }
		fmt.Printf("- 重启（%s）：停机 %.1f 秒后就绪；%d 个终端重新连上，最后一个在启动后 %.1f 秒、停掉后 %.1f 秒（启动后 10 秒内全部重连：%s）\n",
			r.how, sec(r.ready-r.killed), n, sec(last-r.start), sec(last-r.killed), verdict(back))
	}
	ok = readReport(devices) && ok
	if len(restarts) == 0 && (sum.Pushed != sum.Expected || sum.Acked != sum.Sent || len(sum.Errors) > 0) {
		return fmt.Errorf("有消息没送到或出错")
	}
	if !ok {
		return fmt.Errorf("实测没有达标")
	}
	return nil
}
