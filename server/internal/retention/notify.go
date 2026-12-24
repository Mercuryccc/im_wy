package retention

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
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
	event  *protocol.MonitorRetentionEvent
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
func (n *Notifier) check(ctx context.Context) {
	n.mu.Lock()
	defer n.mu.Unlock()
	first, old := !n.loaded, n.last
	if err := n.load(ctx); err != nil {
		if ctx.Err() == nil {
			n.log.WarnContext(ctx, "读最近一次保留期清理失败，稍后再试", "err", err)
		}
		return
	}
	if !first && n.last != old && n.event != nil {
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

// load 读最近做完的清理和现在的设置。截止时间用那次清理实际用的：只让终端删服务端已经删掉的；
// 那次没做完的、现在已经关掉清理的一类不给。
func (n *Notifier) load(ctx context.Context) error {
	st, err := n.settings.MessageSettings(ctx)
	if err != nil {
		return err
	}
	row, err := n.q.LastRetention(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		n.loaded = true
		return nil
	} else if err != nil {
		return err
	}
	var s struct {
		Messages   *time.Time `json:"messages_before"`
		Files      *time.Time `json:"files_before"`
		Unfinished []string   `json:"unfinished"`
	}
	if err := json.Unmarshal(row.Stats, &s); err != nil {
		return err
	}
	ev := &protocol.MonitorRetentionEvent{Kind: protocol.EventRetention}
	if st.MessageRetention.Enabled && !slices.Contains(s.Unfinished, unfinishedMessages) {
		ev.MessagesBefore = s.Messages
	}
	if st.FileRetention.Enabled && !slices.Contains(s.Unfinished, unfinishedFiles) {
		ev.FilesBefore = s.Files
	}
	if n.loaded, n.last, n.event = true, row.ID, ev; ev.MessagesBefore == nil && ev.FilesBefore == nil {
		n.event = nil
	}
	return nil
}
