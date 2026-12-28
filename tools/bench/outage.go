package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 汇总 outage.js 的记录：逐个停掉依赖服务时，各种功能受不受影响、恢复后多久好，确认过的消息和推送丢没丢。
// 应当怎样见 README.md。

const (
	// recoverMax 是服务能用以后，各种功能最晚多久要恢复。需求没有写，是这里自己定的。
	recoverMax = 30 * time.Second
	sendMax    = time.Second // 停别的服务时，发消息的 P95
	slowMax    = time.Second // 停着时能用的功能，P95 比停之前最多慢这么多
	// early 是每一段从记下的停掉时刻往前多算的，毫秒。虚拟机的时钟偶尔往回调，正在处理的请求失败的时刻会比记下的还早。
	early = 1000
)

// functions 是要试的功能，少了哪一种都不算测过。
var functions = []string{"发消息", "新建连接", "对账、上报已读", "登录", "通讯录", "上传图片", "下载文件", "申请下载票据",
	"会话内搜索", "全局搜索", "AI写作", "AI查结果", "就绪检查"}

// cut 是停一个依赖服务：停掉、发出启动命令、服务自己能用、这一段结束的时刻，毫秒；up 是 0 表示一直没起来。
type cut struct {
	name string
	all  bool // 什么都可以不能用，停 MySQL 时
	// may 是停着时应当不能用的功能，和应有的错误：第一个必须出现过，其余的发出启动命令以后才可以有，不能是别的。没写的功能应当照常。
	may                    map[string][]string
	stopped, start, up, to int64
	from                   int64 // 这一段从什么时候算起，比 stopped 早一点；前一段到这里为止
}

// try 是把一种功能试一次。
type try struct {
	from, to int64
	why      string // 没成的原因
}

// terminal 是一个聊天终端的记录；试别的功能的只有 Events。
type terminal struct {
	Chat   bool     `json:"chat"`
	User   int      `json:"user"`
	Nth    int      `json:"nth"`    // 这个人的第几个终端
	Events [][4]any `json:"events"` // 功能、开始的时刻、用了几毫秒、没成的原因
	Sent   []string `json:"sent"`   // 消息 ID
	Acked  []string `json:"acked"`
	// Expected 是应收到推送的次数，不含 Again；Pushed 是收到的。
	Expected, Pushed int
	Again            [][3]int64      `json:"again"` // 重发只拿到第一次的结果：会话、序号、应收到推送的连接数
	Tops             map[int64]int64 `json:"tops"`  // 各会话收到的最大序号
	Holes            [][3]int64      `json:"holes"` // 序号跳过去了、后来也没补上的：会话、序号、发现的时刻
	Twice            [][3]int64      `json:"twice"` // 收到两次的：会话、序号、时刻
	Late             int             `json:"late"`  // 比后面的晚到的
	Down             []int64         `json:"down"`  // 断线的时刻
}

func (t *terminal) String() string {
	return fmt.Sprintf("用户 %d 的第 %d 个终端", t.User, t.Nth)
}

// got 看一条消息这个终端收到了没有；自己发的也算。
func (t *terminal) got(conv, seq int64) bool {
	return t.Tops[conv] >= seq && !slices.ContainsFunc(t.Holes, func(h [3]int64) bool { return h[0] == conv && h[1] == seq })
}

type outageReport struct {
	cuts  []cut
	chats []terminal
	tries map[string][]try
	to    io.Writer
	bad   []string
}

func (r *outageReport) print(format string, args ...any) { _, _ = fmt.Fprintf(r.to, format, args...) }

func (r *outageReport) fail(format string, args ...any) {
	r.bad = append(r.bad, fmt.Sprintf(format, args...))
}

// reportOutage 对着停和恢复的时刻汇总 k6 的输出。idsFile 是这段时间存进数据库的消息 ID，每行一个；terminals 是应有多少个聊天终端。
func reportOutage(k6Log, cutsFile, idsFile string, terminals int, to io.Writer) error {
	r := &outageReport{tries: map[string][]try{}, to: to}
	var err error
	if r.cuts, err = readCuts(cutsFile); err != nil {
		return err
	}
	ids, err := os.ReadFile(idsFile)
	if err != nil {
		return err
	}
	if err := r.read(k6Log); err != nil {
		return err
	}
	if len(r.chats) != terminals {
		r.fail("只有 %d 个终端留下记录，应当有 %d 个", len(r.chats), terminals)
	}
	for _, c := range r.cuts {
		r.cut(c)
	}
	r.quietFailures()
	if lines, times := r.down(r.quiet); times > 0 {
		r.fail("没停服务的时候有 %d 个终端断线，共 %d 次", lines, times)
	}
	r.messages(strings.Fields(string(ids)))
	for _, b := range r.bad {
		r.print("- **%s**\n", b)
	}
	if len(r.bad) > 0 {
		return errors.New("和要求对不上")
	}
	return nil
}

func (r *outageReport) read(k6Log string) error {
	log, err := os.ReadFile(k6Log)
	if err != nil {
		return err
	}
	for s := range strings.Lines(string(log)) {
		if !strings.HasPrefix(s, "{") || !strings.Contains(s, `"events"`) {
			continue
		}
		var one terminal
		if err := json.Unmarshal([]byte(s), &one); err != nil {
			return fmt.Errorf("k6 的输出读不出来：%w", err)
		}
		if one.Chat {
			r.chats = append(r.chats, one)
		}
		for _, e := range one.Events {
			name, at, ms, why := e[0].(string), int64(e[1].(float64)), int64(e[2].(float64)), e[3].(string)
			r.tries[name] = append(r.tries[name], try{at, at + ms, why})
		}
	}
	if len(r.tries) == 0 {
		return errors.New("k6 没有留下记录")
	}
	return nil
}

// quiet 看一个时刻是不是在停服务的各段以外：第一次停之前，最后一段之后。
func (r *outageReport) quiet(at int64) bool {
	return !slices.ContainsFunc(r.cuts, func(c cut) bool { return at >= c.from && at < c.to })
}

// quietFailures 报没停服务的时候没成的，按做完的时刻算。最后停的那个一直没起来时，它后面的不算。
func (r *outageReport) quietFailures() {
	last := r.cuts[len(r.cuts)-1]
	for _, name := range functions {
		during := reasons{since: r.cuts[0].stopped}
		for _, t := range r.tries[name] {
			if t.why != "" && r.quiet(t.to) && (last.up > 0 || t.to < last.to) {
				during.add(t)
			}
		}
		if during.n > 0 {
			first := during.list[0]
			r.fail("没停服务的时候“%s”失败过 %d 次，如%s的“%s”", name, during.n, r.when(during.since+first.first), first.why)
		}
	}
}

// down 数断线：几个终端，共几次。
func (r *outageReport) down(when func(at int64) bool) (lines, times int) {
	for _, t := range r.chats {
		n := 0
		for _, at := range t.Down {
			if when(at) {
				n++
			}
		}
		lines, times = lines+min(n, 1), times+n
	}
	return lines, times
}

func (r *outageReport) cut(c cut) {
	r.print("\n**停 %s**：停了 %.0f 秒，", c.name, float64(c.start-c.stopped)/1000)
	if c.up == 0 {
		r.print("发出启动命令后**一直没有起来**。")
		r.fail("%s 没有起来，后面的没有再停", c.name)
		c.up = c.to
	} else {
		r.print("发出启动命令后 %.1f 秒服务自己能用。", float64(c.up-c.start)/1000)
		if left := time.Duration(c.to-c.up) * time.Millisecond; left < recoverMax {
			r.fail("%s 能用以后只看了 %.0f 秒，没有测到恢复", c.name, left.Seconds())
		}
	}
	lines, times := r.down(func(at int64) bool { return at >= c.from && at < c.to })
	r.print("这段时间有 %d 个终端断线，共 %d 次。\n\n", lines, times)
	if times > 0 {
		r.fail("停 %s 时不该断线，有 %d 个终端断了 %d 次", c.name, lines, times)
	}
	r.print("| 功能 | 停着时试了几次 | 没成（含降级） | P95（停之前） | 停着时没成的原因 | 恢复后没成的 | 服务能用后多久全好 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, name := range functions {
		r.function(c, name)
	}
}

// function 汇总一种功能在这一段里的情况。停着时算到服务自己能用为止，含停掉那一刻正在做的；
// 停下一个服务时还没做完的算下一段：AI 写作要好几秒，做到一半 Redis 停了，不能算成 MySQL 没恢复。
func (r *outageReport) function(c cut, name string) {
	want, may := c.may[name]
	fallback := may && strings.HasPrefix(want[0], "降级") // 退回别的办法，结果照样给出：和能用的功能一样看用时
	broken := (may || c.all) && !fallback               // 应当报错：列出没成的用时，不判断
	wrong := ""
	var before, took []time.Duration // took 是停着时的用时
	during, after := reasons{since: c.stopped}, reasons{since: c.up}
	var last try
	n, back := 0, time.Duration(0)
	for _, t := range r.tries[name] {
		used := time.Duration(t.to-t.from) * time.Millisecond
		if t.to < r.cuts[0].from && t.why == "" {
			before = append(before, used)
		}
		if t.to < c.from || t.to >= c.to || t.to < c.stopped && t.why == "" { // 记下的停掉时刻以前成了的，不能算停着时试过
			continue
		}
		if t.from >= last.from {
			last = t
		}
		if t.from < c.up {
			n++
			counts := (t.why == "") != broken
			if fallback { // 启动中的不算：按文档要等满 3 秒才退回
				counts = t.to < c.start && (t.why == "" || t.why == want[0])
			}
			if counts {
				took = append(took, used)
			}
			if may && t.why != "" && t.why != want[0] && (t.to < c.start || !slices.Contains(want, t.why)) {
				wrong = t.why
			}
		}
		if t.why == "" {
			continue
		}
		back = max(back, time.Duration(t.to-c.up)*time.Millisecond)
		if t.from < c.up {
			during.add(t)
		} else {
			after.add(t)
		}
	}
	failed, good := during.n+after.n, "不受影响"
	if failed > 0 {
		good = fmt.Sprintf("%.1f 秒", back.Seconds())
	}
	if n == 0 {
		good = "**没有测到**"
	}
	what := ""
	if broken && len(took) > 0 {
		what = "没成的 "
	}
	r.print("| %s | %d | %d | %s%s（%s） | %s | %s | %s |\n", name, n, during.n, what, p95(took), p95(before), &during, &after, good)

	switch {
	case n == 0:
		r.fail("停 %s 时“%s”一次也没有试到", c.name, name)
	case back > recoverMax:
		r.fail("%s 恢复后，“%s”没有在 %.0f 秒内好", c.name, name, recoverMax.Seconds())
	case last.why != "":
		r.fail("停 %s 这一段的最后一次“%s”还是没成", c.name, name)
	}
	if may && n > 0 && !during.has(want[0]) {
		r.fail("停 %s 时“%s”应当返回“%s”，没有出现", c.name, name, want[0])
	}
	if wrong != "" && !c.all {
		r.fail("停 %s 时“%s”应当返回“%s”，还出现了“%s”", c.name, name, want[0], wrong)
	}
	if broken {
		return
	}
	if failed > 0 && !may {
		r.fail("停 %s 影响了“%s”，按文档应当照常", c.name, name)
	}
	if name == "发消息" && quantile(took, 0.95) >= sendMax {
		r.fail("停 %s 时发消息的 P95 不小于 %.0f 秒", c.name, sendMax.Seconds())
	}
	// 二十次以内的 P95 就是最慢的一次，偶然慢一次不算
	limit, slow := quantile(before, 0.95)+slowMax, 0
	for _, d := range took {
		if d > limit {
			slow++
		}
	}
	if slow >= 2 && quantile(took, 0.95) > limit {
		r.fail("停 %s 时“%s”比停之前慢了 %.0f 秒以上", c.name, name, slowMax.Seconds())
	}
}

func p95(d []time.Duration) string {
	if len(d) == 0 {
		return "—"
	}
	return fmt.Sprintf("%.2f 秒", quantile(d, 0.95).Seconds())
}

// reasons 按原因数没成的，记下每种第一次和最后一次是 since 之后多少毫秒。
type reasons struct {
	since int64
	n     int
	list  []reason
}

type reason struct {
	why         string
	n           int
	first, last int64
}

func (r *reasons) add(t try) {
	r.n++
	at := t.to - r.since
	i := slices.IndexFunc(r.list, func(x reason) bool { return x.why == t.why })
	if i < 0 {
		r.list = append(r.list, reason{t.why, 1, at, at})
		return
	}
	x := &r.list[i]
	x.n, x.first, x.last = x.n+1, min(x.first, at), max(x.last, at)
}

func (r *reasons) has(why string) bool {
	return slices.ContainsFunc(r.list, func(x reason) bool { return x.why == why })
}

func (r *reasons) String() string {
	var out []string
	for _, x := range r.list {
		out = append(out, fmt.Sprintf("%s ×%d，第 %.1f–%.1f 秒", x.why, x.n, float64(x.first)/1000, float64(x.last)/1000))
	}
	return strings.Join(out, "；")
}

// messages 核对消息：发出的都确认了，确认的都在数据库里，推送一次不少、不重复。
func (r *outageReport) messages(stored []string) {
	in := map[string]bool{}
	for _, id := range stored {
		in[id] = true
	}
	never := map[[2]int64]bool{} // 第一次写进了数据库、没来得及推送的，重发时服务端也不再推送
	var unsure, lost, holes, twice []string
	sent, acked, expected, pushed, late := 0, 0, 0, 0, 0
	for _, t := range r.chats {
		sent, acked, expected, pushed, late = sent+len(t.Sent), acked+len(t.Acked), expected+t.Expected, pushed+t.Pushed, late+t.Late
		for _, id := range t.Sent {
			if !slices.Contains(t.Acked, id) {
				unsure = append(unsure, r.where(id))
			}
		}
		for _, id := range t.Acked {
			if !in[id] {
				lost = append(lost, r.where(id))
			}
		}
		for _, a := range t.Again {
			conv, seq := a[0], a[1]
			// 别的终端有一个收到，就是推送过，只是响应晚了：照样一次不能少
			if slices.ContainsFunc(r.chats, func(o terminal) bool { return (o.User != t.User || o.Nth != t.Nth) && o.got(conv, seq) }) {
				expected += int(a[2])
			} else {
				never[[2]int64{conv, seq}] = true
			}
		}
	}
	for _, t := range r.chats {
		for _, h := range t.Holes {
			if !never[[2]int64{h[0], h[1]}] {
				holes = append(holes, fmt.Sprintf("%s，会话 %d 序号 %d，%s发现", &t, h[0], h[1], r.when(h[2])))
			}
		}
		for _, h := range t.Twice {
			twice = append(twice, fmt.Sprintf("%s，会话 %d 序号 %d，%s", &t, h[0], h[1], r.when(h[2])))
		}
	}
	r.print("\n- 发出 %d 条消息，最后都确认的 %d 条；数据库里 %d 条\n", sent, acked, len(stored))
	r.print("- 按成员应收到推送 %d 次，实际 %d 次；比后面的晚到的 %d 次（客户端会等前面的，不算错）\n", expected, pushed, late)
	if len(never) > 0 {
		r.print("- 另有 %d 条已经写进数据库、但没来得及推送和响应，重发只拿到第一次的结果，服务端也不再推送：不计入应收到的，客户端收到下一条或重新对账时补上\n", len(never))
	}
	r.examples("到最后也没有确认的消息", unsure)
	r.examples("确认过、数据库里却没有的消息", lost)
	r.examples("没有收到的推送", holes)
	r.examples("重复收到的推送", twice)
	if len(stored) > acked+len(unsure) {
		r.fail("数据库里多出 %d 条没有发过的消息", len(stored)-acked-len(unsure))
	}
	if pushed != expected {
		r.fail("推送的次数对不上：应收到 %d 次，实际 %d 次", expected, pushed)
	}
}

func (r *outageReport) examples(what string, list []string) {
	if len(list) > 0 {
		r.fail("%s有 %d 个，前几个：%s", what, len(list), strings.Join(list[:min(len(list), 5)], "；"))
	}
}

// where 写消息 ID 和它是什么时候发出的：UUIDv7 的前 48 位是毫秒数。
func (r *outageReport) where(id string) string {
	hex := strings.ReplaceAll(id, "-", "")
	ms, _ := strconv.ParseInt(hex[:min(12, len(hex))], 16, 64)
	return fmt.Sprintf("%s（%s发出）", id, r.when(ms))
}

func (r *outageReport) when(at int64) string {
	for _, c := range slices.Backward(r.cuts) {
		if at >= c.from {
			return fmt.Sprintf("停 %s 后 %.1f 秒", c.name, float64(at-c.stopped)/1000)
		}
	}
	return "停服务之前"
}

// readCuts 读 outage.sh 记下的时刻，每行用制表符分开：名称、应当不能用的“功能=错误|启动中还可以有的错误”（用 / 分开，“全部”是什么都可以不能用）、
// 停掉、启动、能用、结束。
func readCuts(path string) ([]cut, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []cut
	for line := range strings.Lines(string(data)) {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) != 6 {
			return nil, fmt.Errorf("停服务的记录 %q 不对", line)
		}
		c := cut{name: f[0], may: map[string][]string{}}
		for _, s := range strings.Split(f[1], "/") {
			if name, why, ok := strings.Cut(s, "="); ok {
				c.may[name] = strings.Split(why, "|")
			} else {
				c.all = c.all || s == "全部"
			}
		}
		for i, to := range []*int64{&c.stopped, &c.start, &c.up, &c.to} {
			if *to, err = strconv.ParseInt(f[i+2], 10, 64); err != nil {
				return nil, fmt.Errorf("停服务的记录 %q：%w", line, err)
			}
		}
		c.from = c.stopped - early
		if n := len(out); n > 0 {
			out[n-1].to = min(out[n-1].to, c.from)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("没有停过服务")
	}
	return out, nil
}
