-- 文件库里的文件和历史版本（server/internal/space）。

-- name: EntryOfFile :one
-- 文件记录登记在哪个目录项下，含历史版本。
SELECT entry_id FROM space_file_versions WHERE file_id = ?;
