package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// usage 是整台机器和 Elasticsearch 到某一刻为止的累计用量，每一轮查询前后各取一次，
// 用来分清慢在哪里：文件缓存放不下、后台合并抢磁盘、GC，还是 CPU 不够。
type usage struct {
	at                           time.Time
	read, reread, written, cache int64 // 字节；reread 是挤出文件缓存后又读回来的，cache 是现在的文件缓存
	cpu, idle, iowait            int64 // 时钟数，cpu 是全部
	merged, gc                   time.Duration
	merging, mergingBytes        int64 // 正在做的合并：做完才计入 merged
}

// readUsage 读 proc（/proc，只有 Linux 有）和 Elasticsearch 的统计。
func readUsage(ctx context.Context, e *ES, proc fs.FS) (usage, error) {
	u := usage{at: time.Now()}
	v := map[string]int64{}
	for _, name := range []string{"vmstat", "meminfo", "stat"} {
		b, err := fs.ReadFile(proc, name)
		if err != nil {
			return u, err
		}
		for line := range strings.Lines(string(b)) {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			v[strings.TrimSuffix(f[0], ":")], _ = strconv.ParseInt(f[1], 10, 64)
			if f[0] == "cpu" && len(f) > 8 { // user nice system idle iowait irq softirq steal，再后面的已经含在 user 里
				for i, s := range f[1:9] {
					n, _ := strconv.ParseInt(s, 10, 64)
					u.cpu += n
					switch i {
					case 3:
						u.idle = n
					case 4:
						u.iowait = n
					}
				}
			}
		}
	}
	for _, k := range []string{"pgpgin", "pgpgout", "workingset_refault_file", "Cached"} {
		if _, ok := v[k]; !ok {
			return u, fmt.Errorf("/proc 里没有 %s", k)
		}
	}
	u.read, u.written = v["pgpgin"]<<10, v["pgpgout"]<<10
	u.reread = v["workingset_refault_file"] * int64(os.Getpagesize())
	u.cache = (v["Buffers"] + v["Cached"] + v["SReclaimable"]) << 10 // 和 free 的 buff/cache 一样

	var res struct {
		Nodes map[string]struct {
			Indices struct {
				Merges struct {
					Current int64
					Bytes   int64 `json:"current_size_in_bytes"`
					Millis  int64 `json:"total_time_in_millis"`
				}
			}
			JVM struct {
				GC struct {
					Collectors map[string]struct {
						Millis int64 `json:"collection_time_in_millis"`
					}
				}
			}
		}
	}
	if err := e.do(ctx, "GET", "/_nodes/stats/indices,jvm?filter_path=nodes.*.indices.merges,nodes.*.jvm.gc", nil, &res); err != nil {
		return u, err
	}
	for _, n := range res.Nodes {
		u.merging += n.Indices.Merges.Current
		u.mergingBytes += n.Indices.Merges.Bytes
		u.merged += time.Duration(n.Indices.Merges.Millis) * time.Millisecond
		for _, c := range n.JVM.GC.Collectors {
			u.gc += time.Duration(c.Millis) * time.Millisecond
		}
	}
	return u, nil
}

// since 说明从 from 到 u 这段时间用了多少。
func (u usage) since(from usage) string {
	gb := func(n int64) string { return fmt.Sprintf("%.2f GB", float64(n)/1e9) }
	percent := func(n int64) float64 { return float64(n) * 100 / float64(max(1, u.cpu-from.cpu)) }
	idle, iowait := u.idle-from.idle, u.iowait-from.iowait
	return fmt.Sprintf("- 这一轮 %.0f 秒，整台机器从磁盘读 %s（其中 %s 是挤出文件缓存后又读回来的），写 %s；CPU 忙 %.0f%%，等磁盘 %.0f%%；文件缓存从 %s 到 %s\n"+
		"- Elasticsearch：做完的合并用时 %.1f 秒，正在做的合并从 %d 个（%s）到 %d 个（%s）；GC %d 毫秒\n",
		u.at.Sub(from.at).Seconds(), gb(u.read-from.read), gb(u.reread-from.reread), gb(u.written-from.written),
		percent(u.cpu-from.cpu-idle-iowait), percent(iowait), gb(from.cache), gb(u.cache),
		(u.merged - from.merged).Seconds(), from.merging, gb(from.mergingBytes), u.merging, gb(u.mergingBytes), (u.gc - from.gc).Milliseconds())
}
