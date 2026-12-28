package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CI 每次分到的机器快慢能差一倍，压测端、服务端和数据库又在同一台上抢 CPU：同样的强度，慢的机器上用时能差四五倍。
// 压测前后各用一段固定的计算和刷盘给机器打分，太慢的，快慢不作判定。不看压测时的 CPU 占用：服务端自己变慢，占用也会高。

// minScore 是分数线。CI 上带着打分压过 20 份混合压测，按两次里低的那次排：AMD 7763 有 5 份，359 到 375 分，上报已读的 P95 是
// 0.6 到 0.9 秒，离 1 秒太近；接着是 Intel 8573C 的 3 份，413 到 425 分，0.4 到 0.5 秒，还看得出服务端的快慢；其余 12 份都在 433 分以上。
const minScore = 400

// maxSync 是最慢的一次刷盘，毫秒。16 份量过的里，12 份在 41 毫秒以内；另外 4 份 240 到 432 毫秒，都是 AMD 9V74：分数有 477 到 516，
// 磁盘却时不时停一下，混合压测的三份里有两份上报已读的 P95 接近 0.9 秒。每秒刷几次分不出来：最快的一档里也有只刷 4600 次的。
const maxSync = 100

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

// scoreDisk 在 dir 里每次写 16 KB、等它写到磁盘，做 d 这么久，返回平均每秒几次和最慢的一次。
// 数据库每次提交都要刷盘：磁盘慢，发消息、上传都慢，上面那一段看不出来。
func scoreDisk(dir string, d time.Duration) (perSecond float64, slowest time.Duration, err error) {
	f, err := os.CreateTemp(dir, "score-*")
	if err != nil {
		return 0, 0, err
	}
	defer func() { err = errors.Join(err, f.Close(), os.Remove(f.Name())) }()
	const blocks = 64
	block := make([]byte, 16<<10)
	if _, err := f.Write(make([]byte, blocks*len(block))); err != nil { // 先占好地方，和数据库的日志文件一样反复写
		return 0, 0, err
	}
	n, begin := 0, time.Now()
	for time.Since(begin) < d {
		at := time.Now()
		block[0]++
		if _, err := f.WriteAt(block, int64(n%blocks*len(block))); err != nil {
			return 0, 0, err
		}
		if err := f.Sync(); err != nil {
			return 0, 0, err
		}
		slowest = max(slowest, time.Since(at))
		n++
	}
	return float64(n) / time.Since(begin).Seconds(), slowest, nil
}

// machine 是打一次分的结果。后面几项是打完那一刻累计的，用来算两次之间的：Stolen、Total 是 CPU 时间，
// Waited 是至少有一个进程在等磁盘的时间，At 是时刻，都是微秒。
type machine struct {
	Model              string
	Cores              int
	Score, Syncs, Slow float64 // 每秒做完几份、刷盘几次、最慢的一次刷盘几毫秒
	Stolen, Total      int64
	Waited, At         int64
}

// saveScore 打一次分，在 path 末尾加一行。
func saveScore(path string, d time.Duration) error {
	n, err := score(d)
	if err != nil {
		return err
	}
	syncs, slowest, err := scoreDisk(filepath.Dir(path), d/2)
	if err != nil {
		return err
	}
	m := machine{Model: "型号不明", Cores: runtime.NumCPU(), Score: n, Syncs: syncs, Slow: float64(slowest.Microseconds()) / 1000, At: time.Now().UnixMicro()}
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
	if io, err := os.ReadFile("/proc/pressure/io"); err == nil { // 第一行：some avg10=0.00 avg60=0.00 avg300=0.00 total=123
		some, _, _ := strings.Cut(string(io), "\n")
		_, total, _ := strings.Cut(some, "total=")
		m.Waited, _ = strconv.ParseInt(total, 10, 64)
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
	slow := min(m[0].Score, m[1].Score) < minScore || max(m[0].Slow, m[1].Slow) > maxSync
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
	text := out.String()
	share := func(from, to, begin, end int64) string { // 两次之间占百分之几
		if begin == 0 || end <= begin {
			return "-"
		}
		return fmt.Sprintf("%.1f%%", float64(to-from)*100/float64(end-begin))
	}
	_, _ = fmt.Fprintf(to, "%s- 机器：%s，%d 核；压测前、后各打 %.0f、%.0f 分，每秒刷盘 %.0f、%.0f 次，最慢的一次 %.0f 毫秒；低于 %d 分，或者最慢的一次超过 %d 毫秒，不判定快慢\n",
		text, m[1].Model, m[1].Cores, m[0].Score, m[1].Score, m[0].Syncs, m[1].Syncs, max(m[0].Slow, m[1].Slow), minScore, maxSync)
	_, _ = fmt.Fprintf(to, "- 压测期间：被别的虚拟机抢走的 CPU %s，有进程在等磁盘的时间 %s\n",
		share(m[0].Stolen, m[1].Stolen, m[0].Total, m[1].Total), share(m[0].Waited, m[1].Waited, m[0].At, m[1].At))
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
