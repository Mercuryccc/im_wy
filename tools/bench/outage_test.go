package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOutageReport(t *testing.T) {
	dir := t.TempDir()
	run := func(cuts, log string) (string, error) {
		for name, data := range map[string]string{"cuts": cuts, "log": log} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var out strings.Builder
		err := outageReport(filepath.Join(dir, "log"), filepath.Join(dir, "cuts"), 2, &out)
		return out.String(), err
	}
	const redis = "Redis 登录/就绪检查 10000 40000 41000 90000\n"
	chat := func(events, rest string) string {
		return `{"events":[["发消息",1000,20,""]` + events + `],"sent":2,"acked":2,"expected":4,"pushed":4,"down":[` + rest + "]}\n"
	}
	// 停着时登录不了，服务能用 2 秒后最后失败一次，之后就好；聊天不受影响
	login := `{"events":[["登录",2000,30,""],["登录",9990,2010,"HTTP 500"],["登录",42000,1000,"HTTP 500"],["登录",50000,10,""]]}` + "\n"
	got, err := run(redis, "k6 自己的日志\n"+chat(`,["发消息",20000,900,""]`, "")+login)
	if err != nil {
		t.Errorf("都符合要求却报了：%v\n%s", err, got)
	}
	for _, want := range []string{"停了 30 秒，发出启动命令后 1.0 秒", "| 登录 | 1 | 1 | 2.0 秒 | HTTP 500 ×1 | 2.0 秒 |", "| 发消息 | 1 | 0 | 0.9 秒 |  | 不受影响 |"} {
		if !strings.Contains(got, want) {
			t.Errorf("没有 %q：\n%s", want, got)
		}
	}
	for name, c := range map[string]struct{ cuts, log, want string }{
		"聊天受影响":  {redis, chat(`,["发消息",20000,900,"internal"]`, "15000"), "停 Redis 影响了“发消息”"},
		"启动时受影响": {redis, chat(`,["发消息",40500,10,"internal"]`, ""), "停 Redis 影响了“发消息”"},
		"断线":     {redis, chat("", "15000"), "停 Redis 时有 1 个终端断线"},
		"一直没恢复":  {redis, chat("", "") + `{"events":[["登录",80000,10,"HTTP 500"]]}`, "没有在 30 秒内好"},
		"停之前就坏":  {redis, chat(`,["发消息",3000,10,"internal"]`, ""), "还没停服务时“发消息”就失败过"},
		"丢了":     {redis, chat("", "") + `{"events":[],"sent":1,"acked":1}`, "丢了或者存重了"},
		"没确认":    {redis, strings.Replace(chat("", ""), `"acked":2`, `"acked":1`, 1), "有 1 条消息到最后也没有确认"},
	} {
		if got, err := run(c.cuts, c.log); err == nil || !strings.Contains(got, c.want) {
			t.Errorf("%s：没有报出 %q：%v\n%s", name, c.want, err, got)
		}
	}
	// 停 MySQL 时什么都不能用是应当的
	if got, err := run("MySQL 全部 10000 40000 41000 90000\n", chat(`,["发消息",20000,900,"internal"]`, "15000")); err != nil {
		t.Errorf("停 MySQL：%v\n%s", err, got)
	}
}
