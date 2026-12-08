// Package claudecli é o adapter de AgentExecutor que invoca o CLI oficial
// claude -p já autenticado na máquina do dono do agente e converte
// stream-json em eventos de domínio. Nunca lê nem manipula credenciais do
// Claude Code.
package claudecli
