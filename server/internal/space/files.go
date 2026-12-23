package space

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"im/server/internal/file"
	"im/server/internal/protocol"
)

// 实现 file.Spaces：文件模块上传到空间、下载和预览空间里的文件时问这里。

// quotaFor 检查剩余容量够不够放 need 字节。
func (sp *space) quotaFor(need int64) error {
	if sp.UsedBytes+need <= sp.QuotaBytes {
		return nil
	}
	return fail(http.StatusConflict, protocol.CodeSpaceQuotaExceeded, "空间剩余容量不足",
		map[string]any{"quota_bytes": sp.QuotaBytes, "used_bytes": sp.UsedBytes, "need_bytes": need})
}

// CheckUpload 检查 userID 能不能把 size 字节的文件上传到空间的目录 parentID（spaces.md「上传到空间」）：
// 创建上传和完成上传时都检查，登记到目录时再检查一次。
func (s *Service) CheckUpload(ctx context.Context, userID, spaceID, parentID, size int64) error {
	v, sp, err := s.open(ctx, userID, spaceID)
	if err != nil {
		return err
	}
	_, g, err := dirAt(ctx, s.q, v, sp, parentID)
	switch {
	case err != nil:
		return err
	case !g.writable():
		return errReadOnly()
	}
	return sp.quotaFor(size)
}

// CanReadFile 报告 userID 能不能访问空间里的文件记录 fileID（含历史版本）：要能访问它所在的目录项，并且不在回收站里。
// 还没登记到目录的只有上传人能访问，own 是调用方判断好的“是不是上传人”。
func (s *Service) CanReadFile(ctx context.Context, userID, spaceID, fileID int64, own bool) (bool, error) {
	id, err := s.q.EntryOfFile(ctx, fileID)
	if errors.Is(err, sql.ErrNoRows) {
		return own, nil
	} else if err != nil {
		return false, err
	}
	v, sp, err := s.open(ctx, userID, spaceID)
	if err == nil {
		_, _, err = entryAt(ctx, s.q, v, sp, id)
	}
	var denied *file.Error
	if errors.As(err, &denied) {
		return false, nil
	}
	return err == nil, err
}

// Location 是空间里的文件记录 fileID 所在的位置，从 userID 看得到的一级开始，例如“综合办公室空间 / 值班安排”：
// 文件用作公告附件时显示。userID 不能访问时为 not_found。
func (s *Service) Location(ctx context.Context, userID, fileID int64) (string, error) {
	at, err := s.q.SpaceEntryOfFile(ctx, fileID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotFound()
	} else if err != nil {
		return "", err
	}
	v, sp, err := s.open(ctx, userID, at.SpaceID)
	if err != nil {
		return "", err
	}
	e, g, err := entryAt(ctx, s.q, v, sp, at.ID)
	if err != nil {
		return "", err
	}
	items, err := pathItems(ctx, s.q, e.Path, g.shared)
	names := []string{sp.name(v.snap)}
	for _, i := range items {
		names = append(names, i.Name)
	}
	return strings.Join(names, " / "), err
}
