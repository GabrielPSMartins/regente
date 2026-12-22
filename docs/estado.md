# Onde estamos

Atualizado ao fim de cada etapa. O histórico detalhado está nos commits e as decisões nas [ADRs](adr/README.md).

**Última atualização:** 2026-12-22 · **Fase atual:** 3 (runtime de agentes)

## Pronto

- Fases 0, 1 e 2 completas.
- Fase 3: cadastro de agentes, serviço de execuções, executor `claude -p`, conversas persistidas, WebSocket `/ws`, limites de execuções simultâneas, turnos e duração.
- Teste de ponta a ponta com o executor `fake` (`cmd/regente/conversations_e2e_test.go`): criar agente, enviar mensagem, receber o streaming, retomar a sessão e cancelar no meio.

## Falta na Fase 3

- `budget`: consulta de uso por execução, agente e pessoa, e limites.
- Teste manual com o `claude` real pelo servidor (consome assinatura: pedir antes).

## Próximas fases

4. Política (allow/ask/deny) e aprovações · 5. Interface web · 6. MCP e Maestro · 7 a 10. Skills, workflows, multiplayer, hardening.

## Pendências conhecidas

- Sem política ainda, o executor real recusa qualquer ferramenta que precise de permissão (fail-closed).
