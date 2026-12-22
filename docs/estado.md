# Onde estamos

Atualizado ao fim de cada etapa. O histórico detalhado está nos commits e as decisões nas [ADRs](adr/README.md).

**Última atualização:** 2026-12-22 · **Fase atual:** 4 (política e aprovações)

## Pronto

- Fases 0, 1 e 2 completas.
- Fase 3: cadastro de agentes, serviço de execuções, executor `claude -p`, conversas persistidas, WebSocket `/ws`, limites de execuções simultâneas, turnos e duração, registro de uso e limites mensais (`budget`).
- Teste de ponta a ponta com o executor `fake` (`cmd/regente/conversations_e2e_test.go`): criar agente, enviar mensagem, receber o streaming, retomar a sessão, cancelar no meio e bater no limite de uso.

- Fase 4: motor de política por agente, com regras, travas fixas e simulador (`internal/policy`). **Ainda não decide nada em execução real.**
- Fase 4: fila de aprovações (`internal/approvals`): prazo de 5 min, aprovar uma vez ou lembrar a regra. **Ainda não recebe pedidos de execuções reais.**

## Falta na Fase 4

- Aprovação da [ADR-020](adr/ADR-020-fila-de-aprovacoes.md) (hoje Proposta).
- Servidor MCP mínimo com `permission_prompt` e ferramentas ligadas ao executor. O spike com o `claude` real validou o caminho ([relatório, §12](spikes/claudecli.md)): o executor precisa mandar `permissions.ask` para cada ferramenta, senão leituras não passam pela política.

## Falta na Fase 3

- Teste manual com o `claude` real pelo servidor (consome assinatura: pedir antes).

## Situação das branches

| Branch | Validação | PR |
|---|---|---|
| `feat/fase-3-conversations` (83461dd) | aprovada em testes, segurança e desempenho | a abrir para `development` |
| `feat/fase-3-budget` (d359201, sai da anterior) | aprovada em testes, segurança e desempenho | depois da anterior |
| `feat/fase-4-policy` (sai da anterior) | aprovada em 1c964bf; os ajustes finais sugeridos na validação só passaram pelos testes | depois da anterior |
| `spike/fase-4-permission-prompt` (sai da anterior) | só documentação, golden files e scripts de spike; ainda sem validador | depois da anterior |
| `feat/fase-4-approvals` (sai da anterior) | em validação | depois da anterior |

Os PRs dependem do `gh` (GitHub CLI) instalado e logado. Depois do último merge: subagente **qa** na `development` e, se aprovar, PR para a `main`.

## Próximas fases

5. Interface web · 6. MCP e Maestro · 7 a 10. Skills, workflows, multiplayer, hardening.

## Pendências conhecidas

- O uso é gravado por execução, mas a API só o mostra somado por agente e por mês.
- Sem política ainda, o executor real recusa qualquer ferramenta que precise de permissão (fail-closed).
- WebSocket: uma rajada de mais de ~256 eventos sem pausa pode desconectar um cliente saudável (o ritmo real do modelo fica bem abaixo). Se aparecer, agrupar os deltas.
- `GET /api/conversations/{id}` limita o número de mensagens (500), não o tamanho: conversas com mensagens enormes geram respostas grandes. A UI deve paginar com `limit`.
- Apagar um agente no mesmo instante em que uma mensagem é enviada a ele pode responder 500 no envio (a execução é cancelada). Resolver reservando o agente durante a exclusão.
