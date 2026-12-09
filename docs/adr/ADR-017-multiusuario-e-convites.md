# ADR-017: Multiusuário — convite agora como próximo passo, login completo no futuro

- **Status:** Aceita como direção (Gabriel, 2026-12-08; amigo: pendente). Implementação adiada.
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

Hoje o Regente é usado por 2 pessoas que se conhecem. Cada uma já tem login próprio (usuário, senha argon2id e TOTP, ADR-011), e agentes, segredos, execuções e auditoria têm dono. A ideia é poder abrir para mais pessoas no futuro, cada uma com a própria assinatura Claude e as próprias configurações, sem nada ligado ao outro.

O que falta para isso:

1. **Entrada de pessoas novas:** hoje só o admin cria usuários pelo terminal (`regente admin create-user`).
2. **Perfil por pessoa:** modelo padrão, limites, orçamento e execuções simultâneas próprias (hoje é por agente ou global).
3. **Isolamento em relação a quem administra o Hub:** o Hub guarda a chave mestra; tecnicamente o admin conseguiria decifrar o cofre de todos e lê toda a auditoria. Aceitável entre amigos (threat model), não para terceiros.
4. **Execução na máquina de cada um:** Hub + Runner (Fase 9). Cada pessoa usa a própria assinatura, na própria máquina; o Hub nunca executa o pedido de alguém com a assinatura de outra pessoa nem centraliza logins (ADR-002, regras da Anthropic).

## Opções consideradas

1. **Cadastro aberto já:** maior superfície de ataque (abuso, verificação, recuperação de conta) sem necessidade hoje.
2. **Só CLI de admin para sempre:** não escala além de poucas pessoas.
3. **Por etapas: CLI hoje → convite → login completo.**

## Decisão

Opção 3.

- **Agora:** mantém `regente admin create-user`. Nada de cadastro pela web.
- **Próximo passo (convite):** o admin convida pela interface. O convite é um link de uso único, com validade curta e papel definido pelo admin; quem é convidado define a própria senha e cadastra o TOTP. Sem cadastro aberto. Convites, aceites e revogações são auditados.
- **Futuro ("login completo"):** uma experiência de autenticação caprichada: tela de login e onboarding na UI, passkeys (WebAuthn), recuperação de conta segura (códigos de recuperação), gerenciamento de sessões e dispositivos, e perfil com preferências por pessoa. Cadastro aberto, se um dia existir, só depois disso e com nova ADR.
- **Preparação já feita agora:** o runtime pergunta "qual runner atende o dono deste agente?" por um port (`RunnerRegistry`). Na Fase 3 a resposta vem da configuração local (um usuário por máquina); na Fase 9, do Runner de cada pessoa, sem mudar o resto.

**Gatilhos para retomar:** antes de convidar a 3ª pessoa; antes de expor o Hub fora do Tailscale; quando a UI (Fase 5) existir, para o convite.

**Antes de aceitar pessoas que não são de confiança total**, decidir (nova ADR) como tirar do admin a capacidade de ler o cofre dos outros: chave por pessoa, ou segredos guardados no Runner de cada um; e auditoria em que cada pessoa vê só a própria (o admin continua vendo eventos de segurança do Hub).

## Consequências

- (+) Nada do que existe precisa ser reescrito: tudo já tem dono; crescer é acrescentar.
- (+) Superfície de ataque mínima enquanto o uso é entre amigos.
- (−) Até o convite existir, cada pessoa nova depende do admin no terminal.
- (−) O isolamento em relação ao admin é uma decisão grande ainda em aberto.
