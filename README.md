# Regente

> Orquestrador de agentes Claude, escrito em Go, para uso pessoal de duas pessoas.
> "Regente" é nome provisório: quem rege conduz a orquestra.

**Status:** Fase 0 (fundamentos e prova de conceito). Ainda não há aplicação utilizável.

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
3. **Tudo auditado.** Login, mudança de política, execução, chamada de ferramenta e decisão de aprovação viram eventos num log com hash encadeado.
4. **Simples de operar.** Um binário único, banco SQLite, acesso local ou via Tailscale. Sem nuvem, sem cadastro público.

## Stack

| Parte | Escolha |
|---|---|
| Backend | Go (monólito modular, arquitetura hexagonal) |
| Banco | SQLite (WAL) + sqlc + goose |
| Execução de agentes | CLI oficial `claude -p` com saída `stream-json` |
| Integrações | MCP (o Regente é cliente **e** servidor MCP) |
| Frontend (previsto) | React + Vite + TypeScript + Tailwind, embutido no binário |

## Estrutura do repositório

| Caminho | O que tem |
|---|---|
| `cmd/regente/` | ponto de entrada: monta todas as dependências |
| `internal/` | um módulo por pasta (`agents`, `runtime`, `policy`, `approvals`, `audit`, `vault`, `mcp`...) |
| `spikes/` | código descartável de prova de conceito |
| `testdata/` | saídas reais do CLI usadas como referência nos testes |
| `docs/adr/` | decisões de arquitetura (ADRs) |
| `docs/threat-model.md` | modelo de ameaças |
| `docs/spikes/` | relatórios das provas de conceito |
| `CLAUDE.md` | regras para quem desenvolve com o Claude Code |

## Como rodar (desenvolvimento)

Requisitos: Go (versão em `go.mod`), `make`. O Claude Code (`claude`) logado na sua conta só é necessário para os spikes e testes de integração.

```sh
make tools   # instala golangci-lint e govulncheck nas versões fixadas
make check   # lint + testes + govulncheck + build (o mesmo que o CI)
make run     # compila e executa (hoje é só um esqueleto)
```

O CI **nunca** usa a assinatura Claude de ninguém: testes com o `claude` real rodam só localmente.

## Fluxo de trabalho

- `main`: versão estável.
- `development`: integração. Toda branch nova (`feat/...`, `docs/...`, `spike/...`) sai da `development` e volta para ela por PR. A `development` vai para a `main` ao fechar cada fase.
- Commits no padrão [Conventional Commits](https://www.conventionalcommits.org/).
- Decisões estruturais viram ADR antes do código.

## Roadmap

| Fase | Entrega |
|---|---|
| 0 | fundamentos, ADRs e prova de conceito do CLI ✅ |
| 1 | esqueleto do backend (config, log, banco, HTTP, event bus) |
| 2 | login com senha + TOTP, auditoria e cofre de segredos |
| 3 | runtime de agentes (conversa com streaming, retomar, cancelar) |
| 4 | política de permissões e caixa de aprovações |
| 5 | interface web |
| 6 | MCP (cliente e servidor) |
| 6.5 | Maestro |
| 7–10 | skills, workflows em grafo, multiplayer e hardening |

## Aviso

Projeto pessoal, não afiliado à Anthropic. "Claude" e "Claude Code" são marcas da Anthropic; o Regente apenas executa o Claude Code oficial, sem modificá-lo.
