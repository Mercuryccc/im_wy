package file

import (
	"context"
	"errors"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/kv"
)

// 正文抽取和 Office 转换一次只处理一个。同一个人短时间内传得多时，超出 limitDerived 的排进慢队列，
// 别人新传的文件仍走快队列，不用等他的；没有人在等的成批补排（知识库）一律走慢队列。
// 两条队列的处理函数相同，结果也相同。

// limitDerived 是每人每 10 分钟能排进快队列的抽取、转换任务数，两种合计。
var limitDerived = kv.Limit{Count: 20, Per: 10 * time.Minute}

func byUser(id int64) string { return strconv.FormatInt(id, 10) }
func byApp(id int64) string  { return "app:" + strconv.FormatInt(id, 10) }

// laneOf 返回 who（byUser、byApp）新排的任务要不要进慢队列。真的要排的时候才调用，调用一次算一个；Redis 出错时走快队列。
func (s *Service) laneOf(ctx context.Context, who string) func() bool {
	return func() bool {
		var e *Error
		return errors.As(s.rateLimit(ctx, "file.derived", who, limitDerived, ""), &e)
	}
}

func always(slow bool) func() bool { return func() bool { return slow } }

// queueDerived 在事务 q 里按名称的类型排缩略图、Office 转换和正文抽取，这份内容已经排过的不重复；slow 决定进哪条队列。
func (s *Service) queueDerived(ctx context.Context, q *db.Queries, id int64, name string, slow func() bool) error {
	raw, err := q.FileBlobID(ctx, id)
	if err != nil {
		return err
	}
	blob, err := blobIDFrom(raw)
	if err != nil {
		return err
	}
	return s.queueBlob(ctx, q, blob, name, slow)
}

// queueBlob 在事务 q 里按名称的类型给 blob 排缩略图、Office 转换和正文抽取。
func (s *Service) queueBlob(ctx context.Context, q *db.Queries, blob BlobID, name string, slow func() bool) error {
	if err := s.queueThumb(ctx, q, blob, name); err != nil {
		return err
	}
	if err := s.queueOffice(ctx, q, blob, name, slow); err != nil {
		return err
	}
	return s.queueText(ctx, q, blob, name, slow)
}
