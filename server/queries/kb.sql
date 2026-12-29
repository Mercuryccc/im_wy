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

-- name: GoneIndexJobs :many
-- 已经彻底删除、在回收站里的文件留下的状态。先查出来再删，不锁文件库。
SELECT j.entry_id FROM ai_index_jobs j
LEFT JOIN space_entries e ON e.id = j.entry_id
WHERE e.id IS NULL OR e.trash_id IS NOT NULL;

-- name: DeleteIndexJobs :exec
DELETE FROM ai_index_jobs WHERE entry_id IN (sqlc.slice(ids));

-- name: StaleIndexJobs :many
-- 对账：before 以前就有、状态却没跟上的文件：没有状态，状态是以前版本的，before 以前就开始排队、到现在还没有结果的。
SELECT e.id FROM space_entries e
LEFT JOIN ai_index_jobs j ON j.entry_id = e.id
WHERE e.is_dir = FALSE AND e.trash_id IS NULL AND e.updated_at < sqlc.arg(before) AND e.id > sqlc.arg(after_id)
  AND (j.entry_id IS NULL OR j.file_id <> e.file_id OR j.status = 'pending' AND j.queued_at < sqlc.arg(before))
ORDER BY e.id
LIMIT ?;

-- name: EntriesUnindexed :many
-- 目录下各级没有知识库状态的、上次没进去的文件，回收站里的不算：恢复目录还没做到、或者等着重试时移走的，移动时补上。列和 EntriesUnder 相同，
-- 按 ID 升序，从 after_id 之后取 n 条。
SELECT e.id, e.is_dir, e.space_id, e.path, e.name, e.file_id, e.updated_at, e.trash_id, e.rev,
       b.id AS blob_id, b.text_status, b.preview_status, t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM space_entries e
LEFT JOIN ai_index_jobs j ON j.entry_id = e.id AND j.file_id = e.file_id
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE e.space_id = ? AND e.path LIKE sqlc.arg(under) AND e.is_dir = FALSE AND e.id > sqlc.arg(after_id)
  AND (j.entry_id IS NULL OR j.status = 'failed') AND e.trash_id IS NULL
ORDER BY e.id
LIMIT ?;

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
SELECT j.entry_id, j.space_id, j.file_id, j.status, j.skip_reason, j.chunks, j.error, j.updated_at, e.name, s.kind
FROM ai_index_jobs j
JOIN space_entries e ON e.id = j.entry_id AND e.file_id = j.file_id
JOIN spaces s ON s.id = j.space_id
WHERE e.trash_id IS NULL AND (sqlc.arg(status) = '' OR j.status = sqlc.arg(status)) AND (sqlc.arg(space_id) = 0 OR j.space_id = sqlc.arg(space_id))
  AND (j.updated_at < sqlc.arg(cursor_at) OR (j.updated_at = sqlc.arg(cursor_at) AND j.entry_id < sqlc.arg(cursor_id)))
ORDER BY j.updated_at DESC, j.entry_id DESC
LIMIT ?;

-- name: FailedIndexJobs :many
SELECT j.entry_id, j.file_id FROM ai_index_jobs j
JOIN space_entries e ON e.id = j.entry_id AND e.file_id = j.file_id
WHERE j.status = 'failed' AND e.trash_id IS NULL
ORDER BY j.entry_id;

-- name: RetryBlobTexts :exec
-- 重试以前把没转成、没抽出来的退回到还没安排过；知识库任务看到时会补排。
UPDATE blobs b
JOIN files f ON f.blob_id = b.id
JOIN ai_index_jobs j ON j.file_id = f.id
SET b.text_status = 'none', b.preview_status = IF(b.preview_status IN ('failed', 'timeout'), NULL, b.preview_status)
WHERE j.entry_id IN (sqlc.slice(ids)) AND j.status = 'failed'
  AND (b.text_status = 'failed' OR b.text_status = 'none' AND b.preview_status IN ('failed', 'timeout'));

-- name: RetryIndexJobs :execrows
UPDATE ai_index_jobs SET status = 'pending', error = '', queued_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE entry_id IN (sqlc.slice(ids)) AND status = 'failed';

-- name: KBFileCount :one
SELECT COUNT(*) FROM space_entries WHERE is_dir = FALSE AND trash_id IS NULL;

-- name: LastKBRebuild :one
-- 最近一次重建知识库；imctl search reindex 也重建它。
SELECT status, started_at FROM job_runs WHERE kind IN ('ai_kb_rebuild', 'search_reindex') ORDER BY id DESC LIMIT 1;

-- name: KBFile :one
-- 文件记录所在的目录项、它现在的版本，和这个文件的知识库状态（还没排进队列时为空）。
SELECT e.id, e.file_id, j.status, j.skip_reason
FROM space_file_versions v
JOIN space_entries e ON e.id = v.entry_id
LEFT JOIN ai_index_jobs j ON j.entry_id = e.id AND j.file_id = v.file_id
WHERE v.file_id = ? AND e.trash_id IS NULL
LIMIT 1;
