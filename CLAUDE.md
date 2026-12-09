# CLAUDE.md — Regente

## O que é

Regente é um orquestrador de agentes Claude escrito em Go, usado por 2 pessoas (Gabriel e um amigo). Ele permite criar agentes (nome, instruções, modelo, permissões, skills, servidores MCP), conversar com eles, orquestrá-los em canais e workflows, e aprovar ou negar o que fazem, com auditoria imutável.

O **Maestro** é o agente manager: recebe o pedido, propõe um plano (DAG de tarefas com agentes e skills), espera a aprovação humana e coordena a execução usando **somente** as ferramentas MCP do próprio Regente (ADR-009).

- **Plano (fonte da verdade):** `plano_acao.md` na raiz. Por enquanto é **local e não versionado** (está em `.git/info/exclude`); o destino futuro é `docs/plano.md`. Se o arquivo não existir na sua máquina, peça ao Gabriel.
- **Decisões:** `docs/adr/` · **Ameaças:** `docs/threat-model.md` · **Spikes:** `docs/spikes/`
- **UI de referência (Figma):** https://www.figma.com/design/G5r1aow8P8gr27muWnnoaQ

Aqui o Claude Code é a **ferramenta de desenvolvimento**. Isso é diferente do Regente invocar `claude -p` como runtime dos agentes, mas os dois consomem a mesma assinatura: durante o desenvolvimento, use o executor `fake`.

## Regras inegociáveis

1. **Assinatura Claude.** Os agentes rodam invocando o CLI oficial `claude -p` já logado na máquina do **dono do agente**. O Regente **nunca** lê, copia, armazena ou repassa tokens OAuth ou credenciais do Claude Code, e **nunca** executa o pedido de uma pessoa usando a assinatura de outra. Arquitetura Hub + Runner (plano, seção 2). Plano B: adapter com API key, desligado por padrão.
2. **Segurança.** Deny-by-default. Processos **sempre** com argumentos em lista (`exec.CommandContext(ctx, bin, args...)`), nunca string de shell concatenada. Ambiente do processo limpo (allowlist de variáveis). Nada de segredo em log, erro ou resposta. Toda ação com efeito colateral gera evento de auditoria.
3. **Arquitetura.** Monólito modular, hexagonal (ports & adapters) por módulo. Composition root único em `cmd/regente/main.go`. Sem estado global (nada de `var` mutável em nível de pacote, nada de `init()` com efeito). Módulos só se falam por interfaces (ports).
4. **Não presuma flags do CLI `claude`.** Confirme com `claude --help` e a documentação oficial antes de usar qualquer flag. Se algo não existir ou se comportar diferente do plano, **pare e avise**. Estado atual em `docs/spikes/claudecli.md`.
5. **Git.** Conventional Commits (`feat:`, `fix:`, `chore:`, `docs:`, `test:`, `refactor:`, `ci:`). Uma branch por tema (`feat/<fase>-<tema>`, `docs/...`, `spike/...`). **Nunca** dar push nem abrir PR sem perguntar.

## Estrutura

```
cmd/regente/          composition root (serve | runner | mcp | migrate | admin)
internal/<módulo>/    um módulo por pasta (auth, agents, runtime, policy, approvals, ...)
internal/platform/    infraestrutura compartilhada (config, log, db, http, ws)
migrations/           migrações goose
testdata/stream-json/ golden files com saídas reais do CLI
spikes/               código descartável de prova de conceito (nunca importado por internal/)
docs/                 ADRs, threat model, relatórios de spike
```

### Arquivos dentro de cada módulo

| Arquivo | Conteúdo |
|---|---|
| `doc.go` | comentário do pacote: responsabilidade do módulo |
| `domain.go` | tipos e regras puras, sem I/O |
| `ports.go` | interfaces que o módulo expõe ou de que depende |
| `service.go` | casos de uso, que orquestram domínio e ports |
| `http.go` | handlers HTTP/WS (só traduzem entrada e saída e chamam o service) |
| `repo_sqlite.go` | adapter de persistência |
| `*_test.go` | testes junto do código; domínio com testes de tabela |

Um módulo **não** importa `internal/<outro-módulo>` diretamente para chamar a implementação: depende do port, e a ligação é feita em `cmd/regente/main.go`. Essa regra é verificada por `internal/archtest` (roda no `make test`): só `internal/platform` e `internal/eventbus` são compartilhados.

## Comandos

```sh
make fmt     # formata (gofmt + goimports)
make lint    # golangci-lint (gosec, errcheck, revive, gocritic, ...)
make test    # go test -race ./... (nunca chama o claude real)
make build   # binário em bin/regente
make run     # build + executa
make vuln    # govulncheck
make check   # tudo o que o CI roda
make tools   # instala golangci-lint e govulncheck nas versões fixadas
```

Testes que usam o `claude` real ficam atrás da build tag `integration` e **nunca** rodam no CI.

## Definition of Done de PR

- [ ] testes cobrindo regras novas
- [ ] eventos de auditoria para ações novas
- [ ] política aplicada a ferramentas novas
- [ ] sem segredo em log, erro ou resposta
- [ ] ADR/README atualizados se mudou decisão ou comportamento
- [ ] `make check` passando

## Modo de colaboração

- Comece toda tarefa em **plan mode**: mostre o plano e espere aprovação.
- Antes de cada decisão estrutural, apresente **alternativas com prós e contras** e uma recomendação; decisões estruturais viram ADR.
- **Explique o porquê** de cada arquivo e trecho relevante.
- Trabalhe em **passos pequenos** e mostre o resultado de cada um.
- Antes de rodar qualquer coisa que consuma a assinatura Claude, diga o que vai executar e quantas chamadas estima; prefira prompts curtos e `--model haiku`.
- Peça uma revisão de segurança do diff antes de PR.
- Depois de cada merge na `development`, rode o subagente **qa** (`.claude/agents/qa.md`): ele valida a branch numa cópia isolada e aponta documentação desatualizada. Atualize o README (status, progresso, configuração e API) no mesmo PR que muda comportamento.
