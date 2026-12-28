package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// resources 把 mixed.sh 每隔一阵记下的用量汇总成表：第一行是列名，第一列是开始后的秒数，其余每行一次。
// 三小时以上的，另外看有没有哪一项一直在涨，有就返回错误。
func resources(path string, to io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	names := strings.Fields(lines[0])
	var rows [][]float64
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) != len(names) { // 正好哪个服务没答上来，这一次不算
			continue
		}
		row := make([]float64, len(f))
		for i, s := range f {
			if row[i], err = strconv.ParseFloat(s, 64); err != nil {
				return fmt.Errorf("用量记录 %q：%w", line, err)
			}
		}
		rows = append(rows, row)
	}
	if len(rows) < 3 {
		return fmt.Errorf("只记到 %d 次用量", len(rows))
	}
	_, _ = fmt.Fprintf(to, "| 用量（记了 %d 次，漏了 %d 次） | 开始前 | 平均 | 最高 | 结束后 |\n| --- | --- | --- | --- | --- |\n", len(rows), len(lines)-1-len(rows))
	last := len(rows) - 1
	for i := 1; i < len(names); i++ {
		sum, most := 0.0, 0.0
		for _, r := range rows[1:last] {
			sum += r[i]
			most = max(most, r[i])
		}
		_, _ = fmt.Fprintf(to, "| %s | %.0f | %.0f | %.0f | %.0f |\n", names[i], rows[0][i], sum/float64(last-1), most, rows[last][i])
	}
	switch ran := rows[last][0] / 3600; {
	case ran >= 3:
	case ran >= 1:
		_, _ = fmt.Fprintf(to, "\n只挂了 %.1f 小时，不到 3 小时看不出有没有哪一项一直在涨，没有判断。\n", ran)
		return nil
	default:
		return nil
	}
	return growth(names, rows[1:last], to)
}

// warmup 是开头去掉多少秒：AI 任务的结果在 Redis 里留 1 小时，这类键头 1 小时只增不减；缓存、连接池也要一阵才到平时的样子。
const warmup = 70 * 60

// leak 是最后一段比第一段至少多多少、多几成，才当作一直在涨；波动和很小的数不算。
// 协程、文件、连接和存活的堆在消息量不变时本来就平稳，只看多了多少；内存 MB 是进程占的，Go 本来就会慢慢变大，放宽到一成。
func leak(name string) (least, ratio float64) {
	switch {
	case strings.HasSuffix(name, "协程"), strings.HasSuffix(name, "打开的文件"), strings.HasSuffix(name, "连接"):
		return 50, 0
	case strings.HasSuffix(name, "堆MB"):
		return 10, 0
	}
	return 20, 0.1
}

// growth 去掉开头的 warmup（不到一成时去掉一成），其余平分成四段比平均值，一段比一段高、又多出 leak 那么多的算一直在涨。
func growth(names []string, rows [][]float64, to io.Writer) error {
	skip := max(warmup, rows[len(rows)-1][0]/10)
	for len(rows) > 0 && rows[0][0] < skip {
		rows = rows[1:]
	}
	if len(rows) < 8 {
		return fmt.Errorf("只记到 %d 次用量，看不出有没有一直涨", len(rows))
	}
	_, _ = fmt.Fprint(to, "\n| 分四段看平均 | 第一段 | 第二段 | 第三段 | 第四段 | 每小时变化 | |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	bad, hours := false, 0.0 // hours 是第一段的平均时刻到第四段的
	for i := range names {
		var avg [4]float64
		for q := range avg {
			part := rows[len(rows)*q/4 : len(rows)*(q+1)/4]
			for _, r := range part {
				avg[q] += r[i] / float64(len(part))
			}
		}
		more, note := avg[3]-avg[0], ""
		if i == 0 {
			hours = more / 3600
			continue
		}
		least, ratio := leak(names[i])
		if avg[0] < avg[1] && avg[1] < avg[2] && avg[2] < avg[3] && more >= least && more >= avg[0]*ratio {
			bad, note = true, "**一直在涨**"
		}
		_, _ = fmt.Fprintf(to, "| %s | %.0f | %.0f | %.0f | %.0f | %+.1f | %s |\n", names[i], avg[0], avg[1], avg[2], avg[3], more/hours, note)
	}
	if bad {
		return errors.New("有的用量一直在涨")
	}
	return nil
}
