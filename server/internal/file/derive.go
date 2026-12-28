package file

import (
	"context"
	"errors"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/kv"
)

// 正文抽取、Office 转换一次只处理一个，缩略图一次两个。同一个人短时间内传得多时，超出限额的排进慢队列，
// 别人新传的文件仍走快队列，不用等他的；没有人在等的成批补排（知识库）一律走慢队列。
// 两条队列的处理函数相同，结果也相同。

// 每人每 10 分钟能排进快队列的任务数：limitDerived 是抽取、转换合计，limitThumbs 是缩略图。
var (
	limitDerived = kv.Limit{Count: 20, Per: 10 * time.Minute}
	limitThumbs  = kv.Limit{Count: 60, Per: 10 * time.Minute}
)

func byUser(id int64) string { return strconv.FormatInt(id, 10) }
func byApp(id int64) string  { return "app:" + strconv.FormatInt(id, 10) }

// 只数个数挡不住很慢的 Office 文件（一个最多转 120 秒）：同一个人 officeWindow 里转换用掉的时间合计超过 officeShare 以后，
// 新排的和快队列里还没转的都进慢队列。
const (
	officeShare  = 5 * time.Minute
	officeWindow = 20 * time.Minute
)

// lane 判断新排的任务要不要进慢队列，缩略图另外算，Office 转换还要看用掉的时间。真的要排的时候才调用，调用一次算一个。
// who 是算在谁头上，成批补排的为空。
type lane struct {
	who                    string
	derived, office, thumb func() bool
}

var allSlow = lane{"", always(true), always(true), always(true)}

// laneOf 按 who（byUser、byApp）已经排了多少来定；Redis 出错时走快队列。
func (s *Service) laneOf(ctx context.Context, who string) lane {
	over := func(name string, lim kv.Limit) func() bool {
		return func() bool {
			var e *Error
			return errors.As(s.rateLimit(ctx, name, who, lim, ""), &e)
		}
	}
	derived := over("file.derived", limitDerived)
	return lane{who, derived, func() bool { return derived() || s.officeOver(ctx, who) }, over("file.thumbs", limitThumbs)}
}

func officeUsedKey(who string) string { return "file.office_used:" + who }

// officeOver 报告 who 最近转换用掉的时间超了没有；who 为空的不算，Redis 出错时当作没超。
func (s *Service) officeOver(ctx context.Context, who string) bool {
	if s.kv == nil || who == "" {
		return false
	}
	v, _, err := s.kv.Get(ctx, officeUsedKey(who))
	if err != nil {
		s.log.WarnContext(ctx, "读不到转换用掉的时间，当作没超", "err", err)
		return false
	}
	ms, _ := strconv.ParseInt(v, 10, 64)
	return time.Duration(ms)*time.Millisecond > officeShare
}

// addOfficeUsed 记下 who 又用了多久，转没转成都算。
func (s *Service) addOfficeUsed(ctx context.Context, who string, d time.Duration) {
	if s.kv == nil || who == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.kv.AddWithin(ctx, officeUsedKey(who), d.Milliseconds(), officeWindow); err != nil {
		s.log.WarnContext(ctx, "转换用掉的时间没有记下", "err", err)
	}
}

func always(slow bool) func() bool { return func() bool { return slow } }

// queueDerived 在事务 q 里按名称的类型排缩略图、Office 转换和正文抽取，这份内容已经排过的不重复；slow 决定进哪条队列。
func (s *Service) queueDerived(ctx context.Context, q *db.Queries, id int64, name string, slow lane) error {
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
func (s *Service) queueBlob(ctx context.Context, q *db.Queries, blob BlobID, name string, slow lane) error {
	if err := s.queueThumb(ctx, q, blob, name, slow.thumb); err != nil {
		return err
	}
	if err := s.queueOffice(ctx, q, blob, name, slow); err != nil {
		return err
	}
	return s.queueText(ctx, q, blob, name, slow.derived)
}
