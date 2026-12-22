package file

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

func errFileNotFound() error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在", nil)
}

// access 取出 userID 有权访问的文件（files.md「访问权限」），每次请求都重新判断。无权访问的一律 not_found；
// 有权访问、但所在消息已撤回的是 file_gone。管理员在这里没有额外权限。
func (s *Service) access(ctx context.Context, userID, fileID int64) (db.GetFileRow, error) {
	f, err := s.q.GetFile(ctx, db.GetFileParams{UserID: userID, ID: fileID})
	if errors.Is(err, sql.ErrNoRows) {
		return f, errFileNotFound()
	} else if err != nil {
		return f, err
	}
	own := f.UploaderKind == protocol.SenderUser && f.UploaderID == userID
	ok := false
	switch f.Purpose {
	case protocol.FilePurposeChat:
		if !f.MsgID.Valid {
			ok = own // 还没被消息引用：只有上传人
			break
		}
		if !f.MsgSeq.Valid || !f.MemberStatus.Valid {
			break
		}
		seq := f.MsgSeq.Int64
		switch f.MemberStatus.String {
		case protocol.ConvStatusActive: // 入群前的消息看不到
			ok = seq > f.JoinedSeq.Int64
		case protocol.ConvStatusDissolved: // 解散时的成员仍能访问解散前的消息
			ok = seq > f.JoinedSeq.Int64 && seq <= f.LeftSeq.Int64
		} // 退群、被移出后不能访问
	case protocol.FilePurposeSticker:
		ok = own // 收藏的表情只有收藏它的人
	} // space、notice 由「公告与文件库」接入；头像不经本模块访问；open 只由开放接口使用
	if !ok {
		return f, errFileNotFound()
	}
	if f.RecalledAt.Valid {
		return f, fail(http.StatusGone, protocol.CodeFileGone, "所在消息已撤回", map[string]any{"reason": protocol.FileGoneRecalled})
	}
	return f, nil
}

// Info 是文件信息（files.md「GET /api/v1/files/{file_id}」）。
func (s *Service) Info(ctx context.Context, userID, fileID int64) (*protocol.FileInfo, error) {
	f, err := s.access(ctx, userID, fileID)
	if err != nil {
		return nil, err
	}
	v := fileInfo(f)
	return &v, nil
}
