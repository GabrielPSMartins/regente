-- Política por agente (ADR-019). Agente sem linha em agent_policies usa "ask".

-- +goose Up
CREATE TABLE agent_policies (
    agent_id   TEXT PRIMARY KEY REFERENCES agents (id) ON DELETE CASCADE,
    level      TEXT NOT NULL CHECK (level IN ('ask', 'workspace')),
    updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE policy_rules (
    id         TEXT PRIMARY KEY,
    agent_id   TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    tool       TEXT NOT NULL,
    scope      TEXT NOT NULL DEFAULT '',
    decision   TEXT NOT NULL CHECK (decision IN ('allow', 'ask', 'deny')),
    created_at TEXT NOT NULL,
    UNIQUE (agent_id, tool, scope)
) STRICT;

-- +goose Down
DROP TABLE policy_rules;
DROP TABLE agent_policies;
