# ADR-014: Runtime da Fase 3 — runner local do dono, chat sem ferramentas e processo isolado

- **Status:** Aceita (Gabriel, 2026-12-08; amigo: pendente)
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

A Fase 3 liga o Regente ao `claude -p`. A política e as aprovações (Fase 4) ainda não existem, e o Hub/Runner separado só chega na Fase 9. Mesmo assim, a regra 1 do projeto vale desde já: o pedido de uma pessoa nunca roda na assinatura de outra. O spike (rodadas 1–3, `docs/spikes/claudecli.md`) mostrou que conectores do claude.ai vazam sem `--strict-mcp-config`, que `--allowedTools` pula o aprovador e que `--permission-prompts none` é fail-closed.

## Opções consideradas

**Ferramentas antes da política**
1. **Chat sem ferramentas** (`--tools ""` + `--permission-prompts none`): nada com efeito colateral roda; qualquer pedido de permissão é negado.
2. Aprovador MCP mínimo agora: adianta Fases 4 e 6 e aumenta esta fase sem ganho funcional (negaria tudo).

**Onde o processo roda**
1. **Runner embutido no Hub, só para o dono configurado** (`REGENTE_RUNNER_USER`): agentes de outra pessoa ficam "runner indisponível" até a Fase 9.
2. Runner separado já: antecipa a Fase 9 inteira.

## Decisão

- Chat sem ferramentas na Fase 3. Ferramentas entram na Fase 4 com o aprovador MCP e a política.
- Runner embutido, restrito ao usuário configurado. O port `AgentExecutor` já é o contrato que o Runner remoto vai implementar.
- Invocação (validada no spike, §11): `claude -p --output-format stream-json --verbose --include-partial-messages --restricted --strict-mcp-config --mcp-config '{"mcpServers":{}}' --tools "" --permission-prompts none --settings '{"autoMemoryEnabled":false}' --model <m> [--effort <e>] [--max-turns <n>] [--resume <sid>]`, **prompt por stdin** (não aparece em `/proc/<pid>/cmdline`).
- Processo: argumentos em lista (`exec.CommandContext`), ambiente limpo (`HOME`, `PATH`, `LANG`, `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`), `cwd` em `<data-dir>/workspaces/<agente>` (fora de repositórios), grupo de processos próprio, cancelamento com SIGTERM e SIGKILL após 5 s, duração máxima por execução.
- O parser trata **todo** `system/init` e aborta a execução se aparecer servidor MCP ou ferramenta fora do que foi pedido.
- Executor `fake` determinístico para testes e para o front, sem consumir assinatura.

## Consequências

- (+) Nenhuma ação com efeito colateral é possível nesta fase; o risco fica no texto gerado.
- (+) A regra 1 é aplicada por configuração e testada.
- (−) Agentes ainda não "fazem" nada além de conversar até a Fase 4.
- (−) `--max-turns` é flag oculta: se sumir numa versão nova, a duração máxima do Regente continua valendo.
