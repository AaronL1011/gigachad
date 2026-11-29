-- Read model for the agent battery: conversations, their transcripts and tool
-- calls, and connection keys. Rebuilt from the event log at any time.
CREATE TABLE agent_threads (
    tenant     TEXT    NOT NULL,
    id         TEXT    NOT NULL,
    actor      TEXT    NOT NULL, -- whose conversation it is (it's private to them)
    kind       TEXT    NOT NULL, -- chat | connection
    title      TEXT    NOT NULL,
    endpoint   TEXT    NOT NULL DEFAULT '',
    status     TEXT    NOT NULL, -- idle | running | waiting | failed
    version    INTEGER NOT NULL, -- log sequence of the thread's last event
    tokens_in  INTEGER NOT NULL DEFAULT 0,
    tokens_out INTEGER NOT NULL DEFAULT 0,
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL,
    PRIMARY KEY (tenant, id)
) STRICT, WITHOUT ROWID;

CREATE INDEX agent_threads_by_actor ON agent_threads (tenant, actor, updated_at);

-- One row per message: what was asked, what the model said, and notes such as
-- "stopped" or a failure.
CREATE TABLE agent_items (
    tenant     TEXT    NOT NULL,
    thread_id  TEXT    NOT NULL,
    seq        INTEGER NOT NULL,
    kind       TEXT    NOT NULL, -- ask | reply | note
    text       TEXT    NOT NULL,
    detail     TEXT    NOT NULL DEFAULT '', -- reply: the model; note: the end status
    created_at TEXT    NOT NULL,
    PRIMARY KEY (tenant, thread_id, seq)
) STRICT, WITHOUT ROWID;

-- Tool calls, from a reply (item_seq) or proposed by a connected agent.
CREATE TABLE agent_calls (
    tenant     TEXT    NOT NULL,
    thread_id  TEXT    NOT NULL,
    id         TEXT    NOT NULL,
    item_seq   INTEGER NOT NULL,
    position   INTEGER NOT NULL,
    tool       TEXT    NOT NULL,
    args       TEXT    NOT NULL,
    state      TEXT    NOT NULL, -- pending | proposed | approved | declined | done | failed
    result     TEXT    NOT NULL DEFAULT '',
    via        TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (tenant, thread_id, id)
) STRICT, WITHOUT ROWID;

CREATE TABLE agent_keys (
    tenant     TEXT NOT NULL,
    id         TEXT NOT NULL,
    actor      TEXT NOT NULL,
    name       TEXT NOT NULL,
    hash       TEXT NOT NULL,
    prefix     TEXT NOT NULL,
    access     TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (tenant, id)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX agent_keys_by_hash ON agent_keys (hash);
