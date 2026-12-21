package file

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

var errChunkTooLarge = fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "分块超过了分块大小", nil)

// sealerOf 是上传会话将来的 blob 的分段加密器。
func (s *Service) sealerOf(up db.UploadSession) (*sealer, error) {
	blob, err := blobIDFrom(up.BlobID)
	if err != nil {
		return nil, err
	}
	dek, err := s.disk.KEK().Unwrap(blob, up.DekWrapped)
	if err != nil {
		return nil, err
	}
	return newSealer(blob, dek)
}

// UploadChunk 收一个分块（files.md「PUT /api/v1/files/uploads/{upload_id}/chunks/{index}」）：边读边算 SHA-256、
// 边按它在 blob 里的位置加密写进临时文件，长度和哈希都对才改名成正式的块并记进位图；已收到的块不再写。
// length 是请求的 Content-Length，不知道时为 -1。
func (s *Service) UploadChunk(ctx context.Context, userID int64, uploadID string, index int64, sum string, length int64,
	body io.Reader) (*protocol.UploadChunkResponse, error) {
	up, err := s.ownUpload(ctx, s.q, userID, uploadID, false)
	if err != nil {
		return nil, err
	}
	if up.Status == protocol.UploadStatusCompleted {
		return nil, fail(http.StatusConflict, protocol.CodeConflict, "这个上传已经完成", map[string]any{"status": up.Status})
	}
	chunks := chunkCount(up.Size, up.ChunkSize)
	switch {
	case index < 0 || index >= chunks:
		return nil, invalid("index", "out_of_range")
	case sum == "":
		return nil, invalid(protocol.UploadChunkSHA256Header, "required")
	case !isSHA256(sum):
		return nil, invalid(protocol.UploadChunkSHA256Header, "invalid")
	case length > up.ChunkSize:
		return nil, errChunkTooLarge
	}
	resp := func(received []byte) *protocol.UploadChunkResponse {
		return &protocol.UploadChunkResponse{Index: int(index), ReceivedCount: int(bitmap(received).count(chunks)),
			ChunkCount: int(chunks)}
	}
	if bitmap(up.Received).has(index) {
		return resp(up.Received), nil
	}
	if err := s.writeChunk(up, index, sum, body); err != nil {
		return nil, err
	}
	var received []byte
	err = s.inTx(ctx, func(q *db.Queries) error {
		up, err := q.LockUpload(ctx, up.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return errUploadNotFound() // 传的时候被取消了
		} else if err != nil {
			return err
		}
		if up.Status == protocol.UploadStatusCompleted {
			received = up.Received
			return nil
		}
		b := bitmap(up.Received)
		b.set(index)
		received = b
		return q.MarkChunk(ctx, db.MarkChunkParams{Received: b, ID: up.ID})
	})
	if err != nil {
		return nil, err
	}
	return resp(received), nil
}

// writeChunk 把第 index 块加密写进上传会话的临时目录。
func (s *Service) writeChunk(up db.UploadSession, index int64, sum string, body io.Reader) error {
	sl, err := s.sealerOf(up)
	if err != nil {
		return err
	}
	want := min(up.ChunkSize, up.Size-index*up.ChunkSize)
	dir := s.disk.uploadDir(up.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "part-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // 改名成功后删不到，忽略
	h := sha256.New()
	w := newSegmentWriter(tmp, sl, index*up.ChunkSize/SegmentSize, SegmentCount(up.Size)-1)
	n, err := io.Copy(io.MultiWriter(h, w), io.LimitReader(body, want+1))
	switch {
	case err == nil && n > want:
		err = errChunkTooLarge
	case err == nil && n != want:
		err = invalid("body", "wrong_length")
	case err == nil && hex.EncodeToString(h.Sum(nil)) != sum:
		err = fail(http.StatusBadRequest, protocol.CodeFileChunkHashMismatch, "这一块的内容与校验值不符，请重传这一块", nil)
	}
	err = errors.Join(err, w.Close(), tmp.Sync(), tmp.Close())
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, strconv.FormatInt(index, 10)))
}

// assemble 按顺序读各块：解密并计算整文件的 SHA-256，同时把密文拼进临时目录里的 blob 文件，返回它的路径。
// 块被改动、调换或截断时返回 ErrCorrupt。
func (s *Service) assemble(up db.UploadSession, h hash.Hash) (string, error) {
	sl, err := s.sealerOf(up)
	if err != nil {
		return "", err
	}
	dir := s.disk.uploadDir(up.ID)
	path := filepath.Join(dir, "blob")
	out, err := os.Create(path) //nolint:gosec // 路径由会话 ID 生成
	if err != nil {
		return "", err
	}
	r := newReader(nil, sl, up.Size)
	buf, plain := make([]byte, SegmentSize+SegmentOverhead), make([]byte, 0, SegmentSize)
	perChunk := up.ChunkSize / SegmentSize
	for c := range chunkCount(up.Size, up.ChunkSize) {
		f, err := os.Open(filepath.Join(dir, strconv.FormatInt(c, 10))) //nolint:gosec // 同上
		if err != nil {
			return "", errors.Join(err, out.Close())
		}
		r.f = &offsetReaderAt{f: f, base: c * perChunk * (SegmentSize + SegmentOverhead)}
		for i := c * perChunk; i < min((c+1)*perChunk, r.segs) && err == nil; i++ {
			var p []byte
			if p, err = r.segment(i, buf, plain); err == nil {
				h.Write(p)
				_, err = out.Write(buf[:len(p)+SegmentOverhead])
			}
		}
		if err := errors.Join(err, f.Close()); err != nil {
			return "", errors.Join(err, out.Close())
		}
	}
	return path, errors.Join(out.Sync(), out.Close())
}

// offsetReaderAt 把一个块文件当作整个 blob 里从 base 开始的一段来读。
type offsetReaderAt struct {
	f    io.ReaderAt
	base int64
}

func (o *offsetReaderAt) ReadAt(p []byte, off int64) (int, error) { return o.f.ReadAt(p, off-o.base) }

// CompleteUpload 完成上传（files.md「POST /api/v1/files/uploads/{upload_id}/complete」）：块齐了、再查一次策略和权限后，
// 顺序解密算整文件 SHA-256；一致才移入正式存储、登记 blob 和文件记录，不一致删除会话和块。重复调用返回同一结果。
// 整个过程锁住会话行（开发机上 4 GB 约 6 秒），同一会话同时完成的请求排队，后来的直接拿到结果。
func (s *Service) CompleteUpload(ctx context.Context, userID int64, uploadID string) (*protocol.UploadSession, error) {
	var up db.UploadSession
	var err error
	for try := 0; try < 2; try++ { // 另一个会话同时登记了相同内容（唯一键冲突）时再来一次，就会用上它的 blob
		if up, err = s.complete(ctx, userID, uploadID); !mysql.IsDuplicateKey(err) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	if err := s.disk.RemoveUpload(up.ID); err != nil {
		s.log.WarnContext(ctx, "删除上传的临时目录失败", "err", err)
	}
	return s.uploadView(ctx, up)
}

func (s *Service) complete(ctx context.Context, userID int64, uploadID string) (db.UploadSession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return db.UploadSession{}, err
	}
	q := s.q.WithTx(tx)
	placed := false
	up, hashBad, err := s.completeTx(ctx, q, userID, uploadID, &placed)
	if err != nil {
		if placed { // 登记没成，放进去的 blob 文件没人引用
			err = errors.Join(err, s.disk.RemoveBlob(BlobID(up.BlobID)))
		}
		return up, errors.Join(err, tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return up, err
	}
	if hashBad {
		return up, errors.Join(s.disk.RemoveUpload(up.ID),
			fail(http.StatusUnprocessableEntity, protocol.CodeFileHashMismatch, "文件内容与声明的 SHA-256 不符，请重新上传", nil))
	}
	return up, nil
}

// completeTx 是完成上传在事务 q 里的部分；哈希不一致时删除会话（照常提交），hashBad 为 true。
func (s *Service) completeTx(ctx context.Context, q *db.Queries, userID int64, uploadID string, placed *bool) (
	up db.UploadSession, hashBad bool, err error) {
	if up, err = s.ownUpload(ctx, q, userID, uploadID, true); err != nil || up.Status == protocol.UploadStatusCompleted {
		return up, false, err
	}
	chunks := chunkCount(up.Size, up.ChunkSize)
	if missing := chunks - bitmap(up.Received).count(chunks); missing > 0 {
		return up, false, fail(http.StatusConflict, protocol.CodeFileUploadIncomplete, fmt.Sprintf("还有 %d 块没有收到", missing),
			map[string]any{"missing_count": missing})
	}
	if err := s.checkFile(ctx, up.Purpose, up.Name, up.Size); err != nil {
		return up, false, err
	}
	if err := s.checkTarget(ctx, userID, up.Purpose, up.ConvID.Int64); err != nil {
		return up, false, err
	}
	h := sha256.New()
	path, err := s.assemble(up, h)
	if err != nil {
		return up, false, err
	}
	if !bytes.Equal(h.Sum(nil), up.Sha256) {
		return up, true, q.DeleteUpload(ctx, up.ID)
	}
	target := BlobID(up.BlobID)
	sum := sql.NullString{String: string(up.Sha256), Valid: true}
	have, err := q.GetBlobBySHA(ctx, sum)
	switch {
	case err == nil: // 已有相同内容（期间别人传完了）：用已有的，自己拼的这份随临时目录删除
		target = BlobID(have.ID)
	case errors.Is(err, sql.ErrNoRows):
		if err := s.disk.place(path, target); err != nil {
			return up, false, err
		}
		*placed = true
		if err := q.InsertBlob(ctx, db.InsertBlobParams{ID: up.BlobID, Sha256: sum, Size: up.Size, DekWrapped: up.DekWrapped,
			ThumbStatus: protocol.FileThumbNone, CreatedAt: s.now().UTC()}); err != nil {
			return up, false, err
		}
	default:
		return up, false, err
	}
	fileID, err := s.insertFile(ctx, q, target, up)
	if err != nil {
		return up, false, err
	}
	up.Status, up.FileID = protocol.UploadStatusCompleted, sql.NullInt64{Int64: fileID, Valid: true}
	return up, false, q.FinishUpload(ctx, db.FinishUploadParams{FileID: up.FileID, ID: up.ID})
}
