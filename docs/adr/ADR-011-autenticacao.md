# ADR-011: Autenticação — argon2id, TOTP próprio, sessões no servidor e CSRF em três camadas

- **Status:** Aceita (Gabriel, 2026-12-08; amigo: pendente)
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

Dois usuários conhecidos, sem cadastro público. O Hub controla agentes que executam ações na máquina e consomem a assinatura do dono, então a conta do Regente é um ativo de alto valor (threat model, A5).

## Opções consideradas

**Hash de senha**

1. **argon2id** (`golang.org/x/crypto/argon2`): resistente a GPU/ASIC; é o recomendado pela RFC 9106 e pela OWASP.
2. bcrypt: maduro, mas trunca em 72 bytes e é menos resistente a hardware dedicado.

**TOTP**

1. **Implementação própria** da RFC 6238 (HMAC-SHA1, 30 s, 6 dígitos): umas 40 linhas, testadas com os vetores oficiais da RFC e com fuzz. Nenhuma dependência.
2. `pquerna/otp`: menos código nosso, mas traz uma dependência, e a proteção contra reuso precisaria ser feita por nós de qualquer jeito.

**Sessão**

1. **Token aleatório no servidor** (SQLite): revogação imediata, lista de sessões na tela de Segurança.
2. JWT ou cookie assinado sem estado: não dá para revogar sem lista negra, e o conteúdo vaza no cliente.

**CSRF**

1. **`http.CrossOriginProtection` + `SameSite=Strict` + token por sessão**: três camadas.
2. Só as duas primeiras: mais simples, mas sem a camada extra.

## Decisão

- **argon2id** com `m=64 MiB, t=3, p=2`, salt de 16 bytes e chave de 32 bytes, em formato PHC (`$argon2id$v=19$m=65536,t=3,p=2$salt$hash`). Os parâmetros ficam no hash: dá para endurecer depois, rehashando no próximo login. Comparação em tempo constante.
- **TOTP próprio:** segredo de 20 bytes, janela de ±1 passo e **anti-replay** (guarda o último passo aceito por usuário; um código não vale duas vezes). O segredo do TOTP fica **cifrado** com a mesma construção do cofre (AES-256-GCM, ADR-013), mas com subchave própria (`regente auth totp aes v1`) e AAD amarrado ao id do usuário; nunca em texto puro.
- **Sessões:** token de 32 bytes de `crypto/rand` no cookie `__Host-regente_session` (`HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/`). **O banco guarda só o SHA-256 do token.** Expiração deslizante (12 h de inatividade, máximo de 7 dias), rotação a cada login e revogação no logout.
- **CSRF:** `http.CrossOriginProtection` (stdlib) em todas as rotas que mudam estado, `SameSite=Strict` e um token por sessão exigido no cabeçalho `X-CSRF-Token` em métodos que não sejam GET/HEAD.
- **Força bruta:** limite em memória por IP e por usuário, com bloqueio progressivo (backoff exponencial até 15 min). Toda falha é auditada. A mensagem de erro é sempre genérica ("credenciais inválidas"), sem dizer se o erro foi no usuário, na senha ou no TOTP.
- **Sem cadastro público:** usuários são criados só por `regente admin create-user` no terminal (a senha é digitada sem eco, e o QR do TOTP aparece no terminal).
- Papéis: `admin` e `member`, com checagem centralizada em middleware.

## Consequências

- (+) Banco vazado não entrega senhas (argon2id), sessões (só hash) nem segredos de TOTP (cifrados).
- (+) Uma dependência a menos (TOTP); `rsc.io/qr` só para desenhar o QR.
- (−) Cookie `Secure` exige contexto seguro: funciona em `http://localhost` nos navegadores modernos, mas o acesso remoto precisa de HTTPS (por exemplo, `tailscale serve`).
- (−) O rate limit em memória zera ao reiniciar. É aceitável para 2 usuários; a auditoria preserva o histórico.
