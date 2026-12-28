package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// 汇总 outage.js 的记录：逐个停掉依赖服务时，各种功能受不受影响、恢复后多久好，确认过的消息丢没丢。

// recoverMax 是服务能用以后，各种功能最晚多久要恢复。
const recoverMax = 30 * time.Second

// cut 是停一个依赖服务：停掉、发出启动命令、服务自己能用、这一段结束的时刻，毫秒。
// may 是按接口文档停着时可以不能用的功能，其余的应当照常、终端也不断线；停 MySQL 是“全部”。
type cut struct {
	name                   string
	may                    []string
	stopped, start, up, to int64
}

// try 是把一种功能试一次。
type try struct {
	name     string
	from, to int64
	why      string // 没成的原因
}

type outageLog struct {
	Events                        [][4]any `json:"events"`
	Sent, Acked, Expected, Pushed int
	Down                          []int64 // 断线的时刻
}

// outageReport 的 stored 是这段时间数据库里多出来的消息条数。
func outageReport(k6Log, cutsFile string, stored int, to io.Writer) error {
	cuts, err := readCuts(cutsFile)
	if err != nil {
		return err
	}
	f, err := os.Open(k6Log)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var sum outageLog
	var names []string
	tries := map[string][]try{}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		if !strings.HasPrefix(sc.Text(), `{"events"`) {
			continue
		}
		var one outageLog
		if err := json.Unmarshal(sc.Bytes(), &one); err != nil {
			return fmt.Errorf("k6 的输出读不出来：%w", err)
		}
		sum.Sent, sum.Acked, sum.Expected, sum.Pushed = sum.Sent+one.Sent, sum.Acked+one.Acked, sum.Expected+one.Expected, sum.Pushed+one.Pushed
		sum.Down = append(sum.Down, one.Down...)
		for _, e := range one.Events {
			name, at, ms, why := e[0].(string), int64(e[1].(float64)), int64(e[2].(float64)), e[3].(string)
			if tries[name] == nil {
				names = append(names, name)
			}
			tries[name] = append(tries[name], try{name, at, at + ms, why})
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(names) == 0 {
		return errors.New("k6 没有留下记录")
	}
	slices.Sort(names)
	var bad []string
	for _, name := range names {
		for _, t := range tries[name] {
			if t.why != "" && t.to < cuts[0].stopped {
				bad = append(bad, fmt.Sprintf("还没停服务时“%s”就失败过（%s）", name, t.why))
				break
			}
		}
	}
	for _, c := range cuts {
		_, _ = fmt.Fprintf(to, "\n**停 %s**：停了 %.0f 秒，发出启动命令后 %.1f 秒服务自己能用。这段时间有 %d 个终端断线。\n\n", c.name,
			float64(c.start-c.stopped)/1000, float64(c.up-c.start)/1000, count(sum.Down, c.stopped, c.to))
		_, _ = fmt.Fprint(to, "| 功能 | 停着时试了几次 | 没成 | 最长 | 没成的原因 | 服务能用后多久全好 |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, name := range names {
			line, failed, back := c.line(tries[name])
			_, _ = fmt.Fprintf(to, "| %s | %s |\n", name, line)
			if back > recoverMax {
				bad = append(bad, fmt.Sprintf("%s 恢复后，“%s”没有在 %.0f 秒内好", c.name, name, recoverMax.Seconds()))
			}
			if failed > 0 && !c.all() && !slices.Contains(c.may, name) {
				bad = append(bad, fmt.Sprintf("停 %s 时“%s”有 %d 次没成，按文档应当照常", c.name, name, failed))
			}
		}
		if n := count(sum.Down, c.stopped, c.to); !c.all() && n > 0 {
			bad = append(bad, fmt.Sprintf("停 %s 时有 %d 个终端断线", c.name, n))
		}
	}
	_, _ = fmt.Fprintf(to, "\n- 发出 %d 条消息，最后都确认的 %d 条；数据库里 %d 条；按成员应收到推送 %d 次，实际 %d 次\n", sum.Sent, sum.Acked, stored, sum.Expected, sum.Pushed)
	if sum.Acked != sum.Sent {
		bad = append(bad, fmt.Sprintf("有 %d 条消息到最后也没有确认", sum.Sent-sum.Acked))
	}
	if stored != sum.Acked {
		bad = append(bad, "确认过的和数据库里的条数不一样，丢了或者存重了")
	}
	for _, b := range bad {
		_, _ = fmt.Fprintln(to, "- **"+b+"**")
	}
	if len(bad) > 0 {
		return errors.New("和要求对不上")
	}
	return nil
}

func (c cut) all() bool { return slices.Contains(c.may, "全部") }

func count(at []int64, from, to int64) (n int) {
	for _, x := range at {
		if x >= from && x < to {
			n++
		}
	}
	return n
}

// line 汇总一种功能在这一段里的情况。停着时的失败数含停掉那一刻正在做的；back 是服务能用以后最后一次失败结束的时刻。
func (c cut) line(tries []try) (line string, failed int, back time.Duration) {
	n, longest := 0, int64(0)
	reasons := map[string]int{}
	for _, t := range tries {
		if t.to < c.stopped || t.from >= c.to {
			continue
		}
		if t.from < c.start {
			n++
			longest = max(longest, t.to-t.from)
			if t.why != "" {
				failed++
				reasons[t.why]++
			}
		}
		if t.why != "" {
			back = max(back, time.Duration(t.to-c.up)*time.Millisecond)
		}
	}
	why := make([]string, 0, len(reasons))
	for r, k := range reasons {
		why = append(why, fmt.Sprintf("%s ×%d", r, k))
	}
	slices.Sort(why)
	good := "不受影响"
	if failed > 0 || back > 0 {
		good = fmt.Sprintf("%.1f 秒", back.Seconds())
	}
	return fmt.Sprintf("%d | %d | %.1f 秒 | %s | %s", n, failed, float64(longest)/1000, strings.Join(why, "，"), good), failed, back
}

// readCuts 读 outage.sh 记下的时刻：每行“名称 可以不能用的功能，用 / 分开 停掉 启动 能用 结束”。
func readCuts(path string) ([]cut, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []cut
	for line := range strings.Lines(string(data)) {
		var c cut
		var may string
		if _, err := fmt.Sscan(line, &c.name, &may, &c.stopped, &c.start, &c.up, &c.to); err != nil {
			return nil, fmt.Errorf("停服务的记录 %q：%w", line, err)
		}
		c.may = strings.Split(may, "/")
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("没有停过服务")
	}
	return out, nil
}
