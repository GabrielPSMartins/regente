-- Ferramentas do CLI liberadas para o agente, separadas por vírgula (ADR-021).
-- Vazio = só conversa, como antes.

-- +goose Up
ALTER TABLE agents ADD COLUMN tools TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE agents DROP COLUMN tools;
