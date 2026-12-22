# Spike `claudecli`: Go → `claude -p` → eventos

- **Data:** 2026-12-08 · **Fase:** 0 · **Código:** `spikes/claudecli/` (descartável)
- **CLI testado:** Claude Code **2.1.340**, autenticado com assinatura (`authMethod=claude.ai`, plano Pro)
- **Modelo usado:** `haiku` (`claude-haiku-5-5`) · **Execuções:** rodada 1 = 6 (cerca de 9 requisições); rodada 2 = 11 (cerca de 13 requisições)
- **Golden files:** `testdata/stream-json/v2.1.340/*.jsonl` (sanitizados, ver §7)
- **Fontes:** `claude --help` (2.1.340), https://code.claude.com/docs/en/cli-reference e https://code.claude.com/docs/en/headless, consultadas em 08/12/2026

## 1. Resumo

O caminho **Go → `claude -p` (assinatura) → `stream-json` → eventos** funciona. **A rodada 2 (§10) encontrou três achados críticos de segurança: conectores do claude.ai entrando no agente, `--allowedTools` pulando o aprovador e CLAUDE.md externo vazando.** `--resume`, `--mcp-config`, `--allowedTools`, `--permission-prompt-tool` (allow e deny) e o cancelamento por grupo de processos funcionaram na primeira tentativa.

Há **cinco achados que mudam o plano** (§6): `--bare` não serve com assinatura; `--allowedTools` não esconde ferramentas MCP; a memória automática continua ativa; plugins `@builtin` sempre carregam; e o `-p` confia no diretório sem perguntar.

## 2. Como o spike se protegeu

- O status de login vem de **`claude auth status --json`**. Nenhum arquivo de credencial foi lido. O spike imprime só os campos `loggedIn`, `authMethod`, `apiProvider` e `subscriptionType`; o resto (e-mail, org) sai como `<redigido>`.
- Processo com **argumentos em lista**, prompt depois de `--`, **ambiente limpo** (allowlist: `HOME`, `PATH`, `LANG`, `LC_ALL`, `USER`, `LOGNAME`, `TMPDIR`, `XDG_RUNTIME_DIR`, `DBUS_SESSION_BUS_ADDRESS`), `cwd` = diretório vazio e isolado, `Setpgid`, timeout de 120 s com kill do grupo.
- O `HOME` é necessário porque o CLI encontra o próprio login a partir dele. O Regente não precisa nem deve saber onde fica a credencial.
- `--setting-sources project` (projeto vazio) e `--strict-mcp-config` em todos os cenários com MCP.

## 3. Flags

| Flag | Status | Observação |
|---|---|---|
| `-p` | ✅ testada | o `--help` avisa que pula o diálogo de confiança da pasta |
| `--output-format stream-json` | ✅ testada | uma linha JSON por evento |
| `--verbose` | ✅ usada | a documentação sempre a usa junto com `stream-json`; não testamos sem ela |
| `--include-partial-messages` | ✅ testada | gera os eventos `stream_event` |
| `--model haiku` | ✅ testada | o `init` e o `modelUsage` trazem o id completo `claude-haiku-5-5` |
| `--resume <session_id>` | ✅ testada | **mantém o mesmo `session_id`** (`--fork-session` cria um novo; não testado) |
| `--mcp-config <arquivo>` | ✅ testada | o servidor aparece no `init` com `source: dynamic`, `status: connected` |
| `--strict-mcp-config` | ✅ testada | só o servidor do spike carregou |
| `--allowedTools` | ✅ testada | **pré-aprova; não esconde** (ver §6.2) |
| `--tools` | ✅ testada | `""` = nenhuma ferramenta embutida; `Write` = só Write. Vale **só para as embutidas** |
| `--permission-prompt-tool` | ✅ testada (allow e deny) | **não aparece no `--help`**, mas está na documentação e funciona |
| `--setting-sources project` | ✅ usada | **não** desliga plugins `@builtin` nem a memória automática |
| `--bare` | ❌ **inviável com assinatura** | pela documentação e pelo `--help`: "OAuth and keychain are never read"; exige `ANTHROPIC_API_KEY`. Não testado de propósito |
| `--input-format stream-json` | ✅ testada (rodada 2) | 2 mensagens no mesmo processo, mesmo `session_id`; um `system/init` e um `result` **por turno**. Entrada: `{"type":"user","message":{"role":"user","content":"…"}}` |
| `--json-schema` | ✅ testada (rodada 2) | com `--output-format json`: `structured_output` = objeto validado. Custa **1 turno extra** (implementado como ferramenta interna; `stop_reason: tool_use`) |
| `--append-system-prompt` | ⏳ existe no `--help`, não testada | — |
| `--append-system-prompt-file` | ✅ testada (rodada 2) | funciona mesmo fora do `--help` |
| `--disallowedTools` | ✅ testada (rodada 2) | **remove a ferramenta MCP da lista vista pelo modelo** (`init.tools`) |
| `--effort` | ✅ testada (`low`, rodada 2) | aceita com assinatura. **Não estava no plano**: vira campo do agente |
| `--max-budget-usd` | ⚠️ testada (rodada 2) | funciona com assinatura (usa o custo de tabela), mas **só é verificado depois do turno**: o turno que estoura é executado e cobrado. `subtype: error_max_budget_usd`, `terminal_reason: budget_exhausted`, exit 1 |
| `--permission-prompts none` | ✅ testada (rodada 2) | nega na hora, emite `system/permission_denied` e preenche `permission_denials` |
| `--restricted` | ✅ testada (rodada 2) | **funciona com assinatura**; memória automática desligada; indício de que CLAUDE.md de diretórios acima não entra (ver §10) |
| `--safe-mode` | ✅ testada (rodada 2) | funciona com assinatura; desliga memória e CLAUDE.md; também desliga customizações (inclusive MCP?), então avaliar antes de usar |
| `--settings '{"autoMemoryEnabled":false}'` / `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` | ✅ testadas (rodada 2) | desligam a memória automática (`memory_paths=null`), mas **não** o CLAUDE.md |
| `--no-session-persistence` | ⏳ não testada | — |

## 4. Formato dos eventos (`stream-json`, 2.1.340)

Tipos observados (`type` / `subtype` / `event.type`):

| Evento | Quando | Campos úteis |
|---|---|---|
| `system/init` | primeiro | `session_id`, `model`, `tools`, `mcp_servers[{name,status,source}]`, `cwd`, `claude_code_version`, `permissionMode`, `apiKeySource` (`"none"` com assinatura), `plugins`, `skills`, `memory_paths` |
| `system/status` | antes de cada requisição | `{"status":"requesting"}` |
| `system/thinking_tokens` | com raciocínio | `estimated_tokens`, `estimated_tokens_delta` |
| `stream_event` | com `--include-partial-messages` | `event` no formato da Messages API: `message_start`, `content_block_start`, `content_block_delta` (`text_delta`, `input_json_delta`, `thinking_delta`, `signature_delta`), `content_block_stop`, `message_delta` (`stop_reason`, `usage`), `message_stop` |
| `assistant` | mensagem completa | `message.content[]` com `text` / `tool_use{id,name,input}` |
| `user` | resultado de ferramenta | `message.content[].tool_result{tool_use_id, content, is_error}`, `tool_result_meta[].permission_decision` |
| `rate_limit_event` | 1 por run | `rate_limit_info{status, rateLimitType, resetsAt, unifiedWindows{five_hour,seven_day}{utilization,status}}` |
| `result/success` | último | ver §5 |

Todos os eventos trazem `session_id`, `uuid` e, na maioria, `parent_tool_use_id` (`null` na conversa principal).

Exemplo de tool call negada:

```json
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"negado pelo servidor MCP do spike","is_error":true,"tool_use_id":"toolu_01…"}]},"parent_tool_use_id":null,"tool_result_meta":[{"id":"toolu_01…","non_execution_kind":"permission-rule","permission_decision":{"decision":"reject","source":"user_reject"}}]}
```

## 5. Evento final, uso e custo com assinatura

Campos do `result` (2.1.340): `api_error_status`, `begun_message_ids`, `credential_expires_at`, `duration_api_ms`, `duration_ms`, `fast_mode_*`, `first_content_frame_ms`, `is_error`, `modelUsage`, `model_usage_since_last_result`, `num_turns`, `permission_denials`, `queued_turn_count`, `result`, `result_index`, `safety_stops`, `session_id`, `stop_reason`, `subagent_stats`, `subtype`, `terminal_reason`, `time_to_request_ms`, `total_cost_usd`, `ttft_ms`, `ttft_stream_ms`, `usage`, `uuid`, `written_at`.

- **`total_cost_usd` vem preenchido mesmo com assinatura** (cerca de US$ 0,0004 a 0,0016 por run com Haiku). O `modelUsage[modelo].costBasis = "list"` indica que é **preço de tabela estimado, não cobrança**. Usar como "custo equivalente" no `budget`, nunca como valor cobrado.
- **`usage`**: `input_tokens`, `output_tokens`, `cache_creation_input_tokens` (com divisão 5m/1h), `cache_read_input_tokens`, `output_tokens_details.thinking_tokens`, `service_tier`, `server_tool_use`.
- **`modelUsage`**: por modelo, com `contextWindow`, `maxOutputTokens`, `costUSD` e `costBasis`.
- **`permission_denials`**: lista `{tool_name, tool_input, tool_use_id}` de cada negação. Ótimo para a auditoria.
- **`rate_limit_event`** (separado do `result`) expõe a **utilização da janela de 5 h e de 7 dias** da assinatura. É a melhor fonte para o semáforo/orçamento "não estourar o limite".
- **`credential_expires_at`**: metadado da credencial. O Regente **não** deve persisti-lo nem exibi-lo; no máximo, usá-lo para avisar "refaça `claude auth login`".
- `--resume` não acumulou custo entre processos: cada `result` reflete o próprio processo.

## 6. Achados e riscos

1. **`--bare` não usa assinatura.** O plano previa usá-lo para execuções reprodutíveis. É preciso substituir por uma combinação de flags (§8).
2. **`--allowedTools` não restringe ferramentas MCP.** No cenário `mcp`, `mcp__spike__approve` ficou visível ao modelo mesmo fora da allowlist. `--allowedTools` só dispensa a pergunta. Uma ferramenta fora da lista ainda pode ser chamada e cai no `--permission-prompt-tool`. **Impacto no ADR-009:** a garantia "o Maestro só tem ferramentas X" precisa vir de **um `mcp-config` que expõe só essas ferramentas** (o servidor do Regente filtra o `tools/list` por run) e/ou de `--disallowedTools`, e o `permission_prompt` precisa negar tudo fora da política.
3. **A memória automática continua ativa** com `--setting-sources project`: `memory_paths.auto` apontou para `~/.claude/projects/<projeto>/memory/`. Um agente pode ler e escrever memória de outro contexto, com risco de vazamento entre agentes e de injeção persistente. A desativação ainda não foi verificada (candidatos: `--settings` com a chave apropriada, `--safe-mode` ou `--restricted`).
4. **Plugins `@builtin` sempre carregam** (6 plugins internos no `init`). Não são do usuário, mas fazem parte do contexto. O Regente deve registrar a lista do `init` na auditoria de cada run.
5. **`-p` confia no diretório sem perguntar** e executa hooks e `.mcp.json` do projeto (documentação). O workspace precisa ser controlado pelo Regente e verificado antes de cada run.
6. **O CLI chama `server/discover` antes do `initialize`** no servidor MCP. Responder "método não suportado" funcionou. O servidor MCP do Regente deve tolerar métodos desconhecidos.
7. **Eventos depois do cancelamento:** ao mandar SIGTERM, ainda chegaram cerca de 30 `text_delta` já em buffer, e **não houve evento `result`**. O adapter precisa sintetizar `RunCancelled` sem depender do `result`.
8. **A ferramenta usada como `--permission-prompt-tool` sai da lista de ferramentas** do modelo (cenários `perm-*`). Isso é bom: o agente não consegue chamar o aprovador diretamente.
9. **Golden files contêm dados locais** (caminhos com o nome do usuário, utilização da cota, validade da credencial). É obrigatório sanitizá-los antes de commitar (§7).
10. **O formato muda entre versões** (o `result` tem cerca de 30 campos, muitos novos). O parser deve ser tolerante a campos novos e estrito só nos essenciais (`type`, `session_id`, `subtype` do `result`).

## 7. Golden files

- A saída bruta é gravada em `testdata/stream-json/local-*.jsonl` (ignorados pelo git).
- A versão commitada fica em `testdata/stream-json/v2.1.340/`. Ela passa por um script de sanitização que substitui o caminho do workdir por `/workspace` e `$HOME` por `/home/user`, zera `utilization`/`resetsAt` e a validade da credencial e normaliza o socket. O JSON é reserializado (ordem dos campos preservada; espaçamento compacto).
- `session_id`, `uuid` e ids de mensagem foram mantidos: são aleatórios e não identificam ninguém.
- Cenários: `basic`, `resume`, `mcp`, `perm-allow`, `perm-deny`, `cancel` (este truncado, sem `result`).

## 8. `--permission-prompt-tool`: contrato observado

**Chamada recebida pelo servidor MCP** (`tools/call`):

```json
{"name":"approve","arguments":{"tool_name":"Write","input":{"file_path":"/workspace/ola.txt","content":"oi\n"},"tool_use_id":"toolu_01…"},"_meta":{"claudecode/toolUseId":"toolu_01…","progressToken":2}}
```

**Respostas aceitas** (um bloco `text` com JSON serializado em `content[0].text`):

```json
{"behavior":"allow","updatedInput":{ …input original ou modificado… }}
{"behavior":"deny","message":"motivo mostrado ao modelo"}
```

- No `allow`, o `updatedInput` é aplicado. O Regente pode **reescrever o input** (por exemplo, normalizar um caminho), e isso deve ser auditado.
- No `deny`, o `message` chega ao modelo como `tool_result` com `is_error: true`, e a ação aparece em `result.permission_denials`.
- Confirmado **empiricamente**. A seção da documentação sobre "Permission prompt tool returned an invalid result" (em `errors`) não foi lida, e o formato exato de erro para respostas inválidas não foi testado.
- O servidor só é chamado para ações **que precisariam de permissão**. Ferramentas em `--allowedTools` **não passam por ele**: confirmado na rodada 2 (§10.1, item 2). Por isso, **no Regente, `--allowedTools` deve ficar vazio ou mínimo** e toda decisão deve passar pelo `permission_prompt` → `policy`.

## 9. Recomendações para a Fase 3

> A invocação do item 1 foi **revisada em §10.3** depois da rodada 2.

1. **Invocação padrão** (a validar):
   `claude -p --output-format stream-json --verbose --include-partial-messages --model <m> [--effort <e>] --setting-sources project --strict-mcp-config --mcp-config <tmp 0600> --tools <lista explícita> --permission-prompt-tool mcp__regente__permission_prompt [--resume <sid>] -- <prompt>`
2. Spike curto para **desativar a memória automática** e avaliar `--restricted` e `--safe-mode` com assinatura.
3. O **servidor MCP do Regente filtra `tools/list` por run** (o Maestro só vê as próprias ferramentas). `--allowedTools` não é controle de segurança.
4. O parser deve mapear: `stream_event.text_delta` → `TextDelta`; `content_block_start(tool_use)` + `assistant.tool_use` → `ToolCallStarted`; `user.tool_result` → `ToolCallFinished`; `rate_limit_event` → `RateLimitObserved`; `result` → `RunFinished{session_id, usage, total_cost_usd(list), permission_denials}`; fim sem `result` → `RunCancelled`/`RunFailed`.
5. Gravar `claude_code_version` em cada run e manter golden files por versão. Testar o parser contra todos os diretórios `v*`.
6. Adicionar `effort` ao modelo de agente.
7. O `budget` deve usar `rate_limit_event.unifiedWindows` para pausar antes de estourar a janela de 5 h/7 dias.
8. Ainda não testados: `--append-system-prompt` (texto), `--no-session-persistence`, `--fork-session`, e a resposta do CLI a um JSON **inválido** do `permission_prompt`.

## 10. Rodada 2 (08/12/2026): flags pendentes, memória e isolamento

Cenários novos no spike: `multi`, `schema`, `sysfile`, `budget`, `prompts-none`, `allowed-vs-prompt`, `disallow-mcp`, `mem-settings`, `mem-env`, `restricted`, `safe-mode`. Golden files em `testdata/stream-json/v2.1.340/`, sanitizados com `spikes/claudecli/sanitize_golden.py`.

### 10.1 Achados críticos de segurança

1. 🚨 **Os conectores do claude.ai da conta entram no agente.** Sem `--strict-mcp-config` (cenário `multi`), o segundo `system/init` listou os conectores do claude.ai da conta (`source: "claudeai"`: e-mail, arquivos, agenda, design etc.) e **as ferramentas deles apareceram em `tools`** (`mcp__claude_ai_*`), mesmo com `--tools ""`. Eles carregam de forma assíncrona, então o primeiro `init` pode não mostrá-los.
   → **`--strict-mcp-config` é obrigatório em toda execução do Regente.** O parser deve tratar **cada** `system/init` (não só o primeiro) e abortar o run se surgir um servidor MCP que não estava no `mcp-config` gerado.
2. 🚨 **`--allowedTools` pula o `--permission-prompt-tool`.** Com `Write` em `--allowedTools` e um aprovador que nega, o arquivo foi criado e o aprovador **não foi chamado**.
   → No Regente, **`--allowedTools` fica vazio**: toda ação passa pelo `permission_prompt` → `policy`. Decisões `allow` da política são respondidas pelo aprovador, que audita.
3. 🚨 **O CLAUDE.md de diretórios acima do workspace vaza para o contexto.** Com `--setting-sources project`, o modelo disse conhecer "o Regente" (o `CLAUDE.md` da raiz deste repositório, acima do `workdir`). Com `--restricted` ou `--safe-mode`, respondeu que não. Isso é **indício** (uma resposta do Haiku), não prova: confirmar na Fase 3 com um marcador num CLAUDE.md de teste.
   → Workspaces de agentes **fora** de qualquer repositório alheio, ou `--restricted`.
4. **A memória automática é derivada da raiz do repositório git** (documentação). O `workdir` dentro deste repositório herdou a memória do projeto `regente`. `autoMemoryEnabled:false` (via `--settings`), `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`, `--restricted` e `--safe-mode` desligam (`memory_paths` some do `init`).

### 10.2 Outros achados

- `--disallowedTools mcp__<srv>__<tool>` **esconde** a ferramenta do modelo. Combinado com o servidor do Regente filtrando `tools/list`, isso fecha o ADR-009.
- `--permission-prompts none` é um bom **fallback fail-closed**: se o aprovador do Regente não estiver disponível, nada que precise de permissão roda.
- Novo evento `system/commands_changed` (lista de comandos/skills) e `system/permission_denied` (`decision_reason`, `message`).
- `--max-budget-usd` não substitui o orçamento do Regente (é verificado depois do turno), mas serve de **segunda barreira**.
- Plugins `@builtin` (5) e skills (cerca de 18) continuam carregados em todos os modos testados. Registrar na auditoria.

### 10.3 Invocação recomendada para a Fase 3 (revisada)

```
claude -p --output-format stream-json --verbose --include-partial-messages
  --restricted                        # sem memória, sem CLAUDE.md externo (a confirmar), sem settings de usuário/projeto
  --strict-mcp-config --mcp-config <tmp 0600 só com servidores liberados + regente>
  --tools <lista explícita>           # nunca "default"
  --disallowedTools <ferramentas MCP não liberadas>
  --permission-prompt-tool mcp__regente__permission_prompt
  --settings '{"autoMemoryEnabled":false}'   # defesa em profundidade
  --model <m> [--effort <e>] [--max-budget-usd <teto>] [--resume <sid>]
  -- <prompt>
```

Sem `--allowedTools`. Workspace fora de repositórios com CLAUDE.md alheio. Validar `--restricted` + `--mcp-config` + `--permission-prompt-tool` juntos num spike curto no início da Fase 3, porque essa combinação não foi testada.

## 11. Rodada 3 (08/12/2026): modo restrito, prompt por stdin e fail-closed

Seis chamadas com `--model haiku`, todas com **ambiente limpo** (`env -i HOME PATH LANG CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`) e o **prompt entrando por stdin** (sem argumento posicional). Workspace numa pasta temporária com um `CLAUDE.md` marcador na pasta de cima. Golden files: `canary-control`, `canary-restricted`, `restricted-resume-deny`.

| Cenário | Resultado |
|---|---|
| Login da assinatura com ambiente limpo | ✅ funciona (`apiKeySource: "none"`); basta `HOME` e `PATH` |
| Prompt por stdin com `-p` | ✅ funciona; o prompt não aparece na linha de comando (`/proc/<pid>/cmdline` é legível por outros usuários da máquina) |
| `--restricted --strict-mcp-config --mcp-config '{"mcpServers":{}}' --tools "" --permission-prompts none --settings '{"autoMemoryEnabled":false}'` | ✅ combinação aceita; `tools: []`, `mcp_servers: []`, sem `memory_paths` |
| `CLAUDE.md` marcador na pasta de cima, fora de repositório git | não carregado, nem no controle (`--setting-sources project`) |
| O mesmo, dentro de um repositório git | não carregado, nem no controle nem com `--restricted` |
| `--resume <sid>` no modo restrito | ✅ mesma `session_id`, lembra a pergunta anterior |
| `--max-turns 3` | aceita (flag **oculta**, não está no `--help`); o limite em si **não foi exercitado** (o run usou 2 turnos) |
| `--tools Write --permission-prompts none` pedindo para escrever | ✅ **fail-closed**: `system/permission_denied` (`decision_reason: "no approval surface…"`), `tool_result` com `is_error: true`, `permission_decision.source: "config"`, arquivo **não** criado, `permission_denials` no `result` |

**Sobre o vazamento do §10.1 item 3:** não se reproduziu com a memória automática desligada. A explicação mais provável é que a resposta da rodada 2 veio da **memória automática** do projeto (derivada da raiz git), não do `CLAUDE.md`. As defesas continuam todas: workspace fora de repositórios, `--restricted`, memória desligada por env e por `--settings`.

**Invocação adotada na Fase 3** (chat sem ferramentas, ADR-014):

```
claude -p --output-format stream-json --verbose --include-partial-messages
  --restricted --strict-mcp-config --mcp-config '{"mcpServers":{}}'
  --tools "" --permission-prompts none
  --settings '{"autoMemoryEnabled":false}'
  --model <m> [--effort <e>] [--max-turns <n>] [--resume <sid>]
  < prompt (stdin)
```

## 12. Rodada 4 (22/12/2026, CLI 2.1.356): aprovador MCP no modo restrito

Oito chamadas com `--model haiku`, ambiente limpo, prompt por stdin e `--restricted --strict-mcp-config --mcp-config <servidor do spike> --tools <lista> --permission-prompt-tool mcp__regente__permission_prompt`. Scripts em `spikes/permissionprompt/`; golden files em `testdata/stream-json/v2.1.356/`.

| Cenário | Resultado |
|---|---|
| A combinação de flags acima | ✅ aceita; o `init` lista só as ferramentas pedidas e o servidor `regente`. O CLI acrescentou `Yield` quando `Bash` estava na lista |
| Sem regras em `--settings` | ⚠️ só `echo oi > b.txt` chegou ao aprovador. `Read`, `Glob`, `Grep` e `ls` rodaram **sem consultar** |
| `--settings` com `permissions.ask` para cada ferramenta | ✅ `Read`, `Glob`, `Grep` e os dois `Bash` chegaram ao aprovador |
| `Read` por link simbólico para fora | ✅ recusado pelo próprio CLI, antes do aprovador |
| `Glob` `*/f.txt` com link para fora | não encontrou o arquivo atrás do link |
| `updatedInput` com outro `file_path` | ✅ o CLI gravou no caminho devolvido, não no pedido |
| Resposta que não é JSON | ✅ nega (`invalid permission result`) e o agente segue |
| Servidor cai durante o pedido | ✅ nega (`Connection closed`) e o agente segue |
| Servidor não sobe | ✅ nega; o CLI sai com código 1 e **sem** `result` |
| Aprovação que demora 100 s | ✅ o CLI espera |
| Aprovação que demora 310 s | ✅ o CLI espera e executa depois da resposta |

**O que muda no Regente**

1. O executor precisa mandar `permissions.ask` para toda ferramenta liberada. Sem isso, uma regra `deny` de `Read` não teria efeito.
2. O `Bash` chega com `description` e, às vezes, `dangerouslyDisableSandbox: false`. A política precisa aceitar esse campo quando for `false`.
3. `Glob` e `Grep` existem no Linux quando citados em `--tools`.

**Não testado:** `cd` seguido de caminho relativo, redirecionamento do WebFetch e Glob sem `/` em subpastas.

**Confirmação pelo servidor inteiro** (`cmd/regente/integration_test.go`, 2 chamadas): o `Write` aprovado pela API criou o arquivo, o `Bash` negado não rodou e o agente terminou normalmente. Na primeira tentativa o modelo escolheu um caminho em `/tmp`, fora do workspace, e o próprio CLI recusou antes de consultar o aprovador.
