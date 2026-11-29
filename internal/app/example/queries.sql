-- name: ListNotes :many
SELECT id, title, done, rank, version FROM example_notes
WHERE tenant = ? ORDER BY rank, id;

-- name: GetNote :one
SELECT id, title, done, rank, version FROM example_notes
WHERE tenant = ? AND id = ?;

-- name: ListDoneNotes :many
SELECT id, version FROM example_notes
WHERE tenant = ? AND done = 1 ORDER BY id;

-- name: LastRank :one
SELECT CAST(coalesce(max(rank), '') AS TEXT) FROM example_notes WHERE tenant = ?;

-- name: FirstRankExcept :one
SELECT CAST(coalesce(min(rank), '') AS TEXT) FROM example_notes WHERE tenant = ? AND id != ?;

-- name: RankAfterExcept :one
-- The next rank above the given one, ignoring the note being moved.
SELECT CAST(coalesce(min(rank), '') AS TEXT) FROM example_notes
WHERE tenant = ? AND rank > ? AND id != ?;

-- name: SearchNotes :many
SELECT id, title FROM example_notes
WHERE tenant = ? AND instr(lower(title), lower(sqlc.arg(query))) > 0 ORDER BY rank, id LIMIT 8;

-- name: InsertNote :exec
INSERT INTO example_notes (tenant, id, title, done, rank, version, created_at, updated_at)
VALUES (?, ?, ?, 0, ?, ?, ?, ?);

-- name: RenameNote :exec
UPDATE example_notes SET title = ?, version = ?, updated_at = ?
WHERE tenant = ? AND id = ?;

-- name: SetNoteDone :exec
UPDATE example_notes SET done = ?, version = ?, updated_at = ?
WHERE tenant = ? AND id = ?;

-- name: SetNoteRank :exec
UPDATE example_notes SET rank = ?, version = ?, updated_at = ?
WHERE tenant = ? AND id = ?;

-- name: DeleteNote :exec
DELETE FROM example_notes WHERE tenant = ? AND id = ?;
