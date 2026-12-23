package notice

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 标题、正文、附件的上限（notices.md「正文」）。
const (
	maxTitle  = 60
	maxBody   = 100000
	maxAttach = 10
)

// content 是检查过的公告或草稿内容，正文已经净化。
type content struct {
	title, body, plain string
	important          bool
	scope              *protocol.NoticeScope // 草稿还没选范围时为 nil
	dept               int64                 // 发布部门；草稿还没选时为 0
	files              []attachment
}

// attachment 是要用的附件；fromSpace 表示从文件库选的，source 是它在文件库里的位置。
type attachment struct {
	id        int64
	fromSpace bool
	source    string
}

// check 检查内容：publish 时标题、正文、范围、发布部门必填，存草稿时都可以为空，填了的按同样的规则检查。
func (s *Service) check(ctx context.Context, p *publisher, req protocol.NoticeDraftSaveRequest, publish bool) (*content, error) {
	c := &content{title: strings.TrimSpace(req.Title), important: req.Important, dept: req.PublishDeptID}
	c.body, c.plain = cleanBody(req.BodyHTML)
	fields := map[string]string{}
	switch {
	case publish && c.title == "":
		fields["title"] = "required"
	case utf8.RuneCountInString(c.title) > maxTitle:
		fields["title"] = "too_long"
	}
	switch {
	case utf8.RuneCountInString(c.body) > maxBody:
		fields["body_html"] = "too_long"
	case publish && c.plain == "":
		fields["body_html"] = "required"
	}
	if req.Scope != nil {
		sc := normScope(*req.Scope, fields)
		c.scope = &sc
	}
	if publish && c.dept == 0 {
		c.dept = p.defaultDept()
	}
	switch {
	case c.dept < 0:
		fields["publish_dept_id"] = "invalid"
	case publish && c.dept == 0: // 没填，本人也没有默认的发布部门
		fields["publish_dept_id"] = "required"
	}
	ids := unique(req.AttachmentFileIDs)
	if len(ids) > maxAttach {
		fields["attachment_file_ids"] = "too_many"
	}
	if len(fields) > 0 {
		return nil, invalid(fields)
	}
	if err := p.allow(c.scope, c.dept); err != nil {
		return nil, err
	}
	for _, id := range ids {
		a := attachment{id: id}
		var err error
		if a.fromSpace, err = s.files.NoticeSource(ctx, p.id, id); err == nil && a.fromSpace {
			a.source, err = s.spaces.Location(ctx, p.id, id)
		}
		if err != nil {
			return nil, err
		}
		c.files = append(c.files, a)
	}
	return c, nil
}

// attach 在事务 q 里把附件放进草稿（ann 为 0）或公告 ann，返回要保存的文件 ID。have 是草稿里已有的附件，存草稿时原样保留；
// 从文件库选的、已经用在别处的新建文件记录，内容不重复存储。
func attach(ctx context.Context, q *db.Queries, userID, ann int64, files []attachment, have []int64, now time.Time) ([]int64, error) {
	annID, at := sql.NullInt64{Int64: ann, Valid: ann != 0}, sql.NullTime{Time: now, Valid: true}
	out := make([]int64, len(files))
	for i, f := range files {
		var n int64
		var err error
		switch {
		case f.fromSpace:
		case ann != 0:
			n, err = q.BindNoticeFile(ctx, db.BindNoticeFileParams{AnnID: annID, BoundAt: at, ID: f.id})
		case slices.Contains(have, f.id):
			n = 1
		default:
			n, err = q.UseNoticeFile(ctx, db.UseNoticeFileParams{BoundAt: at, ID: f.id})
		}
		if err != nil {
			return nil, err
		}
		if out[i] = f.id; n == 1 {
			continue
		}
		res, err := q.CopyNoticeFile(ctx, db.CopyNoticeFileParams{UploaderID: userID, AnnID: annID,
			Source: sql.NullString{String: f.source, Valid: f.fromSpace}, BoundAt: at, CreatedAt: now, ID: f.id})
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return nil, err
		} else if n == 0 { // 检查之后被删了
			return nil, errNotFound("附件不存在")
		}
		if out[i], err = res.LastInsertId(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// attachments 按 raw（文件 ID 数组）的顺序返回附件。
func attachments(ctx context.Context, q *db.Queries, raw json.RawMessage) ([]protocol.NoticeAttachment, error) {
	ids, err := fileIDs(raw)
	out := make([]protocol.NoticeAttachment, 0, len(ids))
	if err != nil || len(ids) == 0 {
		return out, err
	}
	rows, err := q.NoticeFiles(ctx, ids)
	for _, id := range ids {
		if i := slices.IndexFunc(rows, func(r db.NoticeFilesRow) bool { return r.ID == id }); i >= 0 {
			r := rows[i]
			out = append(out, protocol.NoticeAttachment{File: protocol.FileRef{ID: r.ID, Name: r.Name, Size: r.Size, Mime: r.Mime},
				Source: r.Source.String})
		}
	}
	return out, err
}

func fileIDs(raw json.RawMessage) (ids []int64, err error) {
	err = json.Unmarshal(raw, &ids)
	return ids, err
}
