-- Uso por execução e limites mensais (ADR-018). usage_records não referencia
-- a conversa nem o agente: apagar qualquer um dos dois não apaga o consumo.

-- +goose Up
CREATE TABLE usage_records (
    run_id                TEXT PRIMARY KEY,
    owner                 TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    agent_id              TEXT    NOT NULL,
    model                 TEXT    NOT NULL DEFAULT '',
    status                TEXT    NOT NULL,
    input_tokens          INTEGER NOT NULL DEFAULT 0,
    output_tokens         INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    cost_usd              REAL    NOT NULL DEFAULT 0, -- estimativa a preço de lista
    finished_at           TEXT    NOT NULL
) STRICT;

CREATE INDEX usage_records_owner ON usage_records (owner, finished_at, agent_id, cost_usd);

INSERT INTO usage_records (run_id, owner, agent_id, model, status, input_tokens, output_tokens,
    cache_read_tokens, cache_creation_tokens, cost_usd, finished_at)
SELECT id, owner, agent_id, model, status, input_tokens, output_tokens,
    cache_read_tokens, cache_creation_tokens, cost_usd, finished_at
FROM runs WHERE finished_at <> '' AND owner IN (SELECT id FROM users);

CREATE TABLE budgets (
    owner       TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    agent_id    TEXT REFERENCES agents (id) ON DELETE CASCADE, -- NULL = total da pessoa
    monthly_usd REAL NOT NULL CHECK (monthly_usd >= 0),
    updated_at  TEXT NOT NULL
) STRICT;

CREATE UNIQUE INDEX budgets_scope ON budgets (owner, COALESCE(agent_id, ''));

-- +goose Down
DROP TABLE budgets;
DROP TABLE usage_records;
