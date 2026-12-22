# ADR-018: Uso em registro próprio e orçamento conferido antes de cada execução

- **Status:** Proposta (implementada na `feat/fase-3-budget`; aguarda aprovação de Gabriel e do amigo)
- **Data:** 2026-12-22
- **Decisores:** Gabriel, amigo

## Contexto

O Regente precisa registrar o uso por execução, agente e pessoa, e impedir que os agentes esgotem a assinatura. Três fatos pesam:

1. `runs` é apagada em cascata com a conversa. Somar essa tabela faria o gasto "sumir" ao apagar uma conversa.
2. Com assinatura, `total_cost_usd` é **estimativa a preço de lista**, não cobrança. O limite real são as janelas de 5 h e de 7 dias, informadas pelo CLI em `rate_limit_event` (spike `claudecli`).
3. O consumo só é conhecido no fim da execução.

## Opções consideradas

1. **Somar `runs`:** sem tabela nova, mas o uso some com a conversa.
2. **Não apagar `runs` com a conversa:** mistura dado de conversa com contabilidade e deixa linhas órfãs.
3. **Registro próprio (`usage_records`), uma linha por execução, só com números:** uma escrita a mais por execução; apagar a conversa apaga o conteúdo, não o consumo.

Quando conferir o limite:

- **a. Antes de iniciar:** simples e previsível; a execução que cruza o limite termina.
- **b. Durante, cancelando no meio:** o CLI só informa o custo no fim, então seria uma estimativa nossa.

## Decisão

Opção 3 com conferência **a**.

- O runtime depende do port `UsageGate`: `CheckStart` antes de executar, `RecordUsage` ao terminar (gravação síncrona, fora do event bus, ADR-010) e `ObserveRateLimit` a cada `rate_limit`.
- **Limite mensal em US$ equivalente** (mês em UTC), opcional, por pessoa e por agente. Sem limite cadastrado, não há bloqueio por custo.
- **Proteção da assinatura:** se a última leitura de uma janela passou de `REGENTE_MAX_WINDOW_USAGE` (padrão 90%), novas execuções esperam o `resetsAt` dela. Fica em memória: depois de reiniciar, a primeira execução informa o valor de novo.
- Erro ao consultar o orçamento **bloqueia** a execução.
- Criar, alterar e remover limites é auditado; a recusa aparece como `run.start` negado.

## Consequências

- (+) O consumo sobrevive à exclusão de conversas e agentes.
- (−) O limite pode ser ultrapassado pela última execução, e por até `REGENTE_MAX_RUNS_PER_USER` execuções simultâneas.
- (−) Execução cancelada pode terminar sem o CLI informar o consumo. Ela é contada em `unmetered_runs`, para o total não parecer exato quando não é. **Consequência: quem cancela sempre antes do fim não é contido pelo limite mensal**; aí só valem as janelas da assinatura e o limite de execuções simultâneas.
- (−) O consumo se perde (com erro no log) se o banco ficar travado por mais de 5 s no fim da execução, ou se o Hub cair no meio dela.
- (−) O uso do Claude fora do Regente só aparece na próxima execução, pela leitura das janelas.
