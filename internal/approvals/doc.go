// Package approvals mantém a fila de pedidos de aprovação humana. Quem pede
// (a execução de um agente) fica bloqueado até a pessoa decidir; expirar,
// cancelar ou falhar nega a ação (ADR-020). Ports: Repository, Rules.
package approvals
