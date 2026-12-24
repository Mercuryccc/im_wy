package task

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

type mapKV map[string]string

func (m mapKV) Get(_ context.Context, key string) (string, bool, error) {
	if m == nil {
		return "", false, errors.New("Redis 停着")
	}
	v, ok := m[key]
	return v, ok, nil
}

func (m mapKV) Set(_ context.Context, key, v string, _ time.Duration) error { m[key] = v; return nil }

// 等待时间：队列空过之后才来的从那时算起，取走过更新的按取走的算；正在处理的、没投递的算在“没做完”里。
func TestAges(t *testing.T) {
	t0 := time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)
	kv := mapKV{}
	m := &Meter{KV: kv}
	var p progress
	const name = "im.a"
	look := func(what string, at time.Duration, ready int64, outbox map[string]time.Time, wait, unfinished time.Duration, unacked int64) {
		t.Helper()
		got, err := m.ages(context.Background(), []protocol.MonitorQueue{{Name: name, Ready: ready}}, outbox, t0.Add(at))
		if err != nil || got[0].OldestSeconds != int64(wait/time.Second) || got[0].Unfinished != unfinished || got[0].Unacked != unacked {
			t.Errorf("%s = %+v %v，应为等待 %v、没做完 %v、手上 %d 个", what, got, err, wait, unfinished, unacked)
		}
	}
	report := func(at time.Duration) {
		for q, r := range p.reports(t0.Add(at)) {
			raw, _ := json.Marshal(r)
			kv[ageProgress+q] = string(raw)
		}
	}
	task := func(at time.Duration) amqp.Delivery { return amqp.Delivery{Timestamp: t0.Add(at)} }
	retried := func(at time.Duration) amqp.Delivery {
		return amqp.Delivery{Timestamp: t0.Add(at), Headers: amqp.Table{headerAttempts: int32(2)}}
	}

	look("第一次看就有在等的", 0, 3, nil, 0, 0, 0)
	look("一直没人取", 11*time.Minute, 5, nil, 11*time.Minute, 11*time.Minute, 0)
	look("空了", 12*time.Minute, 0, nil, 0, 0, 0)
	look("空过之后又来的", 13*time.Minute, 1, nil, time.Minute, time.Minute, 0)

	done := p.begin(name, task(12*time.Minute+30*time.Second), task(12*time.Minute+40*time.Second), retried(0))
	report(14 * time.Minute)
	look("取走一批后还有在等的", 14*time.Minute, 1, nil, 80*time.Second, 90*time.Second, 3)
	look("手上的做了很久，后面没有新的", 14*time.Minute+20*time.Second, 0, nil, 0, 110*time.Second, 3)
	look("im-worker 停了", 20*time.Minute, 0, nil, 0, 0, 0)
	done()
	report(21 * time.Minute)
	look("做完了", 21*time.Minute, 0, map[string]time.Time{"im.b": t0}, 0, 0, 0)
	look("还没投递的", 22*time.Minute, 0, map[string]time.Time{name: t0.Add(20 * time.Minute)}, 0, 2*time.Minute, 0)

	m.KV = mapKV(nil)
	if got, err := m.ages(context.Background(), []protocol.MonitorQueue{{Name: name, Ready: 7}}, nil, t0); err == nil || len(got) != 1 || got[0].Ready != 7 {
		t.Errorf("Redis 停着 = %+v %v", got, err)
	}
}

// 各队列最早一条还没投递的任务。
func TestOldestOutboxByQueue(t *testing.T) {
	conn := mysqltest.New(t)
	t0 := time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)
	for i, q := range []string{"b", "a", "a"} {
		id := NewID()
		if _, err := conn.Exec("INSERT INTO outbox (task_id, queue, kind, payload, created_at) VALUES (?, ?, 'x', '{}', ?)", id[:], q, t0.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.New(conn).OldestOutboxByQueue(context.Background())
	got := map[string]time.Time{}
	for _, r := range rows {
		got[r.Queue] = r.CreatedAt
	}
	if err != nil || len(got) != 2 || !got["a"].Equal(t0.Add(time.Second)) || !got["b"].Equal(t0) {
		t.Errorf("= %v %v", got, err)
	}
}
