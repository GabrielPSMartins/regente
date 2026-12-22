-- Executor que abriu a sessão (uma sessão do fake não serve ao claude e
-- vice-versa) e índices usados pelas exclusões em cascata.

-- +goose Up
ALTER TABLE conversations ADD COLUMN session_executor TEXT NOT NULL DEFAULT '';
CREATE INDEX conversations_agent ON conversations (agent_id);
CREATE INDEX runs_conversation ON runs (conversation_id);

-- +goose Down
DROP INDEX runs_conversation;
DROP INDEX conversations_agent;
ALTER TABLE conversations DROP COLUMN session_executor;
