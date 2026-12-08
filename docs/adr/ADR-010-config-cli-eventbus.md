# ADR-010: Configuração por env + flags, subcomandos com `flag` da stdlib e desconexão de assinante lento no event bus

- **Status:** Aceita (Gabriel, 2026-12-08; amigo: pendente)
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

A Fase 1 monta o esqueleto do backend. Três escolhas estruturais aparecem antes do código:

1. de onde vem a configuração;
2. como o binário único expõe `serve`, `migrate`, `admin` etc.;
3. o que o event bus faz quando um assinante (por exemplo, uma aba do navegador travada) não consome rápido o bastante.

## Opções consideradas

**1. Configuração**

- **Env + flags** (flag > env > padrão)
  - Prós: zero dependência, fácil de validar e de testar (o loader recebe `getenv` e `args` como parâmetros, sem ler o ambiente global). Combina com o serviço systemd de usuário.
  - Contras: fica verboso se a configuração crescer muito.
- **TOML + env**
  - Prós: organizado para configurações grandes.
  - Contras: uma dependência a mais e um arquivo a mais para proteger. Hoje temos menos de 10 chaves.

**2. Subcomandos**

- **`flag` da stdlib** (um `FlagSet` por subcomando)
  - Prós: sem dependências; o comportamento fica explícito.
  - Contras: o help é mais simples e não há autocomplete.
- **`cobra`**
  - Prós: help e autocomplete prontos.
  - Contras: cerca de 5 dependências e mais superfície de supply chain.

**3. Assinante lento no event bus**

- **Desconectar o assinante quando o buffer dele enche**
  - Prós: o publicador (runner, auditoria) nunca bloqueia. O cliente se reconecta e retoma a partir do último evento recebido (Fase 5).
  - Contras: o cliente precisa saber retomar.
- **Descartar eventos antigos**
  - Contras: perde pedaços do texto em streaming sem que a UI perceba.
- **Bloquear o publicador**
  - Contras: um cliente lento travaria o agente e a auditoria. Rejeitado.

## Decisão

1. **Env + flags.** Variáveis com prefixo `REGENTE_`. Validação completa no boot: a falha é imediata e a mensagem diz qual chave está errada, **sem ecoar valores sensíveis**.
2. **`flag` da stdlib**, com um `FlagSet` por subcomando em `cmd/regente`.
3. **Desconexão do assinante lento.** Buffer limitado por assinante. Quando enche, o assinante é removido e o canal dele é fechado. O publicador nunca bloqueia. **Exceção:** consumidores críticos (auditoria, budget) **não** passam pelo bus com perda; eles gravam de forma síncrona pelo próprio port.

## Consequências

- (+) Fase 1 sem dependências além de SQLite e goose.
- (+) O bus não pode virar gargalo nem vetor de travamento.
- (−) A UI precisa implementar a retomada por último evento recebido (já previsto na Fase 5).
- (−) Se a configuração crescer (por exemplo, muitas regras de rede), reavaliar o TOML em novo ADR.
