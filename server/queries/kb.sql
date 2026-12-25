-- AI 知识库的索引状态（internal/search/kb.go）。

-- name: QueueIndexJobs :exec
-- 改文件库的事务里：这些目录项里新建的文件、换了版本的文件记为排队中，其余不变。
INSERT INTO ai_index_jobs (entry_id, space_id, file_id, version, status, queued_at, updated_at)
SELECT e.id, e.space_id, e.file_id, 2 * e.rev + 1, 'pending', CAST(sqlc.arg(now) AS DATETIME(3)), CAST(sqlc.arg(now) AS DATETIME(3)) FROM space_entries e
WHERE e.id IN (sqlc.slice(ids)) AND e.is_dir = FALSE AND e.trash_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM ai_index_jobs j WHERE j.entry_id = e.id AND j.file_id = e.file_id)
ON DUPLICATE KEY UPDATE space_id = VALUES(space_id), file_id = VALUES(file_id), version = VALUES(version), status = 'pending', skip_reason = '',
  chunks = 0, error = '', queued_at = VALUES(queued_at), updated_at = VALUES(updated_at);

-- name: SaveIndexJob :exec
-- 比已有的旧的不写。updated_at、queued_at 要在 status 之前算，它们看的是原来的状态。
INSERT INTO ai_index_jobs (entry_id, space_id, file_id, version, status, skip_reason, chunks, error, queued_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
  queued_at = IF(VALUES(version) >= version AND VALUES(status) = 'pending' AND status <> 'pending', VALUES(queued_at), queued_at),
  updated_at = IF(VALUES(version) >= version AND (VALUES(status) <> status OR VALUES(file_id) <> file_id), VALUES(updated_at), updated_at),
  space_id = IF(VALUES(version) >= version, VALUES(space_id), space_id),
  file_id = IF(VALUES(version) >= version, VALUES(file_id), file_id),
  status = IF(VALUES(version) >= version, VALUES(status), status),
  skip_reason = IF(VALUES(version) >= version, VALUES(skip_reason), skip_reason),
  chunks = IF(VALUES(version) >= version, VALUES(chunks), chunks),
  error = IF(VALUES(version) >= version, VALUES(error), error),
  version = GREATEST(version, VALUES(version));

-- name: DeleteIndexJob :exec
DELETE FROM ai_index_jobs WHERE entry_id = ?;

-- name: BlobInSpaces :one
-- 这个 blob 是不是文件库里的文件（聊天文件不进知识库）。
SELECT EXISTS (SELECT 1 FROM files WHERE files.blob_id = ? AND files.purpose = 'space') AS found;

-- name: KBDays :many
-- 对账：每天（UTC，按最后修改时间）应当进知识库的文件数，不含回收站里的。
SELECT DATE(e.updated_at) AS day, COUNT(*) AS total
FROM space_entries e
JOIN files f ON f.id = e.file_id
JOIN blobs b ON b.id = f.blob_id
WHERE e.is_dir = FALSE AND e.trash_id IS NULL AND b.text_blob_id IS NOT NULL AND e.updated_at < sqlc.arg(to_time)
GROUP BY day;

-- name: KBStates :many
SELECT e.id, e.updated_at, e.rev
FROM space_entries e
JOIN files f ON f.id = e.file_id
JOIN blobs b ON b.id = f.blob_id
WHERE e.is_dir = FALSE AND e.trash_id IS NULL AND b.text_blob_id IS NOT NULL
  AND e.updated_at >= sqlc.arg(from_time) AND e.updated_at < sqlc.arg(to_time);

-- name: IndexStates :many
-- 这些文件当前版本的状态。
SELECT j.entry_id, j.status FROM ai_index_jobs j
JOIN space_entries e ON e.id = j.entry_id AND e.file_id = j.file_id
WHERE j.entry_id IN (sqlc.slice(ids));

-- name: IndexJobCounts :many
-- 各状态的文件数。回收站里的、刚换掉的版本不算（正等着删除或更新）。
SELECT j.status, COUNT(*) AS n, CAST(SUM(j.chunks) AS SIGNED) AS chunks, CAST(MIN(j.queued_at) AS DATETIME(3)) AS oldest
FROM ai_index_jobs j
JOIN space_entries e ON e.id = j.entry_id AND e.file_id = j.file_id
WHERE e.trash_id IS NULL
GROUP BY j.status;

-- name: PageIndexJobs :many
-- 从新到旧；status 为空、space_id 为 0 表示全部。
SELECT j.entry_id, j.space_id, j.file_id, j.status, j.skip_reason, j.chunks, j.error, j.updated_at, e.name
FROM ai_index_jobs j
JOIN space_entries e ON e.id = j.entry_id AND e.file_id = j.file_id
WHERE e.trash_id IS NULL AND (sqlc.arg(status) = '' OR j.status = sqlc.arg(status)) AND (sqlc.arg(space_id) = 0 OR j.space_id = sqlc.arg(space_id))
  AND (j.updated_at < sqlc.arg(cursor_at) OR (j.updated_at = sqlc.arg(cursor_at) AND j.entry_id < sqlc.arg(cursor_id)))
ORDER BY j.updated_at DESC, j.entry_id DESC
LIMIT ?;

-- name: LastKBRebuild :one
-- 最近一次重建知识库；imctl search reindex 也重建它。
SELECT status, started_at FROM job_runs WHERE kind IN ('ai_kb_rebuild', 'search_reindex') ORDER BY id DESC LIMIT 1;
