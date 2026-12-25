-- 文件库的文件写进搜索索引（server/internal/search）。每个文件一份文档，内容是当前版本的；回收站里的也在，标记出来。

-- name: EntriesToIndex :many
-- 这些目录项（目录和文件）和文件当前版本的正文；彻底删除了的没有。
SELECT e.id, e.is_dir, e.space_id, e.path, e.name, e.file_id, e.updated_at, e.trash_id, e.rev,
       b.id AS blob_id, b.size AS blob_size, b.text_status, b.preview_status, t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM space_entries e
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE e.id IN (sqlc.slice(ids));

-- name: EntriesUnder :many
-- 目录下各级的文件，路径符合 under。按 ID 升序，从 after_id 之后取 n 条。
SELECT e.id, e.is_dir, e.space_id, e.path, e.name, e.file_id, e.updated_at, e.trash_id, e.rev,
       b.id AS blob_id, b.size AS blob_size, b.text_status, b.preview_status, t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM space_entries e
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE e.space_id = ? AND e.path LIKE sqlc.arg(under) AND e.is_dir = FALSE AND e.id > sqlc.arg(after_id)
ORDER BY e.id
LIMIT ?;

-- name: EntriesByBlob :many
-- 当前版本是这个 blob 的文件：正文抽取好以后更新索引。
SELECT e.id, e.is_dir, e.space_id, e.path, e.name, e.file_id, e.updated_at, e.trash_id, e.rev,
       b.id AS blob_id, b.size AS blob_size, b.text_status, b.preview_status, t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM files bf
JOIN space_file_versions v ON v.file_id = bf.id
JOIN space_entries e ON e.id = v.entry_id AND e.file_id = bf.id
LEFT JOIN blobs b ON b.id = bf.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE bf.blob_id = sqlc.arg(blob_id) AND bf.purpose = 'space' AND e.id > sqlc.arg(after_id)
ORDER BY e.id
LIMIT ?;

-- name: EntriesToReindex :many
-- 重建索引时按 ID 顺序读全部文件，从 after_id 之后取 n 条。
SELECT e.id, e.is_dir, e.space_id, e.path, e.name, e.file_id, e.updated_at, e.trash_id, e.rev,
       b.id AS blob_id, b.size AS blob_size, b.text_status, b.preview_status, t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM space_entries e
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE e.id > sqlc.arg(after_id) AND e.is_dir = FALSE
ORDER BY e.id
LIMIT ?;

-- name: EntryDays :many
-- 对账：每天（UTC，按最后修改时间）应当进搜索索引的文件数，其中在回收站里的、有正文的各几个。
SELECT DATE(e.updated_at) AS day, COUNT(*) AS total, COUNT(e.trash_id) AS trashed, COUNT(b.text_blob_id) AS with_text
FROM space_entries e
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
WHERE e.is_dir = FALSE AND e.updated_at < sqlc.arg(to_time)
GROUP BY day;

-- name: EntryStates :many
-- 对账：最后修改时间在这段时间里的文件、修订号和有没有正文。
SELECT e.id, e.updated_at, e.rev, b.text_blob_id
FROM space_entries e
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
WHERE e.is_dir = FALSE AND e.updated_at >= sqlc.arg(from_time) AND e.updated_at < sqlc.arg(to_time);
