// Package platform reúne a infraestrutura compartilhada, sem regra de negócio.
// Subpacotes: config (env + flags, ADR-010), logging (slog com ids de
// contexto e redação), secret (tipo Secret que nunca vaza), db (SQLite WAL +
// goose, ADR-004). httpserver (servidor, middlewares, health). Previsto: ws.
package platform
