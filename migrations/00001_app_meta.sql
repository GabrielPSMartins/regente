-- Metadados da instalação (ex.: id da instalação, versão do schema esperada
-- pelo binário). Primeira migração: valida o pipeline goose de ponta a ponta.

-- +goose Up
CREATE TABLE app_meta (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

-- +goose Down
DROP TABLE app_meta;
