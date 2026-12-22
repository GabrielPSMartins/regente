# ADR-019: Motor de política — negar vence, comando composto nunca é liberado por regra

- **Status:** Proposta (motor e simulador implementados na `feat/fase-4-policy`; nada ligado ao executor; aguarda aprovação de Gabriel e do amigo)
- **Data:** 2026-12-22
- **Decisores:** Gabriel, amigo

## Contexto

A Fase 4 dá ferramentas aos agentes. Cada chamada chega pelo `--permission-prompt-tool` com nome e entrada, e o Regente responde permitir, negar ou perguntar a uma pessoa. O texto da chamada vem do modelo, que pode estar sob prompt injection: a política o trata como hostil.

## Opções consideradas

**Precedência entre regras**
1. **A mais restritiva vence (`deny` > `ask` > `allow`):** a ordem não importa; acrescentar uma regra de negação nunca é anulado por outra.
2. A primeira que casar vence: flexível, mas reordenar muda a segurança em silêncio.
3. A mais específica vence: "mais específica" é ambígua entre globs.

**Comandos de shell**
1. **Liberar só comando simples:** qualquer metacaractere (`;`, `|`, `$`, aspas, redirecionamento...) impede a liberação por regra e vira pergunta.
2. Interpretar a gramática do shell: mais liberações automáticas, mas uma diferença entre o nosso parser e o bash vira falha de segurança.

## Decisão

Opção 1 nas duas.

- **Nível por agente**, usado quando nenhuma regra casa: `ask` (padrão) pergunta tudo; `workspace` libera ler e escrever arquivos no workspace e pergunta o resto. "Acesso total" fica para quando houver container (Fase 10).
- **Travas fixas**, que nenhuma regra afrouxa: caminho fora do workspace (links simbólicos resolvidos) ou com `..`, domínio em grafia não canônica (Unicode, IPv4 abreviado), ferramenta desconhecida sem regra, entrada malformada ou grande demais e escrita em `.claude`, `.mcp.json` e `.git` (o CLI e o git executam o que está ali).
- **Escopo da regra:** arquivos por glob relativo ao workspace, com `*`, `?` e `**` (`src/**`); buscas (Glob, Grep) por pasta inteira (`secrets/**`), e uma busca que parte de cima de uma pasta restrita pergunta; comando exato, ou prefixo com ` *` no fim (`go test *`); domínio exato ou `*.exemplo.com`. Vazio casa tudo.
- **Simulador** usa o mesmo código da decisão real.

## Consequências

- (+) Uma regra nova só pode ser entendida de um jeito, e negar é definitivo.
- (−) Comandos com aspas ou pipe sempre perguntam. É o preço de não interpretar shell.
- (−) `go test *` libera todos os argumentos, inclusive os perigosos (`-exec`). Preferir comandos exatos; a UI deve avisar.
- (−) Negar um comando não impede o mesmo efeito por outro caminho (`sh script.sh`). O que protege é o padrão perguntar, não a lista de negação.
- (−) Entre a decisão e a execução, um link simbólico pode mudar. O isolamento definitivo é o container.
- (−) Cada regra vale para uma ferramenta: negar `Read` numa pasta não nega `Grep` nela. A regra casa o caminho real, não o nome do link. `*.exemplo.com` não cobre `exemplo.com`, e a porta é ignorada.

## Antes de ligar ao executor

1. O aprovador devolve em `updatedInput` o caminho absoluto já resolvido, para o CLI usar exatamente o que foi avaliado.
2. Conferir no spike como o CLI trata links em buscas com curinga (`*/x`), caminhos relativos depois de `cd` e redirecionamentos do WebFetch.
3. Impedir que o git aceite o próprio workspace como repositório (`HEAD`, `config`, `refs` na raiz): `safe.bareRepository=explicit` no ambiente do processo.
4. Conferir a sintaxe de Glob do CLI (nome sem `/` casa em qualquer nível?) e se, no Linux, Glob e Grep só existem quando citados em `--tools`. Sem eles, o modelo busca por `find`/`grep` via Bash e as regras de busca não têm efeito.
