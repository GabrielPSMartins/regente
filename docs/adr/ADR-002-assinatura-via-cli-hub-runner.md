# ADR-002: Uso da assinatura Claude via CLI oficial, arquitetura Hub/Runner, sem manipular tokens

- **Status:** Proposta
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

Cada um de nós tem uma assinatura Claude e quer que os agentes do Regente a usem, em vez de pagar API por uso. As regras da Anthropic sobre isso mudaram várias vezes em 2026. Fontes oficiais **consultadas em 08/12/2026**:

1. **Legal and compliance (Claude Code)**: https://code.claude.com/docs/en/legal-and-compliance (página sem data de atualização)
   - A Anthropic não permite que terceiros ofereçam login do Claude.ai em seus apps nem que "route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users".
   - Desenvolvedores "may not collect, store, or intermediate Claude.ai credentials or session tokens". O login "must complete through Anthropic's own flow".
   - Os limites de Pro/Max/Ultra "assume ordinary, individual usage of Claude Code and the Agent SDK".
   - "The Claude Code binary must not be modified" e não se pode remover ou desabilitar métodos de autenticação embutidos.
   - As regras "do not prevent an end user from signing in to the unmodified Claude Code binary with their own Claude subscription".
   - Marca: dá para dizer que o produto usa Claude Code, mas não usar "Claude Code" ou "Anthropic" no nome ou logo do produto.
2. **Use Claude Agent SDK with your Claude plan (central de ajuda)**: https://support.claude.com/en/articles/15036540-use-claude-agent-sdk-with-your-claude-plan (data exibida: 30/10/2026)
   - Logado com o plano, o Agent SDK e o `claude -p` consomem os limites da assinatura. A mudança anunciada para um crédito separado foi **pausada** (nota de 15/06/2026).
   - Max, Ultra e Team incluem créditos mensais de API, que valem apenas com API key de uma organização do Console vinculada (nota de 07/10/2026).
3. **Headless / CLI reference**: https://code.claude.com/docs/en/headless e https://code.claude.com/docs/en/cli-reference
   - `--bare` **não usa o login da assinatura** ("never reads OAuth credentials or the system keychain"). Só funciona com API key.

## Opções consideradas

1. **Invocar o CLI oficial `claude -p` já logado, na máquina do dono do agente (Hub + Runner)**
   - Prós: o login é feito pelo fluxo oficial, o binário não é modificado e o Regente nunca toca em credencial. Cada pessoa usa só a própria assinatura. Recebemos de graça as ferramentas, o MCP e as permissões do Claude Code.
   - Contras: dependemos do formato do `stream-json`, que pode mudar entre versões. A execução precisa acontecer na máquina de cada um, o que traz a complexidade do Runner. Desenvolver com Claude Code e rodar agentes consomem o mesmo limite.
2. **Ler o token OAuth do Claude Code e chamar a API diretamente**
   - Contras: **proibido** ("collect, store, or intermediate ... session tokens"). Descartada.
3. **Um único servidor com o login de uma pessoa atendendo as duas**
   - Contras: **proibido** (rotear requisições de um usuário pela credencial de outro). Descartada.
4. **Só API key (Console)**
   - Prós: permitido e estável, com cobrança previsível.
   - Contras: paga por uso, fora da assinatura que já temos.
   - Fica como **plano B**.

## Decisão

**Opção 1, com a opção 4 como plano B desligado por padrão.**

- O adapter `runtime/claudecli` executa o binário `claude` **não modificado** como subprocesso: argumentos em lista, ambiente limpo (allowlist de variáveis, como `HOME`, `PATH` e `LANG`, necessárias para o CLI achar o próprio login), `cwd` = workspace, timeout e grupo de processos próprio.
- O Regente **nunca** lê, copia, armazena ou repassa arquivos de credencial, tokens OAuth ou o keychain. Para saber se está autenticado, ele **executa** `claude auth status`.
- **Não existe "Login com Claude" no Regente.** Cada pessoa faz `claude auth login` no próprio terminal.
- **Agentes têm dono.** Uma execução roda **sempre** no Runner do dono, com o login dele. No MVP, Hub e Runner ficam no mesmo binário. O modo separado (`regente runner --hub ...`) entra na Fase 9.
- Pedido de outra pessoa para um agente meu vira aprovação do dono, ou é proibido (ADR-005).
- **Uso individual e comum:** semáforo de execuções simultâneas por pessoa, limite de turnos e de duração, orçamento por agente, sem loops autônomos infinitos.
- **`--bare` não será usado** no caminho com assinatura (confirmado: não lê OAuth). O isolamento vem de (spike `claudecli` §10.3):
  - `--restricted` (funciona com assinatura; sem memória automática nem settings de usuário/projeto);
  - `--strict-mcp-config` **obrigatório** (sem ele, os conectores do claude.ai da conta entram na sessão);
  - `--tools` explícito, **`--allowedTools` vazio** (ele pula o aprovador) e `--permission-prompt-tool` do Regente;
  - `--settings '{"autoMemoryEnabled":false}'` como defesa em profundidade;
  - workspace fora de repositórios com `CLAUDE.md` alheio.
- **Plano B:** `runtime/anthropicapi`, com API key do Console guardada no cofre, habilitado manualmente e com limite de gasto.
- **Marca:** o nome "Regente" não usa "Claude" nem "Anthropic". A UI pode dizer "executa o Claude Code".

## Consequências

- (+) Conformidade com as regras vigentes em 08/12/2026, sem manipulação de credenciais.
- (+) O CI nunca precisa de assinatura: usa o executor `fake` e golden files.
- (−) **Releitura obrigatória** das páginas acima no início de cada fase que mexa no runtime (plano, seção 14). Se a política mudar, este ADR é revisto.
- (−) O formato do `stream-json` muda entre versões. Por isso: parser tolerante, golden files por versão e versão do CLI registrada a cada execução.
- (−) Dúvida jurídica remanescente: a página legal fala em "preinstalling or running Claude Code in your products" sob Commercial Terms. Para uso pessoal de 2 pessoas, cada uma com o próprio login, entendemos que isso não se aplica, mas não há regra explícita para "ferramenta que envolve o CLI". Se o Regente virar produto, consultar a Anthropic.
- (−) O `-p` executa hooks e o `.mcp.json` do diretório mesmo em pastas não confiáveis. Os workspaces de agentes precisam ser controlados pelo Regente (ver threat model).
