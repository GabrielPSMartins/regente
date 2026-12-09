-- Agentes (Fase 3). O workspace não é guardado: é sempre
-- <data-dir>/workspaces/<id>, calculado pelo runtime (ADR-014).

-- +goose Up
CREATE TABLE agents (
    id             TEXT    PRIMARY KEY,
    owner          TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name           TEXT    NOT NULL,
    description    TEXT    NOT NULL DEFAULT '',
    model          TEXT    NOT NULL,
    effort         TEXT    NOT NULL DEFAULT '',
    instructions   TEXT    NOT NULL DEFAULT '',
    max_turns      INTEGER NOT NULL CHECK (max_turns BETWEEN 1 AND 100),
    max_duration_s INTEGER NOT NULL CHECK (max_duration_s BETWEEN 60 AND 7200),
    created_at     TEXT    NOT NULL,
    updated_at     TEXT    NOT NULL,
    UNIQUE (owner, name)
) STRICT;

-- +goose Down
DROP TABLE agents;
