# ADR-009: Maestro, o agente manager — papel, ferramentas MCP e plano aprovado antes de executar

- **Status:** Proposta
- **Data:** 2026-12-08 (revisada no mesmo dia com os achados do spike `claudecli`)
- **Decisores:** Gabriel, amigo

## Contexto

Queremos uma porta de entrada em linguagem natural ("implemente o módulo X com testes e revisão") que decomponha o pedido em tarefas para outros agentes e skills. Um agente coordenador com muitas ferramentas é o maior risco do sistema: ele lê conteúdo não confiável (saídas de outros agentes, MCP) e pode disparar ações. Ele também consome a assinatura do dono.

## Opções consideradas

1. **Maestro com só as ferramentas MCP do Regente; plano estruturado aprovado por humano antes de executar**
   - Prós: menor privilégio. Toda tarefa passa por política, aprovação, auditoria e orçamento do Regente. O plano fica visível e editável antes de gastar assinatura.
   - Contras: mais um passo humano. Precisamos implementar o servidor MCP e o schema do plano.
2. **Maestro usando subagentes nativos do Claude Code (`--agents`)**
   - Prós: pronto para uso.
   - Contras: os subagentes rodam dentro do mesmo processo e da mesma permissão, sem passar pelo motor de política, pela caixa de aprovações ou pelo orçamento por agente. Também não respeitam "rodar no runner do dono".
3. **Maestro com ferramentas completas (Bash, Edit, rede) que também executa**
   - Contras: um único prompt injection compromete tudo. Viola o deny-by-default. Descartada.

## Decisão

**Opção 1.**

- **Ferramentas permitidas:** somente `mcp__regente__*`, nesta lista fechada:
  - `list_agents`, `list_skills`;
  - `propose_plan`;
  - `dispatch_task`, `get_task_status`;
  - `ask_human`, `summarize_run`.
- **Sem** Bash, Edit, Write, WebFetch ou qualquer outro servidor MCP. A restrição é garantida em **quatro camadas** (spike `claudecli`, rodadas 1 e 2, CLI 2.1.340):
  1. `--tools ""`: nenhuma ferramenta embutida (confirmado: `init.tools` sem embutidas).
  2. `--strict-mcp-config` + `mcp-config` só com o servidor do Regente. **Obrigatório**: sem ele, os conectores do claude.ai da conta do dono (e-mail, arquivos etc.) entram na sessão com as ferramentas deles.
  3. O servidor MCP do Regente **filtra o `tools/list` por run**: na sessão do Maestro, só as 7 ferramentas acima existem. `--disallowedTools` cobre qualquer outra que apareça (confirmado: remove a ferramenta da lista vista pelo modelo).
  4. `--permission-prompt-tool mcp__regente__permission_prompt` e **`--allowedTools` vazio**. O spike mostrou que `--allowedTools` **pula** o aprovador, então não é controle de segurança: toda chamada passa pelo `permission_prompt`, que consulta a política e audita.
- O Runner **aborta o run** se qualquer `system/init` (há um por turno) listar ferramenta ou servidor MCP fora do esperado.
- Sem memória automática e sem CLAUDE.md externo: `--restricted` e/ou `--settings '{"autoMemoryEnabled":false}'`, com workspace fora de repositórios alheios (ver `docs/spikes/claudecli.md` §10).
- **Ciclo:** entender → planejar (`propose_plan` com JSON validado por schema no servidor; plano inválido é rejeitado com erro legível) → **aprovação humana do plano** (card editável) → despachar → acompanhar → consolidar.
- **Nada roda antes da aprovação do plano.** `dispatch_task` recusa tarefas que não pertençam a um plano aprovado. A verificação fica **no servidor**, não no prompt.
- Cada tarefa roda **no runner do dono do agente** (ADR-002), com a política daquele agente.
- **Orçamento do plano:** teto de custo, de tempo e de tentativas. Ao atingir o teto, pausa e chama `ask_human`.
- Um plano aprovado vira workflow efêmero no motor do ADR-003 e pode ser salvo como workflow reutilizável.
- Saídas de tarefas voltam ao Maestro como **dados não confiáveis**: não podem ampliar o plano aprovado sem nova aprovação.

## Consequências

- (+) O Maestro comprometido por prompt injection só consegue propor planos, que ainda precisam de aprovação humana.
- (+) Auditoria completa: plano proposto, plano aprovado (com hash), cada despacho e cada resultado.
- (−) A restrição depende de flags do CLI que podem mudar entre versões. Por isso: golden files por versão, verificação do `init` em todo run e a camada 3 (filtro no próprio servidor), que não depende do CLI.
- (−) Combinação `--restricted` + `--mcp-config` + `--permission-prompt-tool` ainda não testada junta: validar no início da Fase 3.
- (−) Replanejamento é um novo plano e exige nova aprovação. Pode cansar; avaliar "aprovação de diferença pequena" no futuro, em outro ADR.
- Implementação na Fase 6.5. Este ADR só fixa as regras.
