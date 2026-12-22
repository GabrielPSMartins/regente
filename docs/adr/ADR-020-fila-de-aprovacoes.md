# ADR-020: Fila de aprovações — quem pede espera, e o que não foi aprovado é negado

- **Status:** Proposta (implementada)
- **Data:** 2026-12-22
- **Decisores:** Gabriel, amigo

## Contexto

Quando a política responde `ask`, uma pessoa decide. O CLI fica parado esperando a resposta do `permission_prompt`; no spike ele esperou 310 s ([relatório, §12](../spikes/claudecli.md)). O texto do pedido vem do modelo e pode ter sido manipulado.

## Opções consideradas

**Como a execução espera**
1. **Bloquear a chamada até a decisão:** simples, e a execução continua do mesmo ponto.
2. Encerrar a execução e retomar com `--resume` depois da decisão: aguenta horas de espera, mas gasta assinatura para reabrir a conversa e o modelo pode mudar de ideia.

**O que "aprovar e lembrar" cria**
1. **A menor regra que libera aquela ação** (comando exato, arquivo exato, pasta da busca, domínio exato), mostrada antes de aprovar.
2. Uma regra mais ampla sugerida (`go test *`): menos perguntas, mas a pessoa libera mais do que viu.

## Decisão

Opção 1 nas duas.

- **Prazo de 5 minutos.** Expirar, cancelar a execução, reiniciar o servidor ou falhar a auditoria nega a ação.
- **Uma única transição:** o banco só aceita sair de `pending` uma vez, e aprovar depois do prazo é recusado.
- **Só o dono do agente decide.** Pedido de outra pessoa responde como inexistente, e a tentativa é auditada.
- **"Lembrar" só é oferecido quando a regra teria efeito.** Comando composto ou uma regra `ask` que já vence só podem ser aprovados uma vez. Para ferramenta MCP, a regra vale para a ferramenta inteira.
- **Limites:** 20 pedidos pendentes por pessoa e 256 KiB por entrada. Acima disso o pedido é negado, nunca truncado.

## Consequências

- (+) Não há caminho em que a falta de resposta libere algo.
- (−) O tempo de espera conta na duração máxima da execução (15 min por padrão).
- (−) A entrada completa fica no banco, como as conversas. A auditoria guarda só a ferramenta e o id do pedido.
- (−) O status guarda a resposta da pessoa. Se a execução for cancelada no mesmo instante, a ação não roda mesmo aprovada: o que de fato foi liberado está no evento `tool.authorize` da auditoria.
- (−) Não há limpeza automática do histórico; apagar o agente apaga os pedidos dele.
- (−) A UI precisa dizer por extenso quando "lembrar" vale para a ferramenta inteira (escopo vazio).
- (−) A UI precisa mostrar a entrada inteira e deixar visíveis caracteres de controle e de direção de texto, que podem disfarçar um comando.
