# ADR-001: Monólito modular com arquitetura hexagonal

- **Status:** Proposta
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

O Regente tem cerca de 14 módulos (auth, agents, runtime, policy, approvals, audit, vault, mcp...) e 2 usuários. Precisamos de:

- isolamento forte entre módulos sensíveis (vault, audit, policy), para revisar segurança por partes;
- trocar adapters sem mexer no domínio: o runtime precisa de `claudecli`, `anthropicapi` e `fake`;
- deploy trivial: binário único, serviço systemd de usuário;
- testabilidade do domínio sem banco, sem rede e sem `claude`.

## Opções consideradas

1. **Monólito modular + hexagonal (ports & adapters por módulo)**
   - Prós: um binário e um processo, sem latência de rede entre módulos. As fronteiras ficam explícitas por interface. O domínio é testável com fakes. Dá para extrair um módulo depois, se precisar (o Runner, por exemplo).
   - Contras: exige disciplina, porque o compilador não impede `internal/a` de importar `internal/b`. Gera mais arquivos e interfaces do que um CRUD direto.
2. **Microsserviços**
   - Prós: isolamento físico.
   - Contras: absurdo para 2 pessoas. Traz deploy, rede, observabilidade e autenticação entre serviços. Aumenta a superfície de ataque.
3. **Monólito em camadas tradicional** (handlers → services → repos globais)
   - Prós: mais simples no começo.
   - Contras: tende a acoplar tudo e a criar estado global. Trocar o executor de agentes vira refatoração ampla.

## Decisão

**Opção 1.** Regras:

- Cada módulo em `internal/<módulo>/` com `domain.go`, `ports.go`, `service.go`, `http.go`, `repo_sqlite.go`.
- **Composition root único** em `cmd/regente/main.go`: todas as dependências são construídas ali e injetadas por construtor.
- **Sem estado global:** nada de `var` mutável de pacote, nem `init()` com efeito colateral.
- Comunicação entre módulos **só por ports** (interfaces), ou por eventos no `eventbus`.
- Sem dependência circular.

## Consequências

- (+) O domínio de `policy`, `audit` e `workflows` pode ser testado com testes de tabela puros.
- (+) A separação Hub/Runner (ADR-002) vira trocar um adapter local por um remoto.
- (−) Mais boilerplate de interfaces. Mitigação: só criar um port quando houver mais de uma implementação ou a necessidade de isolar I/O.
- (−) A regra "módulo não importa módulo" não é verificada pelo compilador. **A fazer:** regra de `depguard` no `.golangci.yml` ou um teste de arquitetura (via `go list -deps`) na Fase 1.
- Atenção: o pacote `internal/runtime` sombreia o `runtime` da stdlib dentro dele próprio. Se precisar da stdlib lá, importe com alias.
