-- Auditoria append-only com cadeia HMAC-SHA256 (ADR-012).
-- seq é atribuído pela aplicação (último + 1) dentro de uma transação exclusiva.

-- +goose Up
CREATE TABLE audit_events (
    seq           INTEGER PRIMARY KEY CHECK (seq > 0),
    ts            TEXT    NOT NULL,
    actor         TEXT    NOT NULL,
    action        TEXT    NOT NULL,
    target        TEXT    NOT NULL DEFAULT '',
    outcome       TEXT    NOT NULL CHECK (outcome IN ('success', 'failure', 'denied')),
    request_id    TEXT    NOT NULL DEFAULT '',
    details       TEXT    NOT NULL DEFAULT '{}',
    chain_version INTEGER NOT NULL,
    prev_hash     BLOB    NOT NULL CHECK (length(prev_hash) = 32),
    hash          BLOB    NOT NULL CHECK (length(hash) = 32)
) STRICT;

CREATE INDEX audit_events_action ON audit_events (action, seq);
CREATE INDEX audit_events_actor  ON audit_events (actor, seq);

-- Defesa adicional: o banco recusa alterar ou apagar eventos. A integridade
-- de verdade vem do HMAC (quem tem o arquivo pode remover estes triggers).
-- +goose StatementBegin
CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
BEGIN
    SELECT RAISE(ABORT, 'audit_events é append-only');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER audit_events_no_delete BEFORE DELETE ON audit_events
BEGIN
    SELECT RAISE(ABORT, 'audit_events é append-only');
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE audit_events;
