-- name: ListNotes :many
SELECT id, title, done, version FROM example_notes
WHERE tenant = ? ORDER BY id;

-- name: GetNote :one
SELECT id, title, done, version FROM example_notes
WHERE tenant = ? AND id = ?;

-- name: ListDoneNotes :many
SELECT id, version FROM example_notes
WHERE tenant = ? AND done = 1 ORDER BY id;

-- name: InsertNote :exec
INSERT INTO example_notes (tenant, id, title, done, version, created_at, updated_at)
VALUES (?, ?, ?, 0, ?, ?, ?);

-- name: RenameNote :exec
UPDATE example_notes SET title = ?, version = ?, updated_at = ?
WHERE tenant = ? AND id = ?;

-- name: SetNoteDone :exec
UPDATE example_notes SET done = ?, version = ?, updated_at = ?
WHERE tenant = ? AND id = ?;

-- name: DeleteNote :exec
DELETE FROM example_notes WHERE tenant = ? AND id = ?;
