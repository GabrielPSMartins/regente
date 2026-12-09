-- Conversas 1:1 com agentes, mensagens e resumo de cada execução (ADR-016).
-- Deltas de texto não são gravados; só a mensagem final (ou parcial).

-- +goose Up
CREATE TABLE conversations (
    id         TEXT PRIMARY KEY,
    owner      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    agent_id   TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    title      TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '', -- para --resume
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

CREATE INDEX conversations_owner ON conversations (owner, updated_at);

CREATE TABLE messages (
    id              TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL,
    role            TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
    content         TEXT NOT NULL,
    run_id          TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'complete' CHECK (status IN ('complete', 'partial', 'failed')),
    created_at      TEXT NOT NULL,
    UNIQUE (conversation_id, seq)
) STRICT;

CREATE TABLE runs (
    id                    TEXT PRIMARY KEY,
    conversation_id       TEXT NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    agent_id              TEXT NOT NULL,
    owner                 TEXT NOT NULL,
    status                TEXT NOT NULL CHECK (status IN ('running', 'completed', 'cancelled', 'timeout', 'failed', 'interrupted')),
    error                 TEXT NOT NULL DEFAULT '',
    session_id            TEXT NOT NULL DEFAULT '',
    model                 TEXT NOT NULL DEFAULT '',
    cli_version           TEXT NOT NULL DEFAULT '',
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cost_usd              REAL    NOT NULL DEFAULT 0, -- estimativa a preço de lista
    num_turns             INTEGER NOT NULL DEFAULT 0,
    duration_ms           INTEGER NOT NULL DEFAULT 0,
    started_at            TEXT NOT NULL,
    finished_at           TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX runs_owner ON runs (owner, started_at);
CREATE INDEX runs_agent ON runs (agent_id, started_at);

-- +goose Down
DROP TABLE runs;
DROP TABLE messages;
DROP TABLE conversations;
