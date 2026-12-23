-- 文件库里的文件和历史版本（server/internal/space）。

-- name: EntryOfFile :one
-- 文件记录登记在哪个目录项下，含历史版本。
SELECT entry_id FROM space_file_versions WHERE file_id = ?;

-- name: SpaceEntryOfFile :one
-- 文件记录登记在哪个空间的哪个目录项下，含历史版本。
SELECT e.id, e.space_id FROM space_file_versions v JOIN space_entries e ON e.id = v.entry_id WHERE v.file_id = ?;

-- name: InsertSpaceVersion :exec
INSERT INTO space_file_versions (entry_id, version, file_id, size, created_by, created_at, restored_from)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: SetSpaceEntryFile :exec
-- 目录项指向新的当前版本。
UPDATE space_entries SET file_id = ?, version = ?, size = ?, updated_by = ?, updated_at = ?, rev = rev + 1 WHERE id = ?;

-- name: OldSpaceVersions :many
-- 版本号不大于 version 的版本：超过保留个数、要删除的。
SELECT version, file_id, size FROM space_file_versions WHERE entry_id = ? AND version <= ?;

-- name: DeleteOldSpaceVersions :exec
DELETE FROM space_file_versions WHERE entry_id = ? AND version <= ?;

-- name: AddSpaceUsed :exec
UPDATE spaces SET used_bytes = used_bytes + ? WHERE id = ?;

-- name: DeleteSpaceFiles :exec
-- 删除文件库的文件记录；没有别的记录引用的 blob 由保留期清理回收。
DELETE FROM files WHERE id IN (sqlc.slice(ids)) AND purpose = 'space';

-- name: SpaceVersions :many
SELECT v.version, v.file_id, v.size, v.created_by, v.created_at, v.restored_from, f.name, f.mime
FROM space_file_versions v
JOIN files f ON f.id = v.file_id
WHERE v.entry_id = ?
ORDER BY v.version DESC;

-- name: GetSpaceVersion :one
SELECT file_id, size FROM space_file_versions WHERE entry_id = ? AND version = ?;
