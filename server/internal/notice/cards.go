package notice

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"im/server/internal/db"
	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// “公告助手”的卡片（notices.md「送达方式」）：发布、提醒、撤回的事务里投递任务，im-worker 逐个写进接收人与“公告助手”的会话。

const (
	cardQueue = "notice.cards"
	cardBatch = 200 // 一个任务发给多少人
)

// cardJob 发一批卡片。消息 ID 由发布或提醒的时间 At、随机串 Key、公告和接收人算出，重试不会重复发；没有 Key 时接收人能算出
// 别人的卡片的 ID，抢先用掉它。
type cardJob struct {
	Notice int64     `json:"notice"`
	Remind bool      `json:"remind,omitempty"`
	At     time.Time `json:"at"`
	Key    string    `json:"key"`
	URL    string    `json:"url"`
	Users  []int64   `json:"users"`
}

type recallJob struct {
	Notice int64 `json:"notice"`
}

func jobSummary(p []byte) string {
	var job recallJob
	_ = json.Unmarshal(p, &job)
	return fmt.Sprintf("公告 %d", job.Notice)
}

// KindCards 是发卡片的任务，KindRecallCards 是撤回一条公告的全部卡片。
var (
	KindCards       = task.Kind{Name: "notice.send_cards", Queue: cardQueue, Summary: jobSummary}
	KindRecallCards = task.Kind{Name: "notice.recall_cards", Queue: cardQueue, Summary: jobSummary}
)

// enqueueCards 在发布或提醒的事务里安排给 users 发卡片；base 是服务器地址，如 https://im.example.local。
func enqueueCards(ctx context.Context, q *db.Queries, base string, id int64, users []int64, remind bool, at time.Time) error {
	key := rand.Text()
	for part := range slices.Chunk(users, cardBatch) {
		job := cardJob{Notice: id, Remind: remind, At: at, Key: key, URL: fmt.Sprintf("%s/notices/%d", base, id), Users: part}
		if _, err := task.EnqueueTo(ctx, q, KindCards, job, at); err != nil {
			return err
		}
	}
	return nil
}

// Cards 在 im-worker 里以“公告助手”的身份发和撤回卡片。
type Cards struct {
	q   *db.Queries
	org Org
	app *im.AppSender
}

// NewCards 返回 Cards。
func NewCards(conn *sql.DB, org Org, app *im.AppSender) *Cards {
	return &Cards{q: db.New(conn), org: org, app: app}
}

// RegisterTasks 登记任务，由 im-worker 执行。
func (c *Cards) RegisterTasks(reg *task.Registry) {
	reg.AddQueue(task.QueueConfig{Name: cardQueue, Label: "公告通知", Concurrency: 2})
	reg.Handle(KindCards, func(ctx context.Context, t *task.Task) error {
		var job cardJob
		if err := t.Decode(&job); err != nil {
			return err
		}
		return c.send(ctx, job)
	})
	reg.Handle(KindRecallCards, func(ctx context.Context, t *task.Task) error {
		var job recallJob
		if err := t.Decode(&job); err != nil {
			return err
		}
		return c.recall(ctx, job.Notice)
	})
}

var errStop = errors.New("notice: 公告已撤回")

// send 逐个发卡片，每人一个事务；公告中途撤回时停下，已经发的由 recall 撤回。
func (c *Cards) send(ctx context.Context, job cardJob) error {
	n, err := c.q.GetNotice(ctx, job.Notice)
	if err != nil {
		return err
	}
	snap, err := c.org.Snapshot(ctx)
	if err != nil {
		return err
	}
	msg, err := im.AppMessage{AppID: protocol.AppIDNoticeAssistant, With: func(ctx context.Context, q *db.Queries, m im.Message) error {
		if n, err := q.ShareNotice(ctx, job.Notice); err != nil { // 加共享锁：撤回要等这条写完，所以撤回时一定看得到它
			return err
		} else if n.RecalledAt.Valid {
			return errStop
		}
		return q.AddNoticeCard(ctx, db.AddNoticeCardParams{AnnID: job.Notice, MessageID: m.ID[:]})
	}}.Card(card(n, deptRef(snap, n.PublishDeptID).Name, userRef(snap, n.PublisherID).DisplayName, job))
	if err != nil {
		return err
	}
	for _, u := range job.Users {
		msg.UserID, msg.ID = u, im.KeyedMsgID(job.At, fmt.Sprintf("notice/%s/%d/%t/%d", job.Key, job.Notice, job.Remind, u))
		if _, err := c.app.Send(ctx, msg); errors.Is(err, errStop) {
			return nil
		} else if err != nil {
			return err
		}
	}
	return nil
}

func card(n db.Announcement, dept, publisher string, job cardJob) protocol.CardContent {
	status := &protocol.CardStatus{Text: "公告", Tone: "info"}
	switch {
	case job.Remind:
		status = &protocol.CardStatus{Text: "提醒", Tone: "warn"}
	case n.Important:
		status = &protocol.CardStatus{Text: "重要公告", Tone: "warn"}
	}
	return protocol.CardContent{Title: n.Title, Status: status, Fields: []protocol.CardField{{Label: "发布部门", Value: dept},
		{Label: "发布人", Value: publisher}, {Label: "摘要", Value: n.Summary}}, Buttons: []protocol.CardButton{{Text: "查看全文", URL: job.URL}}}
}

// recall 撤回这条公告的全部卡片。重试时已经撤回的会跳过；过了保留期被清理的没有消息可撤。
func (c *Cards) recall(ctx context.Context, id int64) error {
	ids, err := c.q.NoticeCards(ctx, id)
	if err != nil {
		return err
	}
	for _, raw := range ids {
		if err := c.app.Recall(ctx, protocol.AppIDNoticeAssistant, im.MsgID(raw)); err != nil && !errors.Is(err, im.ErrNotFound) {
			return err
		}
	}
	return c.q.DeleteNoticeCards(ctx, id)
}
