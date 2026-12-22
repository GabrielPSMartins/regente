# Regente

> Orquestrador de agentes Claude, escrito em Go, para uso pessoal de duas pessoas.
> "Regente" é nome provisório: quem rege conduz a orquestra.

**Status:** Fase 4 em andamento (política e aprovações). Já funcionam o servidor, o login com senha e TOTP, a auditoria à prova de adulteração, o cofre de segredos, o cadastro de agentes e as conversas com streaming por WebSocket, tudo pela API. Há registro de uso e limites mensais por pessoa e por agente. A política dos agentes já pode ser configurada e simulada, mas os agentes ainda só conversam: nenhuma ferramenta está ligada. Ainda não há aprovações nem interface web. Detalhes em [`docs/estado.md`](docs/estado.md).

---

## O que é

O Regente é um lugar único para:

- **criar agentes** Claude, cada um com nome, instruções, modelo, nível de esforço, permissões, skills e servidores MCP liberados;
- **conversar** com eles, vendo em tempo real o que fazem (texto e ferramentas usadas);
- **colocá-los para trabalhar juntos** em canais e workflows (grafos de tarefas);
- **aprovar ou negar** o que eles tentam fazer, antes que aconteça;
- **auditar** tudo, com um registro que não pode ser apagado nem alterado sem que se perceba.

Também haverá o **Maestro**: um agente coordenador. Você descreve o que quer ("implemente o módulo X com testes e revisão"), ele propõe um plano (quais agentes fazem o quê, em que ordem e com que orçamento), **você aprova**, e só então ele coordena a execução.

## Como funciona (em uma figura)

```
 Você (navegador) ──▶ Hub do Regente ──▶ Runner na máquina do dono do agente ──▶ claude -p (CLI oficial)
                       │  agentes, aprovações,            │  executa com o login               │
                       │  auditoria, workflows            │  Claude DESSA pessoa                ▼
                       ▼                                  ▼                               servidores MCP
                    SQLite                         política: allow / ask / deny
```

## Princípios

1. **Cada pessoa usa a própria assinatura Claude, na própria máquina.** O Regente executa o CLI oficial `claude` já logado. Ele **nunca** lê, copia nem armazena tokens ou credenciais, e **nunca** roda o pedido de uma pessoa com a assinatura de outra. Isso segue as regras da Anthropic (ver [ADR-002](docs/adr/ADR-002-assinatura-via-cli-hub-runner.md)).
2. **Negado por padrão.** Um agente só faz o que a política dele permite; ações sensíveis pedem aprovação humana.
3. **Tudo auditado.** Login, cadastro, acesso a segredos e mudanças em agentes viram eventos num log append-only, encadeado com HMAC-SHA256 ([ADR-012](docs/adr/ADR-012-auditoria-hmac.md)).
4. **Simples de operar.** Um binário único, banco SQLite, acesso local ou via Tailscale. Sem nuvem, sem cadastro público.

## Progresso

| Fase | Conteúdo | Situação |
|---|---|---|
| 0 | Fundamentos, ADRs, modelo de ameaças, spike do `claude -p` | ✅ |
| 1 | Esqueleto: config, logs com redação, SQLite + migrações, HTTP seguro, event bus | ✅ |
| 2 | Login (argon2id + TOTP), sessões, CSRF, auditoria HMAC, cofre AES-256-GCM | ✅ |
| 3 | Runtime de agentes: cadastro ✅, serviço de execuções ✅, executor `claude -p` ✅, conversas ✅, WebSocket ✅, uso e limites ✅ | ✅ |
| 4 | Política: motor e simulador ✅, aprovações, ferramentas ligadas ao executor | 🚧 |
| 5 | Interface web | — |
| 6 | MCP (cliente e servidor) · 6.5 Maestro | — |
| 7–10 | Skills, workflows, multiplayer (Hub + Runner), hardening | — |

## Como rodar

Requisitos: Go (versão em `go.mod`) e `make`. O Claude Code (`claude`) logado na sua conta só é necessário para os spikes e os testes de integração; o CI nunca usa a assinatura de ninguém.

```sh
make tools   # instala golangci-lint e govulncheck nas versões fixadas
make check   # lint + testes + govulncheck + build (o mesmo que o CI)
make build   # gera bin/regente
```

**1. Crie seu usuário** (só pelo terminal; não existe cadastro pela web):

```sh
./bin/regente admin create-user -username gabriel -role admin
```

A senha é digitada sem eco. Um QR aparece no terminal: escaneie com o app autenticador (Aegis, 2FAS, Google Authenticator...) e digite o código para confirmar.

**2. Suba o servidor:**

```sh
./bin/regente serve          # ou: make run
```

Na primeira execução, a chave mestra é criada no chaveiro do sistema (keyring). Sem keyring, use `REGENTE_KEY_SOURCE=file`: o arquivo é criado automaticamente com permissão 0600 e contém 32 bytes em base64 (se for criá-lo à mão, use `head -c 32 /dev/urandom | base64`). **Guarde um backup da chave:** sem ela, o banco não abre e os segredos não podem ser decifrados.

**3. (Opcional) Habilite a execução de agentes** desta máquina:

```sh
REGENTE_RUNNER_USER=gabriel ./bin/regente serve                          # executor fake: responde "eco: ...", não consome nada
REGENTE_RUNNER_USER=gabriel REGENTE_EXECUTOR=claude ./bin/regente serve  # claude real: consome a assinatura logada nesta máquina
```

Só os agentes desse usuário rodam aqui; a conta logada no `claude` precisa ser a dele.

### Configuração

Flags têm precedência sobre variáveis de ambiente (`regente serve -h` lista todas).

| Variável | Padrão | Para quê |
|---|---|---|
| `REGENTE_ADDR` | `127.0.0.1:8080` | endereço do HTTP |
| `REGENTE_ALLOW_REMOTE` | `false` | permite bind fora do loopback (use só atrás do Tailscale) |
| `REGENTE_ALLOWED_HOSTS` | — | hosts extras aceitos no cabeçalho `Host` (proteção contra DNS rebinding) |
| `REGENTE_DATA_DIR` | `~/.local/share/regente` | banco e dados |
| `REGENTE_KEY_SOURCE` | `keyring` | origem da chave mestra: `keyring` ou `file` |
| `REGENTE_KEY_FILE` | `~/.config/regente/master.key` | arquivo da chave quando `file` (fora do `DATA_DIR`) |
| `REGENTE_RUNNER_USER` | — | usuário cujos agentes esta máquina executa; vazio = ninguém executa |
| `REGENTE_EXECUTOR` | `fake` | `fake` (sem custo) ou `claude` (CLI real) |
| `REGENTE_CLAUDE_BIN` | — | caminho absoluto do `claude`; vazio procura no `PATH` |
| `REGENTE_MAX_RUNS_PER_USER` | `2` | execuções simultâneas por pessoa (1 a 10) |
| `REGENTE_MAX_WINDOW_USAGE` | `90` | % das janelas de 5 h e 7 dias da assinatura a partir do qual novas execuções esperam |
| `REGENTE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `REGENTE_LOG_FORMAT` | `json` | `json` ou `text` |

### API atual

Tudo em JSON. Rotas marcadas com 🔒 exigem o cookie de sessão; métodos que alteram dados exigem também o cabeçalho `X-CSRF-Token` (devolvido no login e em `/api/auth/me`).

| Rota | O que faz |
|---|---|
| `GET /healthz`, `GET /readyz` | saúde do processo e do banco |
| `POST /api/auth/login` | `{username, password, totp}` → cookie de sessão + `csrf_token` |
| 🔒 `POST /api/auth/logout` · `GET /api/auth/me` | encerra a sessão · quem sou eu |
| 🔒 `GET/POST /api/agents` · `GET/PUT/DELETE /api/agents/{id}` | cadastro dos seus agentes; `tools` lista as ferramentas que ele pode pedir (`Read`, `Write`, `Edit`, `Glob`, `Grep`, `Bash`, `WebFetch`; vazio = só conversa) |
| 🔒 `GET/POST /api/conversations` · `GET/DELETE /api/conversations/{id}?after=&limit=` | suas conversas · mensagens paginadas |
| 🔒 `POST /api/conversations/{id}/messages` | `{content}` → 202 com `run_id`; a resposta chega pelo `/ws` |
| 🔒 `POST /api/conversations/{id}/cancel` | interrompe a resposta; o texto parcial fica gravado |
| 🔒 `GET /ws` | WebSocket: eventos das conversas assinadas, inclusive pedidos de aprovação (`approval`) |
| 🔒 `GET /api/usage?month=AAAA-MM` | seu consumo no mês (UTC), por agente, e as janelas da assinatura |
| 🔒 `GET/PUT /api/budgets` · `DELETE /api/budgets?agent_id=` | limites mensais: `{agent_id?, monthly_usd}`; sem `agent_id` = total da pessoa |
| 🔒 `GET/PUT /api/agents/{id}/policy` | lê o nível e as regras · troca o nível (`{level}`: `ask` ou `workspace`) |
| 🔒 `POST /api/agents/{id}/policy/rules` · `DELETE /api/agents/{id}/policy/rules/{rule}` | regras: `{tool, scope, decision}`; a mais restritiva vence ([ADR-019](docs/adr/ADR-019-motor-de-politica.md)) |
| 🔒 `POST /api/agents/{id}/policy/simulate` | `{tool, input}` → decisão e motivo, sem executar nada |
| 🔒 `GET /api/approvals` · `GET /api/approvals/{id}` | pedidos de aprovação (`?status=pending` filtra); o detalhe traz a entrada completa da ferramenta |
| 🔒 `POST /api/approvals/{id}/decide` | `{decision: "approve"\|"deny", remember?}`; `remember` cria a regra mostrada em `remember_scope` ([ADR-020](docs/adr/ADR-020-fila-de-aprovacoes.md)) |
| 🔒 `GET/POST /api/secrets` · `PUT/DELETE /api/secrets/{id}` | cofre; **nenhuma rota devolve o valor** de um segredo |
| 🔒 admin `GET /api/audit?after=&limit=` · `GET /api/audit/verify` | auditoria paginada · verificação da cadeia |

#### WebSocket

O cliente envia `{"type":"subscribe","conversation_id":"..."}` (ou `unsubscribe`) e recebe `{"type":"event","conversation_id":"...","event":{...}}`. O campo `event.kind` é `run_started`, `text_delta`, `tool_call_started`, `tool_call_finished`, `permission_denied`, `rate_limit` ou `run_finished`.

- Assine **antes** de enviar a mensagem, para não perder os primeiros eventos.
- A resposta é gravada logo **depois** do `run_finished`; a conversa está livre quando `active_run_id` some do `GET`. Enviar antes disso responde 409.
- `Origin` diferente do `Host` é recusado. Logout, expiração da sessão ou usuário desativado fecham a conexão em até 15 s. Cliente lento também é desconectado: reconecte e recarregue a conversa.
- Limites: 20 conexões por usuário (acima disso, 429) e 16 conversas assinadas por conexão.

#### Uso e limites

`cost_usd` é uma **estimativa a preço de lista**, não uma cobrança. O limite é conferido antes de cada execução (atingido → 429), então a última execução pode ultrapassá-lo. `unmetered_runs` conta execuções que terminaram sem o CLI informar consumo. Detalhes na [ADR-018](docs/adr/ADR-018-uso-e-orcamento.md).

## Stack

| Parte | Escolha |
|---|---|
| Backend | Go (monólito modular, arquitetura hexagonal) |
| Banco | SQLite (WAL, driver puro Go) + goose |
| Execução de agentes | CLI oficial `claude -p` com saída `stream-json` |
| Streaming | WebSocket (`coder/websocket`) |
| Integrações | MCP (o Regente é cliente **e** servidor MCP) |
| Frontend (previsto) | React + Vite + TypeScript + Tailwind, embutido no binário |

## Estrutura do repositório

| Caminho | O que tem |
|---|---|
| `cmd/regente/` | ponto de entrada (`serve`, `admin`, `version`): monta todas as dependências |
| `internal/` | um módulo por pasta (`auth`, `audit`, `vault`, `agents`, `runtime`, `policy`...) |
| `internal/platform/` | infraestrutura compartilhada (config, logs, banco, HTTP, chaves) |
| `migrations/` | migrações do banco |
| `spikes/` | código descartável de prova de conceito |
| `testdata/` | saídas reais do CLI usadas como referência nos testes |
| `docs/adr/` | decisões de arquitetura (ADRs) |
| `docs/threat-model.md` | modelo de ameaças |
| `docs/estado.md` | onde o projeto está e o que vem a seguir |
| `docs/spikes/` | relatórios das provas de conceito |
| `.claude/agents/qa.md` | subagente de QA que valida a `development` |
| `CLAUDE.md` | regras para quem desenvolve com o Claude Code |

## Fluxo de trabalho

- `main`: versão estável.
- `development`: integração. Toda branch nova (`feat/...`, `docs/...`, `spike/...`) sai da `development` e volta para ela por PR. A `development` vai para a `main` quando houver algo funcional.
- Depois de cada merge na `development`, o subagente **QA** (`.claude/agents/qa.md`) valida a branch numa cópia isolada: o mesmo que o CI, um smoke test do binário e a checagem de que a documentação acompanhou o código. No Claude Code: *"use o agente qa para validar a development"*.
- Commits no padrão [Conventional Commits](https://www.conventionalcommits.org/).
- Decisões estruturais viram ADR antes do código.
