package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// resources 把 mixed.sh 每隔一阵记下的用量汇总成表：第一行是列名，第一列是开始后的秒数，其余每行一次。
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
	return nil
}
