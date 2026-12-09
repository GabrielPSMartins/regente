-- Cofre de segredos (ADR-013). Só ciphertext; o valor nunca é gravado em claro.
-- owner é o id do usuário dono (validado pela aplicação).

-- +goose Up
CREATE TABLE secrets (
    id         TEXT    PRIMARY KEY,
    owner      TEXT    NOT NULL,
    name       TEXT    NOT NULL,
    version    INTEGER NOT NULL CHECK (version > 0),
    nonce      BLOB    NOT NULL CHECK (length(nonce) = 12),
    ciphertext BLOB    NOT NULL,
    hint       TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL,
    UNIQUE (owner, name)
) STRICT;

-- +goose Down
DROP TABLE secrets;
