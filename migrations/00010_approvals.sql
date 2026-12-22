-- Fila de aprovações humanas (ADR-020). input é a entrada completa da
-- ferramenta; remember_scope NULL = a ação não pode virar regra.

-- +goose Up
CREATE TABLE approvals (
    id             TEXT PRIMARY KEY,
    owner          TEXT NOT NULL REFERENCES users (id),
    agent_id       TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    run_id         TEXT NOT NULL,
    tool           TEXT NOT NULL,
    input          TEXT NOT NULL,
    reason         TEXT NOT NULL,
    remember_scope TEXT,
    status         TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'denied', 'expired', 'cancelled')),
    created_at     TEXT NOT NULL,
    expires_at     TEXT NOT NULL,
    decided_at     TEXT
) STRICT;

CREATE INDEX approvals_owner ON approvals (owner, created_at DESC);
CREATE INDEX approvals_pending ON approvals (owner) WHERE status = 'pending';
CREATE INDEX approvals_agent ON approvals (agent_id);

-- +goose Down
DROP TABLE approvals;
