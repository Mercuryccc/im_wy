package search

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 文件索引（docs/api/http/search.md「GET /api/v1/search/files」）：聊天文件每条文件记录一份文档，随所在消息一起建（文件名），
// 正文抽取好以后再写一次（文件名加正文）。文件库的文件见 entries.go。

// KindFile 是正文抽取好以后更新文件索引的任务。
var KindFile = task.Kind{Name: "search.index_file", Queue: QueueIndex, Summary: func(p []byte) string {
	var j fileJob
	_ = json.Unmarshal(p, &j)
	return "blob " + j.Blob
}}

type fileJob struct {
	Blob  string `json:"blob"`            // blob ID，32 位十六进制
	After int64  `json:"after,omitempty"` // 上一段做到这一个
	Space bool   `json:"space,omitempty"` // 聊天文件做完了，After 是文件库的
}

// TextReady 在记下抽取结果的事务里安排更新文件索引和知识库，接在 file.Config.OnText 上。没有正文的，知识库也要记下原因。
func TextReady(ctx context.Context, q *db.Queries, blob file.BlobID, found bool) error {
	if in, err := q.BlobInSpaces(ctx, blob[:]); err != nil {
		return err
	} else if in {
		if _, err := task.EnqueueTo(ctx, q, KindKB, kbJob{Blob: hex.EncodeToString(blob[:])}, time.Now()); err != nil {
			return err
		}
	}
	if !found {
		return nil
	}
	_, err := task.EnqueueTo(ctx, q, KindFile, fileJob{Blob: hex.EncodeToString(blob[:])}, time.Now())
	return err
}

// Texts 读抽取好的正文（file.Service 实现）。
type Texts interface {
	ReadText(id file.BlobID, wrapped []byte, size int64) (string, error)
	QueueText(ctx context.Context, id file.BlobID, name string) (bool, error)
}

const (
	filePage  = 200      // 同一内容被很多会话引用时，一次取几条记录
	bulkBytes = 20 << 20 // 一次批量写入编码后大约到这么多就发出去；Elasticsearch 默认最多收 100 MB
	bulkDocs  = 2000     // 很小的也最多攒这么多份
)

// loadFiles 加上消息任务和正文任务涉及的文件：消息任务里的文件随消息一起更新，正文任务更新引用这个 blob 的全部文件，含文件库的。
// 正文到要写的时候才读，免得一批文件的正文同时占着内存。
func (s *Indexer) loadFiles(ctx context.Context, b *batch, msgTasks map[string][]int, msgIDs [][]byte) error {
	texts := &textCache{texts: s.texts}
	if len(msgIDs) > 0 {
		rows, err := s.q.FilesToIndexByMsgs(ctx, msgIDs)
		if err != nil {
			return fmt.Errorf("读要建索引的文件：%w", err)
		}
		for _, r := range rows {
			b.add(fileDocument(db.FilesToIndexByBlobRow(r), texts), msgTasks[string(r.MsgID)]...)
		}
	}
	type blobJob struct {
		fileJob
		id    []byte
		owner int
	}
	var jobs []blobJob
	for i, t := range b.tasks {
		if t.Kind != KindFile.Name {
			continue
		}
		var j fileJob
		if b.errs[i] = t.Decode(&j); b.errs[i] != nil {
			continue
		}
		blob, err := hex.DecodeString(j.Blob)
		if err != nil || len(blob) != len(file.BlobID{}) {
			b.errs[i] = task.Permanent(errors.New("search: blob ID 不对"))
			continue
		}
		jobs = append(jobs, blobJob{fileJob: j, id: blob, owner: i})
	}
	return s.quota.split(len(jobs), func(k int, left *quota) error {
		j := jobs[k]
		if !j.Space {
			after, done, err := pages(j.After, left, func(after int64) ([]db.FilesToIndexByBlobRow, error) {
				return s.q.FilesToIndexByBlob(ctx, db.FilesToIndexByBlobParams{BlobID: j.id, AfterID: after, Limit: filePage})
			}, func(r db.FilesToIndexByBlobRow) (int64, int64, error) {
				b.add(fileDocument(r, texts), j.owner)
				return r.ID, r.TextSize.Int64, nil
			})
			if err != nil {
				return err
			}
			if !done {
				b.later(KindFile, fileJob{Blob: j.Blob, After: after}, []int{j.owner})
				return nil
			}
			j.After = 0
		}
		after, done, err := s.entriesOfBlob(ctx, j.id, j.After, left, fileEntries(b, texts), j.owner)
		if err == nil && !done {
			b.later(KindFile, fileJob{Blob: j.Blob, After: after, Space: true}, []int{j.owner})
		}
		return err
	})
}

// fileVersion 是文件文档的版本，随内容只增：只有文件名是 1，有了正文加 1，撤回后加 2。
func fileVersion(recalled, text bool) int64 {
	v := int64(1)
	if recalled {
		v += 2
	}
	if text {
		v++
	}
	return v
}

// fileDocument 是一个聊天文件的索引文档。
func fileDocument(r db.FilesToIndexByBlobRow, texts *textCache) document {
	body := obj{"scope": protocol.SearchFileScopeChat, "file_id": r.ID, "conv_id": r.ConvID.Int64, "msg_id": msgID(r.MsgID), "seq": r.Seq,
		"sender_kind": r.SenderKind, "sender_id": r.SenderID, "at": r.CreatedAt.UnixMilli(), "recalled": r.RecalledAt.Valid, "name": clean(r.Name)}
	d := document{family: files, at: r.CreatedAt, id: strconv.FormatInt(r.ID, 10), body: body,
		version: fileVersion(r.RecalledAt.Valid, r.TextID.Valid)}
	if r.TextID.Valid {
		d.load = texts.field(r.TextID.String, r.TextDek.String, r.TextSize.Int64)
	}
	return d
}

// textCache 留着最近读的一份正文：同一内容的多条文件记录是挨着写的。
type textCache struct {
	texts Texts
	id    file.BlobID
	text  string
}

// field 是补进文档的 text 字段：整份正文，不分页。
func (c *textCache) field(id, wrapped string, size int64) func() (obj, error) {
	return func() (obj, error) {
		t, err := c.get(file.BlobID([]byte(id)), []byte(wrapped), size)
		return obj{"text": strings.ReplaceAll(t, string(file.PageEnd), "\n")}, err
	}
}

func (c *textCache) get(id file.BlobID, wrapped []byte, size int64) (string, error) {
	if c.id == id {
		return c.text, nil
	}
	t, err := c.texts.ReadText(id, wrapped, size)
	if err != nil {
		return "", fmt.Errorf("读抽取好的正文：%w", err)
	}
	c.id, c.text = id, plain(t, "\n\t"+string(file.PageEnd))
	return c.text, nil
}
