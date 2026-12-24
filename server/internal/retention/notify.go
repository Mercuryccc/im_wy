package retention

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// Gateway 向终端推送，由 gateway.Server 实现。
type Gateway interface {
	PushAll(t string, d any)
	PushDevices(deviceIDs []string, t string, d any)
}

// Notifier 通知终端删除本地缓存里到期的内容（docs/api/http/monitor.md「retention」），im-server 里运行。
// 清理在 im-worker 里做，这里每分钟看一次最近做完的那次：有新的就推给全部在线终端；终端连上时也推一次。
type Notifier struct {
	q        *db.Queries
	settings settings.Messages
	gw       Gateway
	log      *slog.Logger

	mu     sync.Mutex
	loaded bool
	last   int64 // 最近一次清理的运行记录 ID
	// 服务端已经删到的时间，不看设置里是不是关掉了。
	messages, files time.Time
	event           *protocol.MonitorRetentionEvent
}

// NewNotifier 返回 Notifier，用 Run 启动。
func NewNotifier(conn *sql.DB, st settings.Messages, gw Gateway, log *slog.Logger) *Notifier {
	if log == nil {
		log = slog.Default()
	}
	return &Notifier{q: db.New(conn), settings: st, gw: gw, log: log}
}

// Run 每分钟检查一次，直到 ctx 结束。
func (n *Notifier) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		n.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// check 重新读一次；有新做完的清理时推给全部在线终端。启动后的第一次不推，终端连上时会各推一次。
// 进了死信、重新投递后做完的还是同一条运行记录，所以还要看删到的时间有没有变晚。
func (n *Notifier) check(ctx context.Context) {
	n.mu.Lock()
	defer n.mu.Unlock()
	first, old, messages, files := !n.loaded, n.last, n.messages, n.files
	if err := n.load(ctx); err != nil {
		if ctx.Err() == nil {
			n.log.WarnContext(ctx, "读最近一次保留期清理失败，稍后再试", "err", err)
		}
		return
	}
	if !first && n.event != nil && (n.last != old || n.messages.After(messages) || n.files.After(files)) {
		n.gw.PushAll(protocol.FrameEventPush, n.event)
	}
}

// Connected 在终端认证成功后调用：没赶上那次推送的终端，这时删掉本地到期的内容。
func (n *Notifier) Connected(ctx context.Context, deviceID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.loaded {
		if err := n.load(ctx); err != nil {
			n.log.WarnContext(ctx, "读最近一次保留期清理失败", "device_id", deviceID, "err", err)
			return
		}
	}
	if n.event != nil {
		n.gw.PushDevices([]string{deviceID}, protocol.FrameEventPush, n.event)
	}
}

// load 读最近做完的清理和现在的设置。截止时间用历次清理里最晚的：到那里为止服务端都删掉了，而保留期调长以后，这一次的会更早，
// 之前没上线的终端就删不到了。现在已经关掉清理的一类不给。
func (n *Notifier) load(ctx context.Context) error {
	st, err := n.settings.MessageSettings(ctx)
	if err != nil {
		return err
	}
	id, messages, files, err := cleared(ctx, n.q)
	if err != nil {
		return err
	}
	ev := &protocol.MonitorRetentionEvent{Kind: protocol.EventRetention}
	if st.MessageRetention.Enabled && !messages.IsZero() {
		ev.MessagesBefore = &messages
	}
	if st.FileRetention.Enabled && !files.IsZero() {
		ev.FilesBefore = &files
	}
	n.messages, n.files = messages, files
	if n.loaded, n.last, n.event = true, id, ev; ev.MessagesBefore == nil && ev.FilesBefore == nil {
		n.event = nil
	}
	return nil
}
