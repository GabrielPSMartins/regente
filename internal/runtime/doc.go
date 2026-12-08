// Package runtime controla o ciclo de vida das execuções de agentes:
// iniciar, transmitir eventos de domínio, cancelar e retomar. Port
// principal: AgentExecutor. Os adapters ficam nos subpacotes claudecli,
// anthropicapi e fake.
package runtime
