package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CI 每次分到的机器快慢能差一倍，压测端、服务端和数据库又在同一台上抢 CPU：同样的强度，慢的机器上用时能差四五倍。
// 压测前后各用一段固定的计算给机器打分，分数不够的，快慢不作判定。不看压测时的 CPU 占用：服务端自己变慢，占用也会高。

// minScore 是分数线。CI 上打过 20 台：386 到 443 分的 9 台（AMD 7763、Intel 8370C、较慢的 AMD 9V74），466 到 762 分的 11 台。
// 476 分的 Intel 8573C 上，混合压测时 CPU 平均 55%，P95 都不到 0.3 秒，还看得出服务端的快慢，所以线定在它下面的空档里。
const minScore = 450

// scoreRow 是打分用的数据，和服务端平常做的差不多：编解码 JSON、排序、查表、分配内存。
type scoreRow struct {
	ID   int      `json:"id"`
	Name string   `json:"name"`
	Tags []string `json:"tags"`
	Text string   `json:"text"`
}

func scoreRows() []scoreRow {
	r := rand.New(rand.NewPCG(1, 2)) // 每次都一样
	word := func() string { return fmt.Sprintf("%x", r.Uint32()) }
	rows := make([]scoreRow, 500)
	for i := range rows {
		text := make([]string, 40)
		for j := range text {
			text[j] = word()
		}
		rows[i] = scoreRow{i, word(), []string{word(), word()}, strings.Join(text, " ")}
	}
	return rows
}

// scoreWork 做一份，返回数出来的不同的词数，免得被编译器优化掉。
func scoreWork(rows []scoreRow) (int, error) {
	b, err := json.Marshal(rows)
	if err != nil {
		return 0, err
	}
	var back []scoreRow
	if err := json.Unmarshal(b, &back); err != nil {
		return 0, err
	}
	slices.SortFunc(back, func(a, b scoreRow) int { return strings.Compare(a.Text, b.Text) })
	seen := map[string]int{}
	for _, r := range back {
		for w := range strings.FieldsSeq(r.Text) {
			seen[w]++
		}
	}
	return len(seen), nil
}

// score 用上所有的核算 d 这么久，返回平均每秒做完几份。
func score(d time.Duration) (float64, error) {
	rows := scoreRows()
	var done atomic.Int64
	var failed atomic.Value
	var wg sync.WaitGroup
	begin := time.Now()
	for range runtime.NumCPU() {
		wg.Go(func() {
			for time.Since(begin) < d {
				if _, err := scoreWork(rows); err != nil {
					failed.Store(err)
					return
				}
				done.Add(1)
			}
		})
	}
	wg.Wait()
	if err, ok := failed.Load().(error); ok {
		return 0, err
	}
	return float64(done.Load()) / time.Since(begin).Seconds(), nil
}

// machine 是打一次分的结果；Stolen、Total 是打完那一刻累计的 CPU 时间，用来算两次之间被抢走多少。
type machine struct {
	Model         string
	Cores         int
	Score         float64
	Stolen, Total int64
}

// saveScore 打一次分，在 path 末尾加一行。
func saveScore(path string, d time.Duration) error {
	n, err := score(d)
	if err != nil {
		return err
	}
	m := machine{Model: "型号不明", Cores: runtime.NumCPU(), Score: n}
	if info, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		if _, rest, ok := strings.Cut(string(info), "model name"); ok {
			line, _, _ := strings.Cut(rest, "\n")
			m.Model = strings.TrimLeft(line, "\t :")
		}
	}
	if stat, err := os.ReadFile("/proc/stat"); err == nil {
		if l, ok := parseLoad(string(stat), time.Now()); ok {
			m.Stolen, m.Total = l.stolen, l.total
		}
	}
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

// judge 打印 k6 的结果 path，按 scores 里最后两次打分（压测前、压测后）定下来算不算达标。mixed.js、search.js 写的结果里，
// “- 没丢”开头的一行说有没有丢、有没有出错，“- 快慢”开头的一行是各项用时合起来，两行都要有，不然就是 k6 没有跑完。
// 机器太慢时，用时那几处的“达标”“**不达标**”都换成“没有判定”；P95 到了 3 秒的、没有测到的，写成“**不达标，……**”，不换。
func judge(scores, path string, to io.Writer) error {
	data, err := os.ReadFile(scores)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 {
		return errors.New("压测前后各要打一次分")
	}
	var m [2]machine
	for i, line := range lines[len(lines)-2:] {
		if err := json.Unmarshal([]byte(line), &m[i]); err != nil {
			return fmt.Errorf("打分的记录 %q：%w", line, err)
		}
	}
	result, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	slow := min(m[0].Score, m[1].Score) < minScore
	unsure := strings.NewReplacer("**不达标，", "**不达标，", "**不达标**", "没有判定", "达标", "没有判定") // 第一对是不换的
	var out strings.Builder
	right, speed := false, false
	for line := range strings.Lines(string(result)) {
		switch {
		case strings.HasPrefix(line, "- 没丢"):
			right = true
		default:
			speed = speed || strings.HasPrefix(line, "- 快慢")
			if slow {
				line = unsure.Replace(line)
			}
		}
		out.WriteString(line)
	}
	text, stolen := out.String(), "-"
	if d := m[1].Total - m[0].Total; m[0].Total > 0 && d > 0 {
		stolen = fmt.Sprintf("%.1f%%", float64(m[1].Stolen-m[0].Stolen)*100/float64(d))
	}
	_, _ = fmt.Fprintf(to, "%s- 机器：%s，%d 核；压测前打 %.0f 分，压测后 %.0f 分，低于 %d 分的不判定快慢；两次之间被别的虚拟机抢走的 CPU %s\n",
		text, m[1].Model, m[1].Cores, m[0].Score, m[1].Score, minScore, stolen)
	if !right || !speed {
		return errors.New("k6 没有跑完")
	}
	bad, note := strings.Contains(text, "不达标"), ""
	if slow {
		note = "**机器太慢，快慢没有判定**"
	}
	switch {
	case bad && slow:
		note = "**不达标**；**机器太慢，别的快慢没有判定**"
	case bad:
		note = "**不达标**"
	case slow:
		note += "；没有丢消息，没有出错"
	default:
		note = "达标"
	}
	_, _ = fmt.Fprintf(to, "- 合起来：%s\n", note)
	if bad {
		return errors.New("不达标")
	}
	return nil
}
