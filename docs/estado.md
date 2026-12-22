# Onde estamos

Atualizado ao fim de cada etapa. O histórico detalhado está nos commits e as decisões nas [ADRs](adr/README.md).

**Última atualização:** 2026-12-22 · **Fase atual:** 4 (política e aprovações)

## Para retomar

A Fase 4 está implementada e validada, mas nenhuma branch foi mesclada. Nesta ordem:

1. Instalar e logar o `gh`: `sudo snap install gh`, depois `gh auth login`.
2. Decidir as ADRs [020](adr/ADR-020-fila-de-aprovacoes.md) e [021](adr/ADR-021-ferramentas-no-executor.md).
3. Abrir e aceitar os PRs para `development` na ordem da tabela de branches abaixo, com o CI verde em cada um.
4. Rodar o subagente **qa** na `development`; se aprovar, PR para a `main`.
5. Começar a Fase 5 (interface web): `web/` com Vite, React, TypeScript e Tailwind, com os tokens do Figma. Primeira tela: login.

Testes com o `claude` real consomem assinatura: pedir autorização de novo antes.

## Pronto

- Fases 0, 1 e 2 completas.
- Fase 3: cadastro de agentes, serviço de execuções, executor `claude -p`, conversas persistidas, WebSocket `/ws`, limites de execuções simultâneas, turnos e duração, registro de uso e limites mensais (`budget`).
- Teste de ponta a ponta com o executor `fake` (`cmd/regente/conversations_e2e_test.go`): criar agente, enviar mensagem, receber o streaming, retomar a sessão, cancelar no meio e bater no limite de uso.

- Fase 4: motor de política por agente, com regras, travas fixas e simulador (`internal/policy`).
- Fase 4: fila de aprovações (`internal/approvals`): prazo de 5 min, aprovar uma vez ou lembrar a regra.
- Fase 4: ferramentas ligadas ao executor (`tools` por agente, `regente mcp permission`), cada chamada decidida pelo Hub.

## Falta na Fase 4

- Aprovação da [ADR-020](adr/ADR-020-fila-de-aprovacoes.md) e da [ADR-021](adr/ADR-021-ferramentas-no-executor.md) (hoje Propostas).

## Falta na Fase 3

- Nada. O servidor inteiro foi testado com o `claude` real em 22/12/2026 (`TestIntegrationToolApproval`, 1 chamada por execução; consome assinatura: pedir antes).

## Situação das branches

| Branch | Validação | PR |
|---|---|---|
| `feat/fase-3-conversations` (83461dd) | aprovada em testes, segurança e desempenho | a abrir para `development` |
| `feat/fase-3-budget` (d359201, sai da anterior) | aprovada em testes, segurança e desempenho | depois da anterior |
| `feat/fase-4-policy` (sai da anterior) | aprovada em 1c964bf; os ajustes finais sugeridos na validação só passaram pelos testes | depois da anterior |
| `spike/fase-4-permission-prompt` (sai da anterior) | só documentação, golden files e scripts de spike; ainda sem validador | depois da anterior |
| `feat/fase-4-approvals` (8479186, sai da anterior) | aprovada em testes, segurança e desempenho | depois da anterior |
| `feat/fase-4-tools` (sai da anterior) | aprovada em d56cfa9 na 2ª rodada; o último ajuste (encerrar CLI que ignora SIGTERM) só passou pelos testes | depois da anterior |

Os PRs dependem do `gh` (GitHub CLI) instalado e logado. Depois do último merge: subagente **qa** na `development` e, se aprovar, PR para a `main`.

## Próximas fases

5. Interface web · 6. MCP e Maestro · 7 a 10. Skills, workflows, multiplayer, hardening.

## Pendências conhecidas

- O uso é gravado por execução, mas a API só o mostra somado por agente e por mês.
- Um comando aprovado roda com o usuário do sistema, sem container (ADR-021).
- WebSocket: uma rajada de mais de ~256 eventos sem pausa pode desconectar um cliente saudável (o ritmo real do modelo fica bem abaixo). Se aparecer, agrupar os deltas.
- `GET /api/conversations/{id}` limita o número de mensagens (500), não o tamanho: conversas com mensagens enormes geram respostas grandes. A UI deve paginar com `limit`.
- Apagar um agente no mesmo instante em que uma mensagem é enviada a ele pode responder 500 no envio (a execução é cancelada). Resolver reservando o agente durante a exclusão.
- Executor: uma linha escrita no stdout por um neto depois do `result` marca a execução como falha, e um leitor muito lento pode perder o fim da saída após o CLI sair.
- Política: negar escrita dentro de repositórios git "bare" que já existam no workspace (ADR-021).
