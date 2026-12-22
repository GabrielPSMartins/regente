# Architecture Decision Records

Toda decisão estrutural vira um ADR antes do código. Um ADR aprovado não é editado: se a decisão mudar, escreve-se um novo ADR que o substitui ("Substituída por ADR-0XX").

**Status possíveis:** Proposta → Aceita (por Gabriel **e** pelo amigo) · Rejeitada · Substituída.

| ADR | Título | Status |
|---|---|---|
| [001](ADR-001-monolito-modular-hexagonal.md) | Monólito modular + hexagonal | Proposta |
| [002](ADR-002-assinatura-via-cli-hub-runner.md) | Assinatura via CLI oficial, Hub/Runner, sem tokens | Proposta |
| [003](ADR-003-motor-de-workflow-proprio.md) | Motor de workflow próprio em Go vs. LangGraph | Proposta |
| [004](ADR-004-sqlite-sqlc-goose.md) | SQLite (WAL) + sqlc + goose | Proposta |
| [009](ADR-009-maestro.md) | Maestro: papel, ferramentas e plano aprovado | Proposta |
| [010](ADR-010-config-cli-eventbus.md) | Config env+flags, subcomandos com `flag`, assinante lento no bus | Aceita (Gabriel) |
| [011](ADR-011-autenticacao.md) | Autenticação: argon2id, TOTP próprio, sessões, CSRF | Aceita (Gabriel) |
| [012](ADR-012-auditoria-hmac.md) | Auditoria append-only com cadeia HMAC-SHA256 | Aceita (Gabriel) |
| [013](ADR-013-cofre-e-chave-mestra.md) | Cofre AES-256-GCM e chave mestra (keyring ou arquivo) | Aceita (Gabriel) |
| [014](ADR-014-runtime-claudecli.md) | Runtime: runner local do dono, chat sem ferramentas, processo isolado | Aceita (Gabriel) |
| [015](ADR-015-streaming-websocket.md) | Streaming via WebSocket (`coder/websocket`) | Aceita (Gabriel) |
| [016](ADR-016-persistencia-de-execucoes.md) | Persistir mensagens e resumo do run, não os deltas | Aceita (Gabriel) |
| [017](ADR-017-multiusuario-e-convites.md) | Multiusuário: convite como próximo passo, login completo no futuro | Aceita como direção (Gabriel) |
| [018](ADR-018-uso-e-orcamento.md) | Uso em registro próprio e orçamento conferido antes de executar | Aceita (Gabriel) |
| [019](ADR-019-motor-de-politica.md) | Motor de política: negar vence, comando composto nunca é liberado por regra | Aceita (Gabriel) |
| [020](ADR-020-fila-de-aprovacoes.md) | Fila de aprovações: quem pede espera, sem resposta é negado | Proposta |
| [021](ADR-021-ferramentas-no-executor.md) | Ferramentas no executor: toda chamada passa pelo Hub, por socket Unix | Proposta |

ADRs 005 a 008 estão previstos no plano (seção 13) e serão escritos nas fases correspondentes.

## Template

```markdown
# ADR-0XX: Título

- **Status:** Proposta
- **Data:** AAAA-MM-DD
- **Decisores:** Gabriel, <amigo>

## Contexto
O problema e as forças em jogo.

## Opções consideradas
1. Opção A: prós / contras
2. Opção B: prós / contras

## Decisão
O que foi escolhido e por quê.

## Consequências
O que fica mais fácil, o que fica mais difícil, o que precisa ser feito.
```
