# Threat model: Regente (v0.1)

- **Data:** 2026-12-08 · **Status:** rascunho para revisão (Fase 0)
- **Método:** STRIDE por fronteira de confiança
- **Revisar:** no fim de cada fase e obrigatoriamente na Fase 10

## 1. Escopo

Hub (API HTTP/WS, estado, auditoria, servidor MCP do Regente), Runner (execução de `claude -p`), CLI `claude`, servidores MCP de terceiros, UI web. Dois usuários conhecidos, em máquinas pessoais, com acesso remoto só via Tailscale.

Fora de escopo: segurança da infraestrutura da Anthropic, do Tailscale e do sistema operacional (assumidos atualizados).

## 2. Ativos

| # | Ativo | Por que importa |
|---|---|---|
| A1 | Login/assinatura Claude de cada pessoa (gerenciado pelo CLI, **nunca** pelo Regente) | uso indevido viola a política da Anthropic e esgota limites |
| A2 | Arquivos e repositórios nos workspaces e no resto do disco | um agente destrutivo ou injetado pode apagar ou vazar |
| A3 | Segredos no cofre (tokens GitHub, API key do plano B etc.) e a chave mestra | acesso a sistemas externos |
| A4 | Log de auditoria | prova do que aconteceu; precisa ser íntegro |
| A5 | Sessões e credenciais do Regente (senha, TOTP, cookies, tokens de cliente MCP) | controle do Hub |
| A6 | Políticas e regras de permissão | quem altera política controla os agentes |
| A7 | Conversas, planos e saídas de agentes | podem conter código e dados privados |
| A8 | Orçamento/limites de uso | proteger a assinatura de estouro |

## 3. Atores

| Ator | Confiança | Observação |
|---|---|---|
| Gabriel, amigo (autenticados) | alta, mas **cada um só sobre os próprios recursos** | um não usa a assinatura do outro |
| Agente (processo `claude`) | **baixa** | pode ser manipulado por prompt injection |
| Maestro | **baixa** | lê saídas de outros agentes |
| Servidor MCP de terceiro | **baixa** | código de terceiro rodando localmente |
| Conteúdo externo (READMEs, issues, páginas, saídas de ferramentas) | **nenhuma** | vetor principal de prompt injection |
| Alguém na mesma rede / internet | nenhuma | não deve alcançar o Hub |
| Dependência comprometida (Go, npm, MCP) | nenhuma | supply chain |
| Webhook de entrada (GitHub) | nenhuma até verificar o HMAC | — |

## 4. Fronteiras de confiança

```
 [Navegador/UI] --(1) HTTP/WS--> [Hub] --(2) WS/gRPC via Tailscale--> [Runner]
                                   |  ^                                   |
                              (5) MCP do Regente                    (3) processo
                                   |  |                                   v
                                   |  +------------(5)--------------- [claude CLI] --(6) HTTPS--> Anthropic
                                   v                                      |
                              [SQLite + cofre]                     (4) stdio/HTTP
                                                                          v
                                                              [Servidores MCP de terceiros]
 [Clientes MCP externos: Claude Desktop, Cursor] --(7)--> [Hub: servidor MCP]
 [GitHub webhooks] --(8)--> [Hub]
```

| # | Fronteira | Do lado de dentro | Do lado de fora |
|---|---|---|---|
| 1 | UI ↔ Hub | Hub | navegador (pode ter abas maliciosas: CSRF/XSS) |
| 2 | Hub ↔ Runner | Runner do dono | Hub (no MVP, mesmo processo) |
| 3 | Runner ↔ `claude` CLI | Runner | processo `claude` agindo por um modelo influenciável |
| 4 | `claude` ↔ servidores MCP | — | ambos não confiáveis entre si |
| 5 | `claude` ↔ servidor MCP do Regente (`permission_prompt`, ferramentas do Maestro) | Hub | chamador = agente |
| 6 | `claude` ↔ Anthropic | — | gerenciado pelo CLI; o Regente não participa |
| 7 | Clientes MCP externos ↔ Hub | Hub | cliente com token por escopo |
| 8 | Webhooks ↔ Hub | Hub | internet |

## 5. Ameaças (STRIDE) e mitigações planejadas

Legenda: **S** spoofing · **T** tampering · **R** repudiation · **I** information disclosure · **D** denial of service · **E** elevation of privilege. A coluna "Fase" indica quando a mitigação entra.

### F1: UI ↔ Hub

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| S | alguém na rede acessa a UI | bind em `127.0.0.1`; remoto só via Tailscale; senha argon2id + TOTP obrigatório | 1–2 |
| S | força bruta no login | rate limit, bloqueio progressivo, alerta de IP novo | 2 |
| T | CSRF dispara aprovação ou mudança de política | cookie `SameSite=Strict` + token CSRF; checagem de `Origin` no WebSocket | 2 |
| I/E | XSS via resposta de agente (Markdown) | CSP sem `unsafe-inline`; Markdown sanitizado; sem `innerHTML`; Mermaid em sandbox | 5 |
| E | membro altera agente ou política do outro | autorização centralizada no middleware + checagem de dono | 2–3 |
| R | "não fui eu que aprovei" | toda decisão auditada com usuário, sessão e hash da ação | 4 |

### F2: Hub ↔ Runner

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| S | Runner falso se conecta ao Hub / Hub falso envia trabalho ao Runner | token de dispositivo por runner, revogável; conexão só pela tailnet com ACL; Runner aceita só RunSpecs de agentes **do seu dono** | 9 |
| E | **pedido do amigo roda na assinatura do Gabriel** | execução sempre no runner do dono; em canal, exige aprovação do dono (ADR-005); o Runner recusa RunSpec cujo `owner` ≠ usuário local | 3, 9 |
| T | RunSpec adulterado (amplia ferramentas) | Runner revalida a política localmente; RunSpec assinado/autenticado | 9 |
| D | Hub inunda o Runner | semáforo por usuário; limite de duração e turnos; fila limitada | 3 |

### F3: Runner ↔ `claude` CLI (a fronteira mais crítica)

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| E | injeção de comando via argumentos | `exec.CommandContext` com argumentos em lista, **nunca shell**; linter `forbidigo` bloqueia `sh -c`; prompt passado via stdin/argumento isolado, nunca interpolado | 0 (spike), 3 |
| I | vazamento de segredos via ambiente herdado | ambiente limpo (allowlist: `HOME`, `PATH`, `LANG`...); segredos só no env do servidor MCP que precisa | 3, 6 |
| I | **Regente lendo credencial do Claude** | proibido (ADR-002); status só via `claude auth status`; revisão de código; nenhum caminho de credencial referenciado no código | 0+ |
| E | agente executa ação destrutiva (`rm -rf`, `git push --force`) | deny-by-default; `--allowedTools` mínimo; `--permission-prompt-tool` → política → aprovação humana | 4 |
| E | **`-p` executa hooks e `.mcp.json` do diretório mesmo sem confiança** (doc oficial) | workspace criado/controlado pelo Regente; `--strict-mcp-config`; `--setting-sources` restrito; detectar `.claude/` e `.mcp.json` inesperados no workspace antes de rodar | 3 |
| E | agente sai do workspace | política de caminho (glob) no `permission_prompt`; `--add-dir` nunca automático; container rootless (Fase 10) | 4, 10 |
| I/E | **conectores do claude.ai da conta (e-mail, arquivos...) entram na sessão do agente** (achado do spike) | `--strict-mcp-config` obrigatório; abortar o run se qualquer `system/init` listar servidor ou ferramenta fora do esperado | 3 |
| E | **`--allowedTools` pula o aprovador** (achado do spike) | `--allowedTools` sempre vazio; toda decisão via `permission_prompt` → `policy` | 3–4 |
| I/T | **CLAUDE.md e memória automática de fora do workspace entram no contexto** (achado do spike); memória gravada por um agente influencia outro | `--restricted`; `autoMemoryEnabled:false`; workspace fora de repositórios alheios | 3 |
| E | aprovador do Regente indisponível | `--permission-prompts none` como fallback fail-closed | 4 |
| D | processo travado ou filhos órfãos | timeout; `Setpgid` + kill no **grupo de processos**; limite de concorrência | 0 (spike), 3 |
| T | saída `stream-json` malformada ou hostil derruba o parser | parser tolerante, limite de tamanho de linha, fuzz | 3, 10 |
| D | estouro de limite da assinatura | orçamento por agente/plano; `--max-budget-usd` (a avaliar com assinatura); detecção de erro de limite → pausa | 3 |

### F4: `claude` ↔ servidores MCP de terceiros

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| T/E | servidor MCP malicioso ou comprometido | versão fixada, revisão antes de registrar, env mínimo, nunca liberar `*` | 6 |
| E | **prompt injection** via saída de ferramenta | saída tratada como não confiável; ações de saída/escrita depois de ler conteúdo externo vão para `ask`; rede bloqueada por padrão | 4, 6 |
| I | segredo do MCP aparece no prompt ou log | segredo só como env do processo MCP; `mcp-config` temporário `0600`, apagado ao fim; redaction | 6 |

### F5: `claude` ↔ servidor MCP do Regente

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| S | outro processo local chama o `permission_prompt` | transporte stdio iniciado pelo próprio Runner por execução (sem porta aberta) ou HTTP com token por run | 4 |
| E | agente tenta forjar aprovação ou chamar ferramentas do Maestro | ferramentas checam o run/agente chamador; `dispatch_task` só para plano aprovado (ADR-009) | 4, 6.5 |
| D | `permission_prompt` espera para sempre | expiração da aprovação = **negado** | 4 |
| R | decisão sem rastro | toda decisão (allow/deny/ask, quem, quando, hash da ação) auditada | 4 |

### F7: clientes MCP externos ↔ Hub

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| S | cliente sem autorização | token por cliente com escopo e expiração, revogável; HTTP só via Tailscale | 6 |
| E | `start_workflow` remoto sem humano | escrita exige aprovação no Regente | 6 |

### F8: Webhooks

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| S/T | webhook forjado ou replay | HMAC verificado em tempo constante; janela de replay; idempotência | 8 |

### Transversais

| STRIDE | Ameaça | Mitigação | Fase |
|---|---|---|---|
| T/R | adulteração da auditoria | append-only; `hash_n = SHA-256(hash_{n-1} ‖ JSON canônico)`; verificação periódica; triggers bloqueando UPDATE/DELETE; exportação assinada | 2 |
| I | segredo em log, erro ou resposta | `slog` com redaction; tipo `Secret` que não serializa; API nunca devolve valor (só últimos 4) | 1–2 |
| I | chave mestra do cofre exposta | keyring do SO ou passphrase; nunca no banco nem no repositório | 2 |
| I | banco copiado | arquivo `0600`; `*.db` no `.gitignore`; backup cifrado | 2, 10 |
| T | supply chain (Go/npm/Actions) | `govulncheck` no CI; versões fixas; Actions por SHA; `persist-credentials: false`; Dependabot | 0 |
| I | golden files com dados pessoais | revisar antes do commit; `testdata/**/local-*` ignorado | 0 |

## 6. Riscos aceitos (por ora)

- **Sem sandbox de SO no MVP:** o `claude` roda com o usuário do dono. Mitigado por política e aprovação; container rootless na Fase 10.
- **Hub e Runner no mesmo processo** até a Fase 9.
- **Confiança no binário `claude`** instalado (não podemos nem devemos modificá-lo).

## 7. Perguntas abertas

1. ~~Formato do `--permission-prompt-tool`~~: confirmado no spike (`docs/spikes/claudecli.md` §8).
2. ~~`--max-budget-usd` com assinatura~~: funciona, mas só depois do turno; serve só como segunda barreira.
3. Como garantir que `--tools`/`--allowedTools` cobrem **todas** as ferramentas embutidas, incluindo as que surgirem em versões futuras? Proposta: preferir a lista explícita `--tools` a `--disallowedTools`.
