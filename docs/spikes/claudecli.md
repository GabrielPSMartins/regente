# Spike `claudecli`: Go → `claude -p` → eventos

- **Data:** 2026-12-08 · **Fase:** 0 · **Código:** `spikes/claudecli/` (descartável)
- **CLI testado:** Claude Code **2.1.340**, autenticado com assinatura (`authMethod=claude.ai`, plano Pro)
- **Modelo usado:** `haiku` (`claude-haiku-5-5`) · **Execuções:** 6, cerca de 9 requisições ao modelo
- **Golden files:** `testdata/stream-json/v2.1.340/*.jsonl` (sanitizados, ver §7)
- **Fontes:** `claude --help` (2.1.340), https://code.claude.com/docs/en/cli-reference e https://code.claude.com/docs/en/headless, consultadas em 08/12/2026

## 1. Resumo

O caminho **Go → `claude -p` (assinatura) → `stream-json` → eventos** funciona. `--resume`, `--mcp-config`, `--allowedTools`, `--permission-prompt-tool` (allow e deny) e o cancelamento por grupo de processos funcionaram na primeira tentativa.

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
| `--input-format stream-json` | ⏳ existe no `--help`, não testada | multi-turno no mesmo processo: Fase 3 |
| `--json-schema` | ⏳ existe no `--help`, não testada | saída em `structured_output` (documentação): Fase 6.5/8 |
| `--append-system-prompt` | ⏳ existe no `--help`, não testada | — |
| `--append-system-prompt-file` | ⚠️ **documentada, mas fora do `--help`** | testar antes de usar |
| `--disallowedTools` | ⏳ existe, não testada | candidata a esconder ferramentas MCP (§6.2) |
| `--effort` | ⏳ existe, não testada | low/medium/high/xhigh/max. **Não estava no plano**: sugerir como campo do agente |
| `--max-budget-usd` | ⏳ existe, não testada | não se sabe se tem efeito com assinatura |
| `--permission-prompts host\|none` | ⏳ existe, não testada | `none` nega automaticamente sem esperar; útil como fallback seguro |
| `--restricted`, `--safe-mode`, `--no-session-persistence` | ⏳ existem, não testadas | candidatas ao isolamento da Fase 3 (§8) |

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
- O servidor só é chamado para ações **que precisariam de permissão**. Pela documentação, ferramentas em `--allowedTools` "execute without prompting", então não passariam por ele. A combinação das duas flags não foi testada no spike. Por isso, **no Regente, `--allowedTools` deve ficar vazio ou mínimo** e toda decisão deve passar pelo `permission_prompt` → `policy`.

## 9. Recomendações para a Fase 3

1. **Invocação padrão** (a validar):
   `claude -p --output-format stream-json --verbose --include-partial-messages --model <m> [--effort <e>] --setting-sources project --strict-mcp-config --mcp-config <tmp 0600> --tools <lista explícita> --permission-prompt-tool mcp__regente__permission_prompt [--resume <sid>] -- <prompt>`
2. Spike curto para **desativar a memória automática** e avaliar `--restricted` e `--safe-mode` com assinatura.
3. O **servidor MCP do Regente filtra `tools/list` por run** (o Maestro só vê as próprias ferramentas). `--allowedTools` não é controle de segurança.
4. O parser deve mapear: `stream_event.text_delta` → `TextDelta`; `content_block_start(tool_use)` + `assistant.tool_use` → `ToolCallStarted`; `user.tool_result` → `ToolCallFinished`; `rate_limit_event` → `RateLimitObserved`; `result` → `RunFinished{session_id, usage, total_cost_usd(list), permission_denials}`; fim sem `result` → `RunCancelled`/`RunFailed`.
5. Gravar `claude_code_version` em cada run e manter golden files por versão. Testar o parser contra todos os diretórios `v*`.
6. Adicionar `effort` ao modelo de agente.
7. O `budget` deve usar `rate_limit_event.unifiedWindows` para pausar antes de estourar a janela de 5 h/7 dias.
8. Ainda não testados: `--input-format stream-json` (multi-turno), `--json-schema`, `--append-system-prompt(-file)`, `--max-budget-usd` com assinatura e `--permission-prompts none`.
