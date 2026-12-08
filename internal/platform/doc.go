// Package platform reúne a infraestrutura compartilhada, sem regra de negócio.
// Subpacotes: config (env + flags, ADR-010), logging (slog com ids de
// contexto e redação), secret (tipo Secret que nunca vaza), db (SQLite WAL +
// goose, ADR-004). Previstos: httpserver e ws.
package platform
