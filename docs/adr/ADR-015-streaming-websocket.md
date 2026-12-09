# ADR-015: Streaming para o cliente via WebSocket (`github.com/coder/websocket`)

- **Status:** Aceita (Gabriel, 2026-12-08; amigo: pendente)
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

Os eventos de uma execução (texto em pedaços, tool calls, fim) precisam chegar à UI em tempo real (meta: 1º token < 300 ms). Na Fase 9 os canais multiplayer precisam de envio e recebimento no mesmo canal.

## Opções consideradas

1. **WebSocket com `github.com/coder/websocket`**: bidirecional, API com `context.Context`, mantida, sem dependências transitivas. Uma dependência a mais.
2. WebSocket com `gorilla/websocket`: madura, mas API sem contexto e manutenção irregular.
3. SSE com a stdlib: zero dependências, mas só servidor→cliente; mensagens por POST; canais ficam mais trabalhosos.

## Decisão

WebSocket em `/ws` com `coder/websocket`. Autenticado pela sessão (cookie) e com verificação de `Origin` na abertura (o handshake é um GET, então o CSRF por cabeçalho não se aplica). Mensagens JSON pequenas; o cliente assina conversas específicas. Cliente lento é desconectado (mesma regra do event bus, ADR-010), nunca trava a execução.

## Consequências

- (+) Mesmo canal serve chat 1:1 agora e canais multiplayer depois.
- (−) Uma dependência; precisa de limites de tamanho de mensagem e de assinaturas por conexão.
