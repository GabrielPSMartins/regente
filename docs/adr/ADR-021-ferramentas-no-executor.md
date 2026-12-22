# ADR-021: Ferramentas no executor — toda chamada passa pelo Hub, por socket Unix

- **Status:** Proposta
- **Data:** 2026-12-22
- **Decisores:** Gabriel, amigo

## Contexto

A política (ADR-019) e as aprovações (ADR-020) precisam decidir cada ferramenta antes de ela rodar. O CLI pergunta a um servidor MCP (`--permission-prompt-tool`). O spike ([relatório, §12](../spikes/claudecli.md)) mostrou que ele só pergunta sobre tudo se `permissions.ask` listar as ferramentas, que falha do aprovador nega e que o `updatedInput` é respeitado.

## Opções consideradas

1. **Processo stdio (`regente mcp permission`) que fala com o Hub por socket Unix:** é o transporte testado no spike, com espera de 310 s. Nada novo escuta na rede.
2. Rota MCP por HTTP no Hub: sem processo extra, mas exporia o aprovador na mesma porta da API e o tempo de espera do CLI por HTTP não foi testado.
3. O processo stdio abrir o banco: evitaria o socket, mas daria a chave mestra a um filho do CLI.

## Decisão

Opção 1.

- **Lista `tools` por agente**, vazia por padrão (só conversa). Ter a ferramenta não a libera: só permite pedir.
- **Uma decisão por chamada**, no `runtime`: política → pessoa, se for o caso → política de novo → auditoria (`tool.authorize`). Qualquer erro nega.
- **Roda o que foi avaliado:** o caminho volta ao CLI absoluto e com os links resolvidos. Se ele mudar durante a espera, a ação é negada.
- **Socket por execução**, em diretório 0700, com token aleatório. O token vai no `mcp-config` (0600), nunca na linha de comando. Tudo é apagado no fim.
- **Ninguém escreve um arquivo `HEAD`.** Uma pasta com `HEAD`, `config`, `objects` e `refs` já é um repositório, e um simples `git status` executaria o que o `config` mandar. A política nega; `safe.bareRepository=explicit` fica como segunda camada, porque o git 2.34 a ignora.
- O executor `fake` percorre o mesmo caminho com `/tool Bash {"command":"ls"}`.

## Consequências

- (+) O Runner remoto (Fase 9) só precisa levar a mesma pergunta pela rede.
- (−) Um comando aprovado roda com o usuário do sistema: ele pode ler o que essa pessoa lê, inclusive o banco do Regente e o login do CLI. Aprovar Bash é confiar no comando. O isolamento real vem com o container (Fase 10).
- (−) Um `cd` aprovado muda onde o próximo comando roda. A regra de comando não vê o diretório.
- (−) A regra de domínio do WebFetch vale para a URL pedida. A documentação do CLI diz que ele não segue redirecionamento para outro host, exceto `www.`; não testamos.
- (−) Tirar uma ferramenta do agente vale a partir da próxima execução. Para cortar na hora, crie uma regra `deny` ou cancele a execução.
- (−) Se já houver no workspace um repositório git fora de uma pasta `.git` (`git init --bare x.git`), o agente pode alterar o `config` dele, e o git executaria. Criar um exige comando aprovado.
- (−) Um processo aprovado que crie a própria sessão (`setsid`) sobrevive ao fim da execução.
