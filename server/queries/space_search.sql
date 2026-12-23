-- 文件库的文件写进搜索索引（server/internal/search）。每个文件一份文档，内容是当前版本的；回收站里的也在，标记出来。

-- name: EntriesToIndex :many
-- 这些目录项（目录和文件）和文件当前版本的正文；彻底删除了的没有。
SELECT e.id, e.is_dir, e.space_id, e.path, e.name, e.file_id, e.updated_at, e.trash_id, e.rev,
       t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM space_entries e
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE e.id IN (sqlc.slice(ids));

-- name: EntriesUnder :many
-- 目录下各级的文件，路径符合 under。按 ID 升序，从 after_id 之后取 n 条。
SELECT e.id, e.is_dir, e.space_id, e.path, e.name, e.file_id, e.updated_at, e.trash_id, e.rev,
       t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM space_entries e
LEFT JOIN files f ON f.id = e.file_id
LEFT JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE e.space_id = ? AND e.path LIKE sqlc.arg(under) AND e.is_dir = FALSE AND e.id > sqlc.arg(after_id)
ORDER BY e.id
LIMIT ?;
