# ADR-004: SQLite (WAL) + sqlc + goose

- **Status:** Proposta
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

Estado do Hub: usuários, sessões, agentes, conversas, aprovações, auditoria (append-only, cerca de 100 mil eventos ou mais), workflows e checkpoints. São 2 usuários e um Hub. Queremos binário único, backup simples (um arquivo) e consultas tipadas.

## Opções consideradas

**Banco**

1. **SQLite em modo WAL**
   - Prós: zero operação, um arquivo, backup trivial. Leituras concorrentes com um escritor, o que é suficiente para 2 pessoas.
   - Contras: um escritor por vez; replicação e acesso remoto exigiriam mudar de banco.
2. **Postgres**
   - Prós: concorrência real, tipos ricos.
   - Contras: mais um serviço para instalar, atualizar, proteger e fazer backup. Exagero agora.

**Driver**

1. **`modernc.org/sqlite`** (Go puro)
   - Prós: sem CGO, cross-compile e build reprodutível simples.
   - Contras: um pouco mais lento que o driver em C.
2. **`mattn/go-sqlite3`** (CGO)
   - Prós: mais rápido.
   - Contras: exige toolchain C e complica o build e o CI.

**Acesso a dados**

1. **`sqlc`**: SQL escrito à mão gera Go tipado. Prós: SQL visível e revisável, sem reflexão e sem injeção. Contras: mais um gerador no fluxo.
2. **ORM (GORM, ent)**: menos SQL, mas consultas opacas e geração de SQL difícil de auditar.
3. **`database/sql` à mão**: sem dependências, porém muito boilerplate e erros de scan.

**Migrações**

1. **`goose`**: migrações em SQL versionadas, roda no boot, com suporte a `embed`.
2. **`golang-migrate`**: equivalente, com API mais verbosa.

## Decisão

**SQLite (WAL) com `modernc.org/sqlite`, `sqlc` e `goose`.**

- Duas pools: escrita com `MaxOpenConns=1` e leitura com várias conexões. `PRAGMA journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout` e `synchronous=NORMAL`.
- Migrações em `migrations/`, embutidas no binário e aplicadas no boot.
- Queries do `sqlc` ficam por módulo; o adapter é `repo_sqlite.go`.
- Os arquivos `*.db` estão no `.gitignore`. Permissão do arquivo: `0600`.

## Consequências

- (+) Build sem CGO, binário único e backup copiando um arquivo (via `VACUUM INTO` ou API de backup, com o banco aberto).
- (+) A tabela de auditoria pode ganhar triggers que bloqueiam `UPDATE`/`DELETE`, como defesa adicional ao hash encadeado.
- (−) Se o multiplayer crescer ou o Hub for acessado por mais pessoas, migrar para Postgres. O `sqlc` suporta os dois, o que reduz o custo.
- (−) Versões de `sqlc`, `goose` e do driver a fixar na Fase 1, com `govulncheck`.
