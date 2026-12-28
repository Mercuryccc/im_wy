package main

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

// 造的数据：500 人、800 个会话、三年的消息和文件，全部虚构。
//
// 第 i 条消息、第 i 份文件只由总条数和 i 决定，和先后、并发无关，所以断了可以从断点接着造，
// 查询时也能重新算出某一条的内容，用来检查该搜到的有没有搜到。
const (
	numUsers = 500
	numConvs = 800
	// 会话编号：1 是全员群，2–31 部门群，32–300 项目群，301–800 单聊。
	firstDept    = 2
	firstProject = 32
	firstDirect  = 301
)

// 消息的时间均匀分布在三年里，正好 36 个月索引。
var (
	timeStart = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	timeEnd   = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
)

// 随机数的用途，和编号一起作种子，互不影响。
const (
	saltWorld = iota + 1
	saltMessage
	saltFile
	saltQuery
	saltDocx
)

func rng(salt, i uint64) *rand.Rand { return rand.New(rand.NewPCG(salt, i)) }

// Member 是一个会话成员。Joined 是入群时的序号，只能看到它之后的消息；建会话时就在的为 0。
type Member struct {
	User   int
	Joined int64
}

// World 是人员和会话；同样的消息总数得到同样的结果。
type World struct {
	Total   int64    // 消息总数
	Names   []string // 下标是用户编号，从 1 起
	Members [][]Member
	convsOf [][]membership // 每个人所在的会话
}

type membership struct {
	conv   int
	joined int64
}

// NewWorld 造出 total 条消息对应的人员和会话。
func NewWorld(total int64) *World {
	r := rng(saltWorld, 0)
	w := &World{Total: total, Names: make([]string, numUsers+1), Members: make([][]Member, numConvs+1), convsOf: make([][]membership, numUsers+1)}
	for u := 1; u <= numUsers; u++ {
		w.Names[u] = randomName(r)
	}
	everyone := make([]int, numUsers)
	for i := range everyone {
		everyone[i] = i + 1
	}
	for c := 1; c <= numConvs; c++ {
		var users []int
		switch {
		case c < firstDept:
			users = everyone
		case c < firstProject:
			for u := c - firstDept + 1; u <= numUsers; u += firstProject - firstDept {
				users = append(users, u)
			}
		case c < firstDirect:
			users = r.Perm(numUsers)[:3+r.IntN(58)]
			for i := range users {
				users[i]++
			}
		default:
			users = r.Perm(numUsers)[:2]
			users[0]++
			users[1]++
		}
		slices.Sort(users)
		for _, u := range users {
			var joined int64
			if c < firstDirect && r.IntN(100) < 15 { // 群里 15% 的人是中途进来的
				joined = r.Int64N(max(total, 1))
			}
			w.Members[c] = append(w.Members[c], Member{User: u, Joined: joined})
			w.convsOf[u] = append(w.convsOf[u], membership{conv: c, joined: joined})
		}
	}
	return w
}

// pickConv 选一个会话：全员群 3%、部门群 20%、项目群 47%、单聊 30%，同类里越靠前的越活跃。
func pickConv(r *rand.Rand) int {
	skew := func(first, end int) int {
		f := r.Float64()
		return first + int(f*f*float64(end-first))
	}
	switch p := r.IntN(100); {
	case p < 3:
		return 1
	case p < 23:
		return skew(firstDept, firstProject)
	case p < 70:
		return skew(firstProject, firstDirect)
	default:
		return skew(firstDirect, numConvs+1)
	}
}

// Doc 是一条要写进索引的消息或文件。Seq 用全局编号加 1：同一会话里递增但不连续，对“序号大于入群时的序号”这个条件没有影响。
type Doc struct {
	ID        string `json:"id"`
	ConvID    int    `json:"conv_id"`
	Seq       int64  `json:"seq"`
	SenderID  int    `json:"sender_id"`
	CreatedAt int64  `json:"created_at"` // 毫秒
	Recalled  bool   `json:"recalled"`
	Name      string `json:"name,omitempty"` // 只有文件有
	Text      string `json:"text"`
}

func (w *World) doc(r *rand.Rand, seq int64, at time.Time) Doc {
	conv := pickConv(r)
	m := w.Members[conv]
	d := Doc{ConvID: conv, Seq: seq, SenderID: m[r.IntN(len(m))].User, CreatedAt: at.UnixMilli(), Recalled: r.IntN(100) == 0}
	// UUIDv7：前 48 位是毫秒时间，其余随机
	d.ID = fmt.Sprintf("%08x-%04x-7%03x-%04x-%012x", d.CreatedAt>>16, d.CreatedAt&0xffff, r.IntN(1<<12), 0x8000|r.IntN(1<<14), r.Int64N(1<<48))
	return d
}

// at 是第 i 条（共 n 条）的时间。
func at(i, n int64) time.Time {
	span := timeEnd.Sub(timeStart)
	return timeStart.Add(time.Duration(float64(span) * float64(i) / float64(n))).Truncate(time.Millisecond)
}

// Message 是第 i 条消息（从 0 起）。大多数是几个词的短句，少数是长文。
func (w *World) Message(i int64) Doc {
	r := rng(saltMessage, uint64(i))
	d := w.doc(r, i+1, at(i, w.Total))
	n := 3 + r.IntN(10)
	switch p := r.IntN(100); {
	case p < 5:
		n = 60 + r.IntN(140)
	case p < 30:
		n = 12 + r.IntN(18)
	}
	var b strings.Builder
	w.words(r, &b, func(words, _ int) bool { return words < n })
	d.Text = b.String()
	return d
}

// File 是第 i 份文件（共 n 份）：正文 500 到 20000 字，短的多、长的少。
func (w *World) File(i, n int64) Doc {
	r := rng(saltFile, uint64(i))
	t := at(i, n)
	d := w.doc(r, 1+int64(float64(w.Total)*float64(i)/float64(n)), t)
	d.Name = pick(r, workWords) + pick(r, workWords) + pick(r, fileKinds)
	limit := int(500 * pow(40, r.Float64()))
	var b strings.Builder
	w.words(r, &b, func(_, chars int) bool { return chars < limit })
	d.Text = b.String()
	return d
}
