-- Routines: instructions the assistant follows on a schedule, unattended,
-- proposing every change for its owner to decide.
CREATE TABLE agent_routines (
    tenant       TEXT    NOT NULL,
    id           TEXT    NOT NULL,
    actor        TEXT    NOT NULL, -- whose it is (it acts as them, and is private to them)
    name         TEXT    NOT NULL,
    instructions TEXT    NOT NULL,
    schedule     TEXT    NOT NULL, -- cron
    zone         TEXT    NOT NULL DEFAULT '',
    version      INTEGER NOT NULL,
    last_thread  TEXT    NOT NULL DEFAULT '', -- its latest run
    last_run     TEXT    NOT NULL DEFAULT '',
    created_at   TEXT    NOT NULL,
    PRIMARY KEY (tenant, id)
) STRICT, WITHOUT ROWID;

CREATE INDEX agent_routines_by_actor ON agent_routines (tenant, actor, created_at);

ALTER TABLE agent_threads ADD COLUMN routine TEXT NOT NULL DEFAULT '';
