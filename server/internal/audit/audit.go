// Package audit 是操作日志（docs/api/http/audit.md）：写入 audit_log、哈希链校验和查询接口。
//
// 每条日志的 hash 接着上一条算，写入用 MySQL 命名锁排队；应用的数据库账号对 audit_log 只有插入和查询权限。
// 各模块经 auth.Auditor 接口写日志，由主程序传入 Log。
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	lockName     = "audit_log"      // 写入排队用的 MySQL 命名锁
	lockSeconds  = 5                // 等锁多久算写不进去
	writeTimeout = 10 * time.Second // 写一批的时限
	writeTries   = 3                // 写不进去时一共试几次（连接失效、主备切换）
	batchMax     = 200              // 一次最多写多少条

	targetMax  = 100 // 与 audit_log 的列宽一致，超长的截断
	labelMax   = 300
	summaryMax = 1000
	detailMax  = 1000 // detail 里每个字符串最多多少字；工号、路径等是外面传来的，日志删不掉，不能任由它变长
)

// zeroHash 是第一条日志的 prev_hash。
var zeroHash = strings.Repeat("0", 64)

// Log 把操作日志写进 audit_log，实现 auth.Auditor。
//
// 同时到达的日志合成一批，一次取锁、一个事务写完，所以高峰时只占一条数据库连接。Record 等到这一批写完才返回。
type Log struct {
	db    *sql.DB
	log   *slog.Logger
	clock func() time.Time

	mu      sync.Mutex
	pending []*waiting
	writing bool // 有协程正在写
}

type waiting struct {
	row  db.InsertAuditLogParams
	done chan struct{}
}

// New 返回 Log。
func New(sqlDB *sql.DB, log *slog.Logger) *Log {
	if log == nil {
		log = slog.Default()
	}
	return &Log{db: sqlDB, log: log, clock: time.Now}
}

// Record 写一条操作日志。业务已经提交，所以请求中途取消也照写；写不进数据库时把整条写进服务日志，不影响业务结果。
func (l *Log) Record(ctx context.Context, e auth.AuditEntry) {
	row, err := l.row(e)
	if err != nil {
		l.lost(ctx, row, err)
		return
	}
	w := &waiting{row: row, done: make(chan struct{})}
	l.mu.Lock()
	l.pending = append(l.pending, w)
	if !l.writing {
		l.writing = true
		go l.flush(context.WithoutCancel(ctx))
	}
	l.mu.Unlock()
	select {
	case <-w.done:
	case <-ctx.Done():
	}
}

// flush 一批一批地写，直到没有等着的日志。
func (l *Log) flush(ctx context.Context) {
	for {
		l.mu.Lock()
		n := min(len(l.pending), batchMax)
		batch := l.pending[:n:n]
		l.pending = l.pending[n:]
		l.writing = n > 0
		l.mu.Unlock()
		if n == 0 {
			return
		}
		rows := make([]db.InsertAuditLogParams, n)
		for i, w := range batch {
			rows[i] = w.row
		}
		err := l.write(ctx, rows)
		for try := 1; err != nil && try < writeTries; try++ {
			time.Sleep(time.Duration(try) * 200 * time.Millisecond)
			err = l.write(ctx, rows)
		}
		for _, w := range batch {
			if err != nil {
				l.lost(ctx, w.row, err)
			}
			close(w.done)
		}
	}
}

// lost 把没能写进数据库的日志完整写进服务日志。
func (l *Log) lost(ctx context.Context, r db.InsertAuditLogParams, err error) {
	l.log.ErrorContext(ctx, "操作日志没有写进数据库", "event", "audit_write_failed", "err", err, "at", r.At, "actor_role", r.ActorRole,
		"actor_id", r.ActorID, "action", r.Action, "target", r.Target, "summary", r.Summary, "detail", r.Detail, "ip", r.Ip)
}

// row 把 e 换成要写的一行；id 和哈希在写入时才定。
func (l *Log) row(e auth.AuditEntry) (db.InsertAuditLogParams, error) {
	r := db.InsertAuditLogParams{At: l.clock().UTC().Truncate(time.Millisecond), ActorRole: e.Role, ActorID: e.ActorID, Action: e.Action,
		Target: clip(e.Target, targetMax), TargetLabel: clip(e.TargetLabel, labelMax), Summary: clip(e.Summary, summaryMax), Detail: "{}"}
	if r.ActorRole == "" {
		r.ActorRole = protocol.AuditActorUser
	}
	if r.Summary == "" {
		r.Summary = Label(e.Action)
	}
	if ip := net.ParseIP(e.IP); ip != nil {
		r.Ip = ip.String()
	}
	if len(e.Detail) == 0 {
		return r, nil
	}
	detail, err := canonical(e.Detail)
	r.Detail = string(detail)
	return r, err
}

// clip 把 s 截到最多 n 个字，并换掉不合法的 UTF-8。
func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// canonical 是 v 的紧凑 JSON：每一层对象的键都按字典序，过长的字符串截短，不转义 <、>、&。
func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw)) // 转一遍，把结构体也换成按键排序的对象
	dec.UseNumber()
	var plain any
	if err := dec.Decode(&plain); err != nil {
		return nil, err
	}
	return compact(clipAll(plain))
}

// clipAll 把解开的 JSON 里每个字符串都截到 detailMax 个字。
func clipAll(v any) any {
	switch v := v.(type) {
	case string:
		return clip(v, detailMax)
	case []any:
		for i := range v {
			v[i] = clipAll(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = clipAll(v[k])
		}
	}
	return v
}

func compact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), err
}

// chainHash 是一条日志的哈希：hex(SHA-256(prev_hash + "\n" + 本条内容))，本条内容见 docs/api/http/audit.md「计算方法」。
func chainHash(r db.InsertAuditLogParams) (string, error) {
	content, err := compact([]any{r.ID, r.At.UTC().Format("2006-01-02T15:04:05.000000Z"), r.ActorRole, r.ActorID, r.Action, r.Target,
		r.TargetLabel, r.Summary, json.RawMessage(r.Detail), r.Ip})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte(r.PrevHash+"\n"), content...))
	return hex.EncodeToString(sum[:]), nil
}

// write 在命名锁里把 rows 接到链尾，全部写入或全部不写。
func (l *Log) write(ctx context.Context, rows []db.InsertAuditLogParams) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var got sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, ?)", lockName, lockSeconds).Scan(&got); err != nil {
		return err
	}
	if got.Int64 != 1 {
		return errors.New("等不到操作日志的写入锁")
	}
	defer func() {
		// 事务结束后才放锁。放不掉就关掉这条连接，锁跟着释放，不能带着锁回连接池。
		if _, err := conn.ExecContext(ctx, "DO RELEASE_LOCK(?)", lockName); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)
	last, err := q.LastAuditLog(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		last.Hash = zeroHash
	} else if err != nil {
		return err
	}
	for _, r := range rows {
		r.ID, r.PrevHash = last.ID+1, last.Hash
		if r.Hash, err = chainHash(r); err != nil {
			return err
		}
		if err := q.InsertAuditLog(ctx, r); err != nil {
			return fmt.Errorf("写操作日志 %s：%w", r.Action, err)
		}
		last.ID, last.Hash = r.ID, r.Hash
	}
	return tx.Commit()
}
