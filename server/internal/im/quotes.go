package im

import (
	"bytes"
	"context"
	"encoding/json"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// Views 把消息转成返回给客户端的消息对象，引用的摘要按 hideQuotes 清掉。
func (s *Store) Views(ctx context.Context, msgs ...Message) ([]protocol.Message, error) {
	out := make([]protocol.Message, len(msgs))
	contents := make([]*json.RawMessage, len(msgs))
	for i, m := range msgs {
		out[i] = messageView(m)
		contents[i] = &out[i].Content
	}
	return out, hideQuotes(ctx, s.q, contents...)
}

// hideQuotes 清掉引用里的摘要：引用的消息已经撤回的；过了保留期删掉的也清，分不出它以前有没有撤回过，另外标上 expired。
// 消息只有保留期清理会删，库里没有就是过了保留期。
// 库里存的不改，每次返回前查；一批只查一次，没有引用的不查。
func hideQuotes(ctx context.Context, q *db.Queries, contents ...*json.RawMessage) error {
	type quoting struct {
		content *json.RawMessage
		id      MsgID
		quote   *protocol.MsgQuote
	}
	var list []quoting
	var ids [][]byte
	for _, c := range contents {
		var v struct {
			Quote *protocol.MsgQuote `json:"quote"`
		}
		if !bytes.Contains(*c, []byte(`"quote"`)) || json.Unmarshal(*c, &v) != nil || v.Quote == nil || v.Quote.Summary == "" {
			continue
		}
		id, _ := ParseMsgID(v.Quote.MsgID)
		list, ids = append(list, quoting{c, id, v.Quote}), append(ids, id[:])
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.MessageRecalls(ctx, ids)
	if err != nil {
		return err
	}
	recalled := make(map[MsgID]bool, len(rows))
	for _, r := range rows {
		recalled[MsgID(r.ID)] = r.RecalledAt.Valid
	}
	for _, x := range list {
		gone, kept := recalled[x.id]
		if kept && !gone {
			continue
		}
		var c map[string]json.RawMessage
		if err := json.Unmarshal(*x.content, &c); err != nil {
			return err
		}
		x.quote.Summary, x.quote.Expired = "", !kept
		if c["quote"], err = json.Marshal(x.quote); err != nil {
			return err
		}
		if *x.content, err = json.Marshal(c); err != nil {
			return err
		}
	}
	return nil
}
