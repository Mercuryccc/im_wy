package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// outageCase 是一次停依赖的记录：先是一切正常的，各个用例在上面改。
type outageCase struct {
	cuts   string
	chats  []terminal
	probes terminal
	ids    []string
}

const (
	redisCut = "Redis\t申请下载票据=HTTP 500/AI查结果=HTTP 500|HTTP 404/就绪检查=HTTP 503\t10000\t40000\t41000\t90000\n"
	esCut    = "Elasticsearch\t全局搜索=HTTP 503|HTTP 422/会话内搜索=降级，退回 MySQL|HTTP 422\t10000\t40000\t50000\t90000\n"
	mysqlCut = "MySQL\t全部/就绪检查=HTTP 503\t10000\t40000\t41000\t90000\n"
	oneID    = "00000000-3e80-7000-8000-000000000001" // 第 16 秒发出
	twoID    = "00000000-3e80-7000-8000-000000000002"
)

// at 把一种功能从第 from 秒到第 to 秒每秒试一次，各用 20 毫秒，都因为 why 没成；空的是成了。
func (c *outageCase) at(name string, from, to int64, why string) {
	for s := from; s < to; s++ {
		c.probes.Events = append(c.probes.Events, [4]any{name, s * 1000, 20, why})
	}
}

// drop 去掉一种功能从第 from 秒到第 to 秒的记录。
func (c *outageCase) drop(name string, from, to int64) {
	c.probes.Events = slices.DeleteFunc(c.probes.Events, func(e [4]any) bool {
		return e[0] == name && e[1].(int64) >= from*1000 && e[1].(int64) < to*1000
	})
}

func (c *outageCase) replace(name string, from, to int64, why string) {
	c.drop(name, from, to)
	c.at(name, from, to, why)
}

// slow 换成每次用 ms 毫秒的。
func (c *outageCase) slow(name string, from, to, ms int64, why string) {
	c.drop(name, from, to)
	for s := from; s < to; s++ {
		c.probes.Events = append(c.probes.Events, [4]any{name, s * 1000, ms, why})
	}
}

func fineOutage(cuts string) *outageCase {
	c := &outageCase{cuts: cuts, ids: []string{oneID, twoID}}
	for _, name := range functions {
		c.at(name, 1, 90, "")
	}
	c.replace("申请下载票据", 11, 41, "HTTP 500")
	c.replace("AI查结果", 11, 41, "HTTP 500")
	c.replace("就绪检查", 11, 43, "HTTP 503")
	c.chats = []terminal{
		{Chat: true, User: 7, Nth: 1, Sent: []string{oneID, twoID}, Acked: []string{oneID, twoID}, Expected: 4, Tops: map[int64]int64{12: 102}},
		{Chat: true, User: 7, Nth: 2, Pushed: 4, Tops: map[int64]int64{12: 102}},
	}
	return c
}

func (c *outageCase) run(t *testing.T) (string, error) {
	t.Helper()
	log := "k6 自己的日志\n"
	for _, x := range append([]terminal{c.probes}, c.chats...) {
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		log += string(b) + "\n"
	}
	dir := t.TempDir()
	for name, data := range map[string]string{"log": log, "cuts": c.cuts, "ids": strings.Join(c.ids, "\n")} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	err := reportOutage(filepath.Join(dir, "log"), filepath.Join(dir, "cuts"), filepath.Join(dir, "ids"), len(c.chats), &out)
	return out.String(), err
}

func TestOutageReport(t *testing.T) {
	fine := fineOutage(redisCut)
	// 记下的停掉时刻前半秒失败的，和第 85 秒开始、做到一半停了下一个服务的：都算下一段的
	fine.probes.Events = append(fine.probes.Events, [4]any{"登录", int64(89500), 20, "HTTP 500"})
	fine.cuts += "MySQL\t全部\t90000\t120000\t121000\t170000\n"
	for _, name := range functions {
		fine.at(name, 90, 170, "")
	}
	fine.probes.Events = append(fine.probes.Events, [4]any{"AI写作", int64(85000), 6000, "HTTP 500"})
	got, err := fine.run(t)
	if err != nil {
		t.Errorf("都符合要求却报了：%v\n%s", err, got)
	}
	for _, want := range []string{
		"停了 30 秒，发出启动命令后 1.0 秒服务自己能用。这段时间有 0 个终端断线，共 0 次。",
		"| 申请下载票据 | 31 | 30 | 没成的 0.02 秒（0.02 秒） | HTTP 500 ×30，第 1.0–30.0 秒 |  | 0.0 秒 |",
		"| 就绪检查 | 31 | 30 | 没成的 0.02 秒（0.02 秒） | HTTP 503 ×30，第 1.0–30.0 秒 | HTTP 503 ×2，第 0.0–1.0 秒 | 1.0 秒 |",
		"| 登录 | 31 | 0 | 0.02 秒（0.02 秒） |  |  | 不受影响 |",
		"发出 2 条消息，最后都确认的 2 条；数据库里 2 条", "应收到推送 4 次，实际 4 次",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("没有 %q：\n%s", want, got)
		}
	}
	for name, c := range map[string]struct {
		change func(c *outageCase)
		want   string
	}{
		"不该受影响的受影响": {func(c *outageCase) { c.replace("登录", 20, 21, "HTTP 500") }, "停 Redis 影响了“登录”"},
		"启动时受影响":    {func(c *outageCase) { c.replace("登录", 40, 41, "HTTP 500") }, "停 Redis 影响了“登录”"},
		"停之前就坏":     {func(c *outageCase) { c.replace("登录", 3, 4, "HTTP 500") }, "没停服务的时候“登录”失败过 1 次，如停服务之前的“HTTP 500”"},
		"停完以后又坏":    {func(c *outageCase) { c.at("登录", 95, 97, "HTTP 500") }, "没停服务的时候“登录”失败过 2 次，如停 Redis 后 85.0 秒的“HTTP 500”"},
		"没试过":       {func(c *outageCase) { c.drop("登录", 0, 90) }, "停 Redis 时“登录”一次也没有试到"},
		"该报错的没报":    {func(c *outageCase) { c.replace("就绪检查", 0, 90, "") }, "停 Redis 时“就绪检查”应当返回“HTTP 503”，没有出现"},
		"报的错不对":     {func(c *outageCase) { c.replace("就绪检查", 20, 21, "HTTP 500") }, "停 Redis 时“就绪检查”应当返回“HTTP 503”，还出现了“HTTP 500”"},
		"停之前 5 秒坏":  {func(c *outageCase) { c.at("登录", 5, 6, "HTTP 500") }, "没停服务的时候“登录”失败过 1 次，如停服务之前的“HTTP 500”"},
		"起来以前就查不到":  {func(c *outageCase) { c.replace("AI查结果", 20, 21, "HTTP 404") }, "停 Redis 时“AI查结果”应当返回“HTTP 500”，还出现了“HTTP 404”"},
		"很久才恢复":     {func(c *outageCase) { c.at("就绪检查", 80, 81, "HTTP 503") }, "Redis 恢复后，“就绪检查”没有在 30 秒内好"},
		"最后还没好": {func(c *outageCase) {
			c.cuts = strings.Replace(redisCut, "90000", "72000", 1)
			c.drop("就绪检查", 43, 90)
		}, "停 Redis 这一段的最后一次“就绪检查”还是没成"},
		"没测到恢复": {func(c *outageCase) { c.cuts = strings.Replace(redisCut, "90000", "60000", 1) }, "Redis 能用以后只看了 19 秒，没有测到恢复"},
		"没起来":   {func(c *outageCase) { c.cuts = strings.Replace(redisCut, "41000", "0", 1) }, "Redis 没有起来，后面的没有再停"},
		"发消息慢": {func(c *outageCase) {
			for s := int64(12); s < 20; s++ {
				c.probes.Events = append(c.probes.Events, [4]any{"发消息", s * 1000, 1000, ""})
			}
		}, "停 Redis 时发消息的 P95 不小于 1 秒"},
		"别的慢": {func(c *outageCase) {
			for s := int64(12); s < 20; s++ {
				c.probes.Events = append(c.probes.Events, [4]any{"通讯录", s * 1000, 1100, ""})
			}
		}, "停 Redis 时“通讯录”比停之前慢了 1 秒以上"},
		"断线":      {func(c *outageCase) { c.chats[1].Down = []int64{15000, 16000} }, "停 Redis 时不该断线，有 1 个终端断了 2 次"},
		"没停的时候断线": {func(c *outageCase) { c.chats[0].Down, c.chats[1].Down = []int64{2000}, []int64{95000} }, "没停服务的时候有 2 个终端断线，共 2 次"},
		"终端少了":    {func(c *outageCase) { c.chats[1].Chat = false; c.chats[0].Pushed = 4 }, "只有 1 个终端留下记录，应当有 2 个"},
		"没确认": {func(c *outageCase) { c.chats[0].Acked = []string{oneID} },
			"到最后也没有确认的消息有 1 个，前几个：" + twoID + "（停 Redis 后 6.0 秒发出）"},
		"丢了":   {func(c *outageCase) { c.ids = []string{twoID} }, "确认过、数据库里却没有的消息有 1 个，前几个：" + oneID},
		"多了":   {func(c *outageCase) { c.ids = append(c.ids, "别的") }, "数据库里多出 1 条没有发过的消息"},
		"推送少了": {func(c *outageCase) { c.chats[1].Pushed = 3 }, "推送的次数对不上：应收到 4 次，实际 3 次"},
		"推送缺了一条": {func(c *outageCase) { c.chats[1].Pushed, c.chats[1].Holes = 3, [][3]int64{{12, 101, 22300}} },
			"没有收到的推送有 1 个，前几个：用户 7 的第 2 个终端，会话 12 序号 101，停 Redis 后 12.3 秒发现"},
		"推送重复": {func(c *outageCase) { c.chats[1].Twice = [][3]int64{{12, 101, 5000}} },
			"重复收到的推送有 1 个，前几个：用户 7 的第 2 个终端，会话 12 序号 101，停服务之前"},
	} {
		o := fineOutage(redisCut)
		c.change(o)
		if got, err := o.run(t); err == nil || !strings.Contains(got, "- **") || !strings.Contains(got, c.want) {
			t.Errorf("%s：没有报出 %q：%v\n%s", name, c.want, err, got)
		}
	}
}

// 停 Elasticsearch 时，会话内搜索退回 MySQL 也要看用时；启动的那几秒多允许几种错误，用时不算。
func TestOutageFallback(t *testing.T) {
	const search, all = "会话内搜索", "全局搜索"
	for name, c := range map[string]struct {
		change func(*outageCase)
		want   string // 应当报出的，空的是达标
	}{
		"启动时没查完": {func(c *outageCase) {
			c.replace(search, 45, 47, "HTTP 422")
			c.replace(all, 45, 47, "HTTP 422")
		}, ""},
		"启动时退回得慢": {func(c *outageCase) { c.slow(search, 42, 48, 3000, "降级，退回 MySQL") }, ""},
		"停着时没查完":  {func(c *outageCase) { c.replace(all, 20, 21, "HTTP 422") }, "“全局搜索”应当返回“HTTP 503”，还出现了“HTTP 422”"},
		"没有退回":    {func(c *outageCase) { c.replace(search, 11, 50, "") }, "“会话内搜索”应当返回“降级，退回 MySQL”，没有出现"},
		"只试了几次，慢了一次": {func(c *outageCase) {
			c.drop("登录", 14, 50)
			c.slow("登录", 12, 13, 8500, "")
		}, ""},
		"试了很多次，慢了两次": {func(c *outageCase) {
			c.slow("发消息", 12, 14, 1500, "")
			for range 3 {
				c.at("发消息", 14, 50, "")
			}
		}, ""},
		"退回得慢":  {func(c *outageCase) { c.slow(search, 12, 30, 8500, "降级，退回 MySQL") }, "停 Elasticsearch 时“会话内搜索”比停之前慢了 1 秒以上"},
		"报错报得慢": {func(c *outageCase) { c.slow(all, 12, 30, 8500, "HTTP 503") }, ""},
		"一直没起来，后面的不算": {func(c *outageCase) {
			c.cuts = strings.Replace(esCut, "50000", "0", 1)
			c.replace(all, 50, 95, "HTTP 503")
		}, "Elasticsearch 没有起来"},
	} {
		o := fineOutage(esCut)
		for _, f := range []string{"申请下载票据", "AI查结果", "就绪检查"} {
			o.replace(f, 1, 90, "")
		}
		o.replace(search, 11, 50, "降级，退回 MySQL")
		o.replace(all, 11, 50, "HTTP 503")
		c.change(o)
		got, err := o.run(t)
		if (err != nil) != (c.want != "") || !strings.Contains(got, c.want) || strings.Contains(got, "没停服务的时候") {
			t.Errorf("%s：%v\n%s", name, err, got)
		}
	}
}

// 停 MySQL 时什么都不能用是应当的，断线不是。重发只拿到第一次结果的消息，第一次推送过没有，看别的终端收到没有。
func TestOutageMySQL(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*outageCase)
		want   string // 没有不达标时报告里要有的
		bad    []string
	}{
		"没来得及推送": {func(c *outageCase) {
			c.chats[0].Again = [][3]int64{{12, 101, 2}}
			c.chats[1].Pushed, c.chats[1].Holes = 2, [][3]int64{{12, 101, 50000}}
		}, "另有 1 条已经写进数据库", nil},
		"没来得及推送，后面也没有新的": {func(c *outageCase) {
			c.chats[0].Again = [][3]int64{{12, 102, 2}}
			c.chats[1].Pushed, c.chats[1].Tops = 2, map[int64]int64{12: 101}
		}, "另有 1 条已经写进数据库", nil},
		"推送过，只是响应晚了": {func(c *outageCase) { c.chats[0].Again = [][3]int64{{12, 101, 2}} }, "应收到推送 4 次，实际 4 次", nil},
		"推送过，有一个终端漏了": {func(c *outageCase) {
			c.chats[0].Again = [][3]int64{{12, 101, 2}}
			c.chats[1].Pushed = 2
			c.chats = append(c.chats, terminal{Chat: true, User: 8, Nth: 1, Pushed: 1, Tops: map[int64]int64{12: 102}, Holes: [][3]int64{{12, 101, 50000}}})
		}, "", []string{"没有收到的推送有 1 个，前几个：用户 8 的第 1 个终端，会话 12 序号 101", "推送的次数对不上：应收到 4 次，实际 3 次"}},
		"记下的停掉时刻前半秒失败": {func(c *outageCase) {
			c.probes.Events = append(c.probes.Events, [4]any{"发消息", int64(9500), 20, "internal"})
			c.chats[0].Expected = 4
		}, "internal ×31，第 -0.5–30.0 秒", nil},
		"断线": {func(c *outageCase) { c.chats[1].Down, c.chats[0].Expected = []int64{15000}, 4 }, "",
			[]string{"停 MySQL 时不该断线，有 1 个终端断了 1 次"}},
		"就绪检查一直是好的": {func(c *outageCase) { c.replace("就绪检查", 0, 90, ""); c.chats[0].Expected = 4 }, "",
			[]string{"停 MySQL 时“就绪检查”应当返回“HTTP 503”，没有出现"}},
	} {
		o := fineOutage(mysqlCut)
		for _, f := range functions[:4] {
			o.replace(f, 11, 41, "internal")
		}
		o.chats[0].Expected = 2 // 另外 2 次是重发才拿到结果的那一条
		c.change(o)
		got, err := o.run(t)
		if (err != nil) != (c.bad != nil) || strings.Count(got, "- **") != len(c.bad) || !strings.Contains(got, c.want) {
			t.Errorf("%s：%v\n%s", name, err, got)
		}
		if c.bad == nil && strings.Contains(c.want, "应收到") && strings.Contains(got, "另有") {
			t.Errorf("%s：推送过的不该算成没推送：\n%s", name, got)
		}
		for _, want := range c.bad {
			if !strings.Contains(got, want) {
				t.Errorf("%s：没有报出 %q：\n%s", name, want, got)
			}
		}
	}
	if _, err := readCuts(filepath.Join(t.TempDir(), "没有")); err == nil {
		t.Error("没有停和恢复的时刻应当报错")
	}
	bad := filepath.Join(t.TempDir(), "cuts")
	for _, s := range []string{"", "Redis 全部 1 2 3 4\n", fmt.Sprintf("%sx\n", strings.TrimSpace(redisCut))} {
		if err := os.WriteFile(bad, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readCuts(bad); err == nil {
			t.Errorf("%q 应当报错", s)
		}
	}
}
