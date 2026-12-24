package monitor

import (
	"context"
	"fmt"
	"time"

	"im/server/internal/db"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// Sender 以应用身份发消息，由 im.AppSender 实现。
type Sender interface {
	Send(ctx context.Context, m im.AppMessage) (im.Message, error)
}

// notify 把告警的开始、升级和恢复各通知一次。中途失败的下一轮接着发，已经收到的人不会再收到。
func (s *Service) notify(ctx context.Context) error {
	alerts, err := s.q.AlertsToNotify(ctx)
	if err != nil || len(alerts) == 0 {
		return err
	}
	users, err := s.q.AlertRecipients(ctx)
	if err != nil {
		return err
	}
	for _, a := range alerts {
		stage, at := a.Tone, a.FiredAt
		if a.Status == protocol.MonitorAlertResolved {
			stage, at = a.Status, a.ResolvedAt.Time
		}
		msg, err := im.AppMessage{AppID: protocol.AppIDSystemNotice}.Card(s.card(a))
		if err != nil {
			return err
		}
		for _, u := range users {
			msg.UserID, msg.ID = u.ID, im.KeyedMsgID(at, fmt.Sprintf("alert/%d/%s/%s/%d", a.ID, a.Nonce, stage, u.ID))
			if _, err := s.Sender.Send(ctx, msg); err != nil {
				return err
			}
		}
		if err := s.q.SetAlertNotified(ctx, db.SetAlertNotifiedParams{NotifiedTone: stage, ID: a.ID}); err != nil {
			return err
		}
	}
	return nil
}

// card 是一条告警的卡片。
func (s *Service) card(a db.Alert) protocol.CardContent {
	at := func(t time.Time) string { return t.In(time.Local).Format("2006-01-02 15:04") }
	started := protocol.CardField{Label: "开始时间", Value: at(a.FiredAt)}
	c := protocol.CardContent{Title: a.Title, Status: &protocol.CardStatus{Text: "警告", Tone: a.Tone}, Fields: []protocol.CardField{{Label: "说明", Value: a.Detail}, started}}
	switch {
	case a.Status == protocol.MonitorAlertResolved:
		c.Title, c.Status = resolvedTitle(a), &protocol.CardStatus{Text: "已恢复", Tone: protocol.ToneOK}
		c.Fields = []protocol.CardField{started, {Label: "恢复时间", Value: at(a.ResolvedAt.Time)}}
	case a.Tone == protocol.ToneBad:
		c.Status.Text = "严重"
	}
	if s.Address != "" {
		c.Buttons = []protocol.CardButton{{Text: "查看", URL: s.Address + "/admin/#/overview"}}
	}
	return c
}

func resolvedTitle(a db.Alert) string { return "已恢复：" + a.Title }
