package file

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"im/server/internal/protocol"
)

// NoticeSource 检查 userID 能不能把文件 id 用作公告附件（docs/api/http/notices.md「附件的来源」）：本人上传的公告附件，
// 或本人能访问的文件库文件，fromSpace 报告是不是后者。没有这个文件时为 not_found，其他文件（别人上传的、聊天里的）为 not_allowed。
func (s *Service) NoticeSource(ctx context.Context, userID, id int64) (fromSpace bool, err error) {
	f, err := s.access(ctx, userID, id)
	var denied *Error
	switch {
	case errors.As(err, &denied):
		if _, err := s.q.FileBlobID(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return false, fail(http.StatusNotFound, protocol.CodeNotFound, "附件不存在", nil)
		} else if err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case f.Purpose == protocol.FilePurposeSpace:
		return true, nil
	case f.Purpose == protocol.FilePurposeNotice && f.UploaderKind == protocol.SenderUser && f.UploaderID == userID:
		return false, nil
	}
	return false, invalid("attachment_file_ids", "not_allowed")
}
