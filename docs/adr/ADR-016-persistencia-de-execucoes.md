# ADR-016: Persistir mensagens e o resumo de cada execução, não os deltas

- **Status:** Aceita (Gabriel, 2026-12-08; amigo: pendente)
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

Uma resposta gera centenas de eventos `text_delta`. O SQLite tem um único escritor (ADR-004).

## Opções consideradas

1. **Mensagens completas + resumo da execução** (status, motivo de término, uso, custo estimado, versão do CLI, `session_id`, tool calls). Deltas só trafegam pelo `/ws`.
2. Gravar todos os eventos: replay exato, mas centenas de escritas por resposta e muito espaço, sem uso claro hoje.

## Decisão

Opção 1. A mensagem do assistente é gravada ao fim do turno (ou parcial, marcada como interrompida, se cancelada). O `session_id` fica na conversa para o próximo `--resume`.

## Consequências

- (+) Escrita mínima; histórico e retomada completos.
- (−) Não dá para "reassistir" o streaming. Se precisarmos (depuração), um log opcional em arquivo resolve sem mexer no banco.
