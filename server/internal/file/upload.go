package file

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 上传会话的规则（files.md「上传流程」「频率限制」「可调的默认值」）。
const (
	UploadTTL      = 7 * 24 * time.Hour
	maxOpenUploads = 20      // 每人同时未完成的上传会话
	proofMaxLen    = 1 << 20 // 秒传挑战的区间长度上限
	proofNonceLen  = 16
)

var limitCreateUpload = kv.Limit{Count: 60, Per: time.Minute}

// 上传会话 ID 是 up_ 加 16 字节随机数的十六进制。
func formatUploadID(id []byte) string { return "up_" + hex.EncodeToString(id) }

func nullID(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v != 0} }

// checkCreate 检查创建上传的字段格式，不对的都列进 fields。
func checkCreate(req protocol.UploadCreateRequest) error {
	fields := map[string]string{}
	if p := NameProblem(req.Name); p != "" {
		fields["name"] = p
	}
	if req.Size < 1 {
		fields["size"] = "invalid"
	}
	if !isSHA256(req.SHA256) {
		fields["sha256"] = "invalid"
	}
	switch req.Purpose {
	case protocol.FilePurposeChat:
		if req.ConvID <= 0 {
			fields["conv_id"] = "required"
		}
	case protocol.FilePurposeSpace:
		if req.SpaceID <= 0 {
			fields["space_id"] = "required"
		}
		if req.ParentID != nil && *req.ParentID < 0 {
			fields["parent_id"] = "invalid"
		}
	case protocol.FilePurposeNotice, protocol.FilePurposeSticker:
	case "":
		fields["purpose"] = "required"
	default: // avatar 由上传头像的接口建立，open 只由开放接口创建
		fields["purpose"] = "invalid"
	}
	if len(fields) > 0 {
		return invalidFields(fields)
	}
	return nil
}

// CreateUpload 创建上传（files.md「POST /api/v1/files/uploads」）。同一个人有未过期、未完成的同一上传时取回原会话，
// created 为 false。服务器已有相同内容时出秒传挑战。
func (s *Service) CreateUpload(ctx context.Context, userID int64, req protocol.UploadCreateRequest) (
	_ *protocol.UploadSession, created bool, _ error) {
	if err := checkCreate(req); err != nil {
		return nil, false, err
	}
	if err := s.rateLimit(ctx, "file.upload", strconv.FormatInt(userID, 10), limitCreateUpload, "too_frequent"); err != nil {
		return nil, false, err
	}
	if err := s.checkFile(ctx, req.Purpose, req.Name, req.Size); err != nil {
		return nil, false, err
	}
	if err := s.checkTarget(ctx, userID, req.Purpose, req.ConvID); err != nil {
		return nil, false, err
	}
	sum, _ := hex.DecodeString(req.SHA256)
	now := s.now().UTC()
	var parent int64
	if req.Purpose == protocol.FilePurposeSpace && req.ParentID != nil {
		parent = *req.ParentID
	}
	convID, spaceID := nullID(0), nullID(0)
	switch req.Purpose {
	case protocol.FilePurposeChat:
		convID = nullID(req.ConvID)
	case protocol.FilePurposeSpace:
		spaceID = nullID(req.SpaceID)
	}

	old, err := s.q.FindReusableUpload(ctx, db.FindReusableUploadParams{UserID: userID, Sha256: sum, Size: req.Size,
		Purpose: req.Purpose, ConvID: convID, SpaceID: spaceID, ParentID: nullID(parent), Now: now})
	switch {
	case err == nil:
		if old.Name != req.Name {
			if err := s.q.RenameUpload(ctx, db.RenameUploadParams{Name: req.Name, ID: old.ID}); err != nil {
				return nil, false, err
			}
			old.Name = req.Name
		}
		v, err := s.uploadView(ctx, old)
		return v, false, err
	case !errors.Is(err, sql.ErrNoRows):
		return nil, false, err
	}
	n, err := s.q.CountOpenUploads(ctx, db.CountOpenUploadsParams{UserID: userID, Now: now})
	if err != nil {
		return nil, false, err
	}
	if n >= maxOpenUploads {
		return nil, false, fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "未完成的上传太多了，请先完成或取消一些",
			map[string]any{"retry_after": 60, "reason": "too_many_uploads"})
	}

	id, blob, dek := make([]byte, 16), NewBlobID(), NewDEK()
	_, _ = rand.Read(id)
	row := db.InsertUploadParams{ID: id, UserID: userID, Name: req.Name, Sha256: sum, Size: req.Size, Purpose: req.Purpose,
		ConvID: convID, SpaceID: spaceID, ParentID: nullID(parent), Status: protocol.UploadStatusUploading,
		ChunkSize: ChunkSize, Received: newBitmap(chunkCount(req.Size, ChunkSize)), BlobID: blob[:],
		DekWrapped: s.disk.KEK().Wrap(blob, dek), CreatedAt: now, ExpiresAt: now.Add(UploadTTL)}
	have, err := s.q.GetBlobBySHA(ctx, sql.NullString{String: string(sum), Valid: true})
	switch {
	case err == nil && have.Size == req.Size: // 服务器已有相同内容：出秒传挑战
		length := min(req.Size, proofMaxLen)
		off, err := rand.Int(rand.Reader, big.NewInt(req.Size-length+1))
		if err != nil {
			return nil, false, err
		}
		nonce := make([]byte, proofNonceLen)
		_, _ = rand.Read(nonce)
		row.Status = protocol.UploadStatusChallenge
		row.ChallengeOffset = sql.NullInt64{Int64: off.Int64(), Valid: true}
		row.ChallengeLength = sql.NullInt64{Int64: length, Valid: true}
		row.ChallengeNonce = sql.NullString{String: string(nonce), Valid: true}
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return nil, false, err
	}
	if err := s.q.InsertUpload(ctx, row); err != nil {
		return nil, false, err
	}
	v, err := s.uploadView(ctx, db.UploadSession{ID: id, UserID: userID, Name: req.Name, Sha256: sum, Size: req.Size,
		Purpose: req.Purpose, ConvID: convID, SpaceID: spaceID, ParentID: row.ParentID, Status: row.Status,
		ChallengeOffset: row.ChallengeOffset, ChallengeLength: row.ChallengeLength, ChallengeNonce: row.ChallengeNonce,
		ChunkSize: ChunkSize, Received: row.Received, CreatedAt: now, ExpiresAt: row.ExpiresAt})
	return v, true, err
}

// uploadView 是上传会话对象。
func (s *Service) uploadView(_ context.Context, up db.UploadSession) (*protocol.UploadSession, error) {
	chunks := chunkCount(up.Size, up.ChunkSize)
	v := &protocol.UploadSession{UploadID: formatUploadID(up.ID), Status: up.Status, Name: up.Name, Size: up.Size,
		SHA256: hex.EncodeToString(up.Sha256), Purpose: up.Purpose, ConvID: up.ConvID.Int64, SpaceID: up.SpaceID.Int64,
		ChunkSize: up.ChunkSize, ChunkCount: int(chunks), Received: base64.StdEncoding.EncodeToString(up.Received),
		ReceivedCount: int(bitmap(up.Received).count(chunks)), Parallel: UploadParallel,
		CreatedAt: up.CreatedAt.UTC(), ExpiresAt: up.ExpiresAt.UTC()}
	if up.Purpose == protocol.FilePurposeSpace {
		v.ParentID = &up.ParentID.Int64
	}
	if up.Status == protocol.UploadStatusChallenge {
		v.Challenge = &protocol.UploadChallenge{Offset: up.ChallengeOffset.Int64, Length: up.ChallengeLength.Int64,
			Nonce: base64.StdEncoding.EncodeToString([]byte(up.ChallengeNonce.String))}
	}
	return v, nil
}
