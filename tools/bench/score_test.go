package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJudge(t *testing.T) {
	const good, bad = "达标", "**不达标**"
	for _, c := range []struct {
		name, right, speed string
		scores, syncs      [2]int // 压测前后的分数、每秒刷盘次数，比分数线高多少
		want               string // “合起来”后面的
		ok                 bool
	}{
		{"都好", good, good, [2]int{100, 100}, [2]int{100, 100}, "达标", true},
		{"慢了", good, bad, [2]int{100, 100}, [2]int{100, 100}, "**不达标**", false},
		{"丢了", bad, good, [2]int{100, 100}, [2]int{100, 100}, "**不达标**", false},
		{"机器太慢，用时正常", good, good, [2]int{-100, 100}, [2]int{100, 100}, "**机器太慢，快慢没有判定**；没有丢消息，没有出错", true},
		{"机器太慢，用时也慢", good, bad, [2]int{100, -100}, [2]int{100, 100}, "**机器太慢，快慢没有判定**；没有丢消息，没有出错", true},
		{"磁盘太慢", good, bad, [2]int{100, 100}, [2]int{100, -1}, "**机器太慢，快慢没有判定**；没有丢消息，没有出错", true},
		{"机器太慢，丢了", bad, good, [2]int{-100, -100}, [2]int{100, 100}, "**不达标**；**机器太慢，别的快慢没有判定**", false},
		{"机器太慢，到了 3 秒", good, "**不达标，到了 3 秒**", [2]int{-100, -100}, [2]int{100, 100}, "**不达标**；**机器太慢，别的快慢没有判定**", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			scores, result := filepath.Join(dir, "score"), filepath.Join(dir, "k6.md")
			lines := `{"Model":"别的","Cores":4,"Score":1}` + "\n" // 更早的一次，不看
			for i, d := range c.scores {
				lines += fmt.Sprintf(`{"Model":"某型号","Cores":4,"Score":%d,"Syncs":%d,"Stolen":%d,"Total":%d,"Waited":%d,"At":%d}`+"\n",
					minScore+d, minSyncs+c.syncs[i], 10+20*i, 1000*(i+1), 7+50*i, 1000*(i+1))
			}
			text := "| 消息 | P95 < 1 秒：" + c.speed + " |\n\n- 没丢、没有出错：" + c.right + "\n- 快慢合起来：" + c.speed + "\n"
			for path, s := range map[string]string{scores: lines, result: text} {
				if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var out strings.Builder
			if err := judge(scores, result, &out); (err == nil) != c.ok {
				t.Errorf("判定 %v，应该通过：%v", err, c.ok)
			}
			got := out.String()
			for _, want := range []string{"- 合起来：" + c.want + "\n", "- 没丢、没有出错：" + c.right + "\n", "- 机器：某型号，4 核；", "抢走的 CPU 2.0%", "等磁盘的时间 5.0%"} {
				if !strings.Contains(got, want) {
					t.Errorf("没有写 %q：\n%s", want, got)
				}
			}
			speed := c.speed
			if min(c.scores[0], c.scores[1], c.syncs[0], c.syncs[1]) < 0 && !strings.Contains(speed, "，") {
				speed = "没有判定"
			}
			if n := strings.Count(got, "："+speed+" |\n") + strings.Count(got, "- 快慢合起来："+speed+"\n"); n != 2 {
				t.Errorf("用时那两处应该写 %q：\n%s", speed, got)
			}
		})
	}
}

func TestJudgeIncomplete(t *testing.T) {
	dir := t.TempDir()
	scores, result := filepath.Join(dir, "score"), filepath.Join(dir, "k6.md")
	if err := os.WriteFile(result, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := saveScore(scores, 50*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := judge(scores, result, &out); err == nil {
			t.Errorf("打过 %d 次分，k6 什么也没写，应该报错：\n%s", i+1, out.String())
		}
	}
}
