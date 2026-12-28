package file

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"strconv"
	"strings"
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

func parseUploadID(s string) ([]byte, bool) {
	h, ok := strings.CutPrefix(s, "up_")
	b, err := hex.DecodeString(h)
	return b, ok && err == nil && len(b) == 16
}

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
	var parent int64
	if req.Purpose == protocol.FilePurposeSpace && req.ParentID != nil {
		parent = *req.ParentID
	}
	if err := s.checkTarget(ctx, userID, target{req.Purpose, req.ConvID, req.SpaceID, parent, req.Size}); err != nil {
		return nil, false, err
	}
	sum, _ := hex.DecodeString(req.SHA256)
	now := s.now().UTC()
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

// ownUpload 读本人的上传会话：不存在、不是本人的为 not_found，过期为 upload_expired。lock 为 true 时在 q 的事务里锁住它。
func (s *Service) ownUpload(ctx context.Context, q *db.Queries, userID int64, uploadID string, lock bool) (db.UploadSession, error) {
	id, ok := parseUploadID(uploadID)
	if !ok {
		return db.UploadSession{}, errUploadNotFound()
	}
	get := q.GetUpload
	if lock {
		get = q.LockUpload
	}
	up, err := get(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && up.UserID != userID:
		return up, errUploadNotFound()
	case err != nil:
		return up, err
	case !s.now().Before(up.ExpiresAt):
		return up, fail(http.StatusGone, protocol.CodeFileUploadExpired, "上传已过期，请重新上传", nil)
	}
	return up, nil
}

// GetUpload 是续传查询（files.md「GET /api/v1/files/uploads/{upload_id}」）。
func (s *Service) GetUpload(ctx context.Context, userID int64, uploadID string) (*protocol.UploadSession, error) {
	up, err := s.ownUpload(ctx, s.q, userID, uploadID, false)
	if err != nil {
		return nil, err
	}
	return s.uploadView(ctx, up)
}

// CancelUpload 取消上传，删除会话和已收到的块（files.md「DELETE /api/v1/files/uploads/{upload_id}」）。
// 会话不存在、不是本人的都当作已取消；已完成的返回 conflict。
func (s *Service) CancelUpload(ctx context.Context, userID int64, uploadID string) error {
	id, ok := parseUploadID(uploadID)
	if !ok {
		return nil
	}
	up, err := s.q.GetUpload(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && up.UserID != userID {
		return nil
	} else if err != nil {
		return err
	}
	if up.Status == protocol.UploadStatusCompleted {
		return fail(http.StatusConflict, protocol.CodeConflict, "文件已经上传完成", map[string]any{"status": up.Status})
	}
	if err := s.q.DeleteUpload(ctx, id); err != nil {
		return err
	}
	return s.disk.RemoveUpload(id)
}

// recheck 在完成上传以前再查一次策略和权限，要在开事务以前做：这些检查用别的连接，
// 事务里再向连接池要一条，同时传完的文件一多就把连接占满、互相等死。
func (s *Service) recheck(ctx context.Context, userID int64, uploadID string) error {
	up, err := s.ownUpload(ctx, s.q, userID, uploadID, false)
	if err != nil {
		return err
	}
	if err := s.checkFile(ctx, up.Purpose, up.Name, up.Size); err != nil {
		return err
	}
	return s.checkTarget(ctx, userID, targetOf(up))
}

// Proof 是秒传应答（files.md「POST /api/v1/files/uploads/{upload_id}/proof」）：每个会话只有一次机会，
// 答错时会话转为 uploading；答对时在已有的 blob 上新建文件记录。
func (s *Service) Proof(ctx context.Context, userID int64, uploadID string, req protocol.UploadProofRequest) (
	*protocol.UploadSession, error) {
	if !isSHA256(req.SHA256) {
		return nil, invalid("sha256", "invalid")
	}
	var up db.UploadSession
	wrong := false
	denied := s.recheck(ctx, userID, uploadID)
	err := s.inTxWith(ctx, func(tx *sql.Tx, q *db.Queries) error {
		var err error
		if up, err = s.ownUpload(ctx, q, userID, uploadID, true); err != nil {
			return err
		}
		if up.Status != protocol.UploadStatusChallenge {
			return fail(http.StatusConflict, protocol.CodeConflict, "这个上传不在等待秒传应答", map[string]any{"status": up.Status})
		}
		blob, ok, err := s.answer(ctx, q, up)
		if err != nil {
			return err
		}
		if !ok || subtle.ConstantTimeCompare([]byte(req.SHA256), []byte(blob.answer)) != 1 {
			wrong = true // 挑战作废，转为普通上传；照常提交
			return q.SetUploadStatus(ctx, db.SetUploadStatusParams{Status: protocol.UploadStatusUploading, ID: up.ID})
		}
		if denied != nil {
			return denied
		}
		fileID, err := s.insertFile(ctx, tx, blob.id, up)
		if err != nil {
			return err
		}
		up.Status, up.FileID = protocol.UploadStatusCompleted, sql.NullInt64{Int64: fileID, Valid: true}
		return q.FinishUpload(ctx, db.FinishUploadParams{FileID: up.FileID, ID: up.ID})
	})
	if err != nil {
		return nil, err
	}
	if wrong {
		return nil, fail(http.StatusBadRequest, protocol.CodeFileUploadProofFailed, "秒传校验没通过，请上传文件", nil)
	}
	return s.uploadView(ctx, up)
}

type provenBlob struct {
	id     BlobID
	answer string
}

// answer 算出挑战的正确应答：SHA-256(nonce ‖ 已有 blob 里 [offset, offset+length) 的明文)。blob 不在了时 ok 为 false。
func (s *Service) answer(ctx context.Context, q *db.Queries, up db.UploadSession) (provenBlob, bool, error) {
	b, err := blobBySHA(ctx, q, up.Sha256)
	if errors.Is(err, sql.ErrNoRows) || err == nil && b.Size != up.Size {
		return provenBlob{}, false, nil
	} else if err != nil {
		return provenBlob{}, false, err
	}
	id, _ := blobIDFrom(b.ID)
	r, err := s.disk.OpenBlob(id, b.DekWrapped, b.Size)
	if err != nil {
		return provenBlob{}, false, err
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	h.Write([]byte(up.ChallengeNonce.String))
	if _, err := r.Copy(h, up.ChallengeOffset.Int64, up.ChallengeLength.Int64); err != nil {
		return provenBlob{}, false, err
	}
	return provenBlob{id: id, answer: hex.EncodeToString(h.Sum(nil))}, true, nil
}

// blobBySHA 在事务里找已有的相同内容，准备新建引用它的文件记录。先取消回收再加共享锁：反过来要把共享锁升级，
// 两个人同时传同一份内容时会死锁。
func blobBySHA(ctx context.Context, q *db.Queries, sum []byte) (db.Blob, error) {
	key := sql.NullString{String: string(sum), Valid: true}
	if err := q.KeepBlob(ctx, key); err != nil {
		return db.Blob{}, err
	}
	return q.GetBlobBySHA(ctx, key)
}

// insertFile 在事务 tx 里为上传会话在 blob 上新建文件记录，返回文件 ID；并按名称的类型安排缩略图、Office 转换和正文抽取。
func (s *Service) insertFile(ctx context.Context, tx *sql.Tx, blob BlobID, up db.UploadSession) (int64, error) {
	q := s.q.WithTx(tx)
	id, err := q.InsertFile(ctx, db.InsertFileParams{BlobID: blob[:], Name: up.Name, Mime: MimeOf(up.Name),
		UploaderKind: protocol.SenderUser, UploaderID: up.UserID, Purpose: up.Purpose, ConvID: up.ConvID,
		SpaceID: up.SpaceID, CreatedAt: s.now().UTC()})
	if err != nil {
		return 0, err
	}
	return id, s.queueBlob(ctx, q, blob, up.Name, s.laneOf(ctx, byUser(up.UserID)))
}

func blobIDFrom(b []byte) (BlobID, error) {
	var id BlobID
	if len(b) != len(id) {
		return id, errors.New("file: blob ID 应为 16 字节")
	}
	copy(id[:], b)
	return id, nil
}

// uploadView 是上传会话对象；完成的会话带文件信息。
func (s *Service) uploadView(ctx context.Context, up db.UploadSession) (*protocol.UploadSession, error) {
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
	if up.Status == protocol.UploadStatusCompleted && up.FileID.Valid {
		f, err := s.q.GetFile(ctx, db.GetFileParams{UserID: up.UserID, ID: up.FileID.Int64})
		if err != nil {
			return nil, err
		}
		info := s.fileInfo(f)
		v.File = &info
	}
	return v, nil
}

// fileInfo 是文件对象（files.md「GET /api/v1/files/{file_id}」）。
func (s *Service) fileInfo(f db.GetFileRow) protocol.FileInfo {
	return protocol.FileInfo{ID: f.ID, Name: f.Name, Size: f.Size, Mime: f.Mime, SHA256: hex.EncodeToString([]byte(f.Sha256.String)),
		Purpose: f.Purpose, ConvID: f.ConvID.Int64, SpaceID: f.SpaceID.Int64, UploaderKind: f.UploaderKind,
		UploaderID: f.UploaderID, CreatedAt: f.CreatedAt.UTC(), ThumbStatus: f.ThumbStatus, Preview: s.previewOf(f)}
}

// inTx 在一个事务里执行 fn；fn 返回错误时回滚。
func (s *Service) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	return s.inTxWith(ctx, func(_ *sql.Tx, q *db.Queries) error { return fn(q) })
}

// inTxWith 同 inTx，另给出事务本身（写 outbox 用）。
func (s *Service) inTxWith(ctx context.Context, fn func(tx *sql.Tx, q *db.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx, s.q.WithTx(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}
