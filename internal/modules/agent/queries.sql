-- name: GetThread :one
SELECT * FROM agent_threads WHERE tenant = ? AND id = ?;

-- name: ListThreads :many
SELECT * FROM agent_threads WHERE tenant = ? AND actor = ? ORDER BY updated_at DESC, id DESC LIMIT 50;

-- name: InsertThread :exec
INSERT INTO agent_threads (tenant, id, actor, kind, title, endpoint, status, version, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, 'idle', ?, ?, ?);

-- name: TouchThread :exec
UPDATE agent_threads SET version = ?, updated_at = ? WHERE tenant = ? AND id = ?;

-- name: SetThreadStatus :exec
UPDATE agent_threads SET status = ? WHERE tenant = ? AND id = ?;

-- name: SetThreadEndpoint :exec
UPDATE agent_threads SET endpoint = ? WHERE tenant = ? AND id = ?;

-- name: AddUsage :exec
UPDATE agent_threads SET tokens_in = tokens_in + ?, tokens_out = tokens_out + ? WHERE tenant = ? AND id = ?;

-- name: DeleteThread :exec
DELETE FROM agent_threads WHERE tenant = ? AND id = ?;

-- name: DeleteItems :exec
DELETE FROM agent_items WHERE tenant = ? AND thread_id = ?;

-- name: DeleteCalls :exec
DELETE FROM agent_calls WHERE tenant = ? AND thread_id = ?;

-- name: InsertItem :exec
INSERT INTO agent_items (tenant, thread_id, seq, kind, text, detail, created_at) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetItem :one
SELECT * FROM agent_items WHERE tenant = ? AND thread_id = ? AND seq = ?;

-- name: ListItems :many
SELECT * FROM agent_items WHERE tenant = ? AND thread_id = ? ORDER BY seq;

-- name: InsertCall :exec
INSERT INTO agent_calls (tenant, thread_id, id, item_seq, position, tool, args, state, via) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: SetCallState :exec
UPDATE agent_calls SET state = ? WHERE tenant = ? AND thread_id = ? AND id = ?;

-- name: SetCallResult :exec
UPDATE agent_calls SET state = ?, result = ? WHERE tenant = ? AND thread_id = ? AND id = ?;

-- name: GetCall :one
SELECT * FROM agent_calls WHERE tenant = ? AND thread_id = ? AND id = ?;

-- name: ListCalls :many
SELECT * FROM agent_calls WHERE tenant = ? AND thread_id = ? ORDER BY item_seq, position;

-- name: CountProposed :one
SELECT count(*) FROM agent_calls WHERE tenant = ? AND thread_id = ? AND state = 'proposed';

-- name: InsertKey :exec
INSERT INTO agent_keys (tenant, id, actor, name, hash, prefix, access, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteKey :exec
DELETE FROM agent_keys WHERE tenant = ? AND id = ?;

-- name: GetKey :one
SELECT * FROM agent_keys WHERE tenant = ? AND id = ?;

-- name: KeyByHash :one
SELECT * FROM agent_keys WHERE hash = ?;

-- name: ListKeys :many
SELECT * FROM agent_keys WHERE tenant = ? AND actor = ? ORDER BY created_at DESC;
