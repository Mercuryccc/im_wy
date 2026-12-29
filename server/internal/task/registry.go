package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Handler 处理一个任务。返回错误时按 Topology.Delays 分级延迟重试，四次后仍失败进死信；
// 用 Permanent 包装的错误不再重试，直接进死信。
//
// 要改 MySQL 的，用 t.Tx 取事务改；框架在同一事务里记下“任务已完成”再提交，所以同一任务重复投递也只生效一次。
// 不改 MySQL 的副作用（写搜索索引、生成文件）要自己做到重复执行无害。耗时的外部调用放在 t.Tx 之前，少占数据库连接。
// Handler 不要自己提交或回滚 t.Tx 返回的事务。
type Handler func(ctx context.Context, t *Task) error

// Task 是交给 Handler 的一个任务。
type Task struct {
	ID       ID
	Kind     string
	Payload  json.RawMessage
	Attempts int       // 之前失败过几次，第一次处理为 0
	Since    time.Time // 最早什么时候排的，见 Since

	db *sql.DB
	tx *sql.Tx
}

// Tx 返回本任务的事务，第一次调用时开始。
func (t *Task) Tx(ctx context.Context) (*sql.Tx, error) {
	if t.tx == nil {
		tx, err := t.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		t.tx = tx
	}
	return t.tx, nil
}

// Decode 把任务内容解析到 v。
func (t *Task) Decode(v any) error {
	if err := json.Unmarshal(t.Payload, v); err != nil {
		return Permanent(fmt.Errorf("任务 %s 的内容格式不对：%w", t.Kind, err))
	}
	return nil
}

type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// GivesUp 表示这次以 err 失败后不再自动重试，要进死信了。
func (t *Task) GivesUp(err error) bool {
	return isPermanent(err) || t.Attempts >= len(DefaultTopology().Delays)
}

// Permanent 标记重试也不会成功的错误（例如任务内容不合法），任务直接进死信。
func Permanent(err error) error { return permanentError{err} }

func isPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// QueueConfig 是一个队列的消费设置。
type QueueConfig struct {
	// Name 是队列短名，如 search.index。
	Name string
	// Label 是中文名，运行概览里显示，如“搜索索引”。
	Label string
	// Concurrency 是本进程同时处理的任务数上限，默认 1。
	Concurrency int
	// Timeout 是单个任务（成批处理时是一批）最长的处理时间，超过算失败；默认 10 分钟。
	Timeout time.Duration
	// Batch、BatchWait 只用于 HandleBatch：一批最多几个任务（默认 200），第一个任务最多等多久（默认 1 秒）。
	Batch     int
	BatchWait time.Duration

	batch BatchHandler // 成批处理的函数；为空时逐个处理
}

// 默认值。
const (
	DefaultConcurrency = 1
	DefaultTimeout     = 10 * time.Minute
)

type registration struct {
	kind    Kind
	handler Handler
}

// Registry 登记队列和各任务类型的处理函数。im-worker 用它消费，im-server 用它统计队列（运行概览）。
// 只在启动时登记，之后只读。
type Registry struct {
	queues   []QueueConfig
	index    map[string]int
	kinds    map[string]registration
	jobs     map[string]Job // 定时任务，见 job.go
	jobOrder []string
}

// NewRegistry 返回空的登记表。
func NewRegistry() *Registry {
	return &Registry{index: map[string]int{}, kinds: map[string]registration{}}
}

// AddQueue 登记一个队列；重复登记以后一次为准。
func (r *Registry) AddQueue(q QueueConfig) {
	if q.Concurrency <= 0 {
		q.Concurrency = DefaultConcurrency
	}
	if q.Timeout <= 0 {
		q.Timeout = DefaultTimeout
	}
	if i, ok := r.index[q.Name]; ok {
		r.queues[i] = q
		return
	}
	r.index[q.Name] = len(r.queues)
	r.queues = append(r.queues, q)
}

// Handle 登记一种任务的处理函数；它的队列没登记过时按默认设置登记。
func (r *Registry) Handle(k Kind, h Handler) {
	if h == nil {
		panic(fmt.Sprintf("task: 任务类型没有处理函数：%+v", k))
	}
	if i, ok := r.index[k.Queue]; !ok {
		r.AddQueue(QueueConfig{Name: k.Queue, Label: k.Queue})
	} else if r.queues[i].batch != nil {
		panic("task: 成批处理的队列不能登记单个任务：" + k.Queue)
	}
	r.register(k, h)
}

func (r *Registry) register(k Kind, h Handler) {
	if k.Name == "" || k.Queue == "" {
		panic(fmt.Sprintf("task: 任务类型不完整：%+v", k))
	}
	if _, ok := r.kinds[k.Name]; ok {
		panic("task: 任务类型重复登记：" + k.Name)
	}
	r.kinds[k.Name] = registration{kind: k, handler: h}
}

// Queues 返回登记的队列。
func (r *Registry) Queues() []QueueConfig { return append([]QueueConfig(nil), r.queues...) }

func (r *Registry) handler(kind string) Handler { return r.kinds[kind].handler }

// summary 是死信记录里的任务对象说明；没登记 Summary 的为空。
func (r *Registry) summary(kind string, payload []byte) string {
	k, ok := r.kinds[kind]
	if !ok || k.kind.Summary == nil {
		return ""
	}
	return truncate(k.kind.Summary(payload), 200)
}

// truncate 把 s 截到最多 n 个字符。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
