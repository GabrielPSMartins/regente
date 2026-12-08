# ADR-003: Motor de workflow próprio em Go vs. LangGraph

- **Status:** Proposta
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

Workflows (tela 05) e planos do Maestro (ADR-009) são grafos: estado tipado, nós de agente, skill, condição, paralelo/join e aprovação (interrupt), com checkpoint a cada passo para retomar e reexecutar. O LangGraph é a referência conceitual para isso, mas existe só em Python e JS. O Regente é Go e binário único.

## Opções consideradas

1. **Motor próprio em Go, inspirado nos conceitos do LangGraph**
   - Prós: mesmo processo e mesma linguagem. Política, aprovação, auditoria e orçamento são aplicados nativamente a cada nó. Um deploy só, sem nova superfície de ataque, e testável com o executor `fake`.
   - Contras: precisamos escrever e manter o motor (agendamento, checkpoints, paralelismo). Risco de crescer em complexidade.
2. **LangGraph como sidecar (Python) chamado pelo Hub**
   - Prós: motor maduro, com checkpointers e interrupts prontos.
   - Contras: segunda linguagem, segundo runtime e segundo deploy. Chamadas de agente teriam de voltar ao Regente para passar por política e auditoria, criando duplicidade de estado. Aumenta a superfície de supply chain (pip).
3. **Engine genérica de workflow (Temporal etc.)**
   - Prós: durabilidade industrial.
   - Contras: infraestrutura pesada (servidor separado). Exagero para 2 pessoas.

## Decisão

**Opção 1**, crescendo de forma incremental:

1. Primeiro: nós sequenciais, `condition` e `approval` (interrupt), com checkpoint persistido em SQLite a cada passo.
2. Depois: `parallel`/`join` com `errgroup` e semáforo.
3. Futuro: um nó `external` (HTTP) permite plugar um grafo LangGraph, se algum dia fizer sentido, sem mudar o motor.

## Consequências

- (+) Cada passo do grafo passa pelos mesmos ports (policy, approvals, audit, budget) que uma conversa comum.
- (+) Planos do Maestro e workflows salvos usam o mesmo motor.
- (−) Precisamos de testes de propriedade ("retomar de um checkpoint = rodar direto") desde o início.
- (−) Se o motor passar de um limite de complexidade razoável, reavaliar a opção 2 em novo ADR.
