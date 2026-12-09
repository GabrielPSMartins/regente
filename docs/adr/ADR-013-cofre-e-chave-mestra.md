# ADR-013: Cofre com AES-256-GCM e chave mestra no keyring do SO (ou arquivo, explícito)

- **Status:** Aceita (Gabriel, 2026-12-08; amigo: pendente)
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

O cofre guarda tokens de servidores MCP, a API key do plano B e os segredos de TOTP. A mesma chave mestra deriva a chave do HMAC da auditoria (ADR-012). A chave precisa ficar fora do banco.

## Opções consideradas

**Onde fica a chave mestra**

1. **Keyring do SO (Secret Service/GNOME Keyring), com arquivo como alternativa:** protegida pela sessão do usuário. O arquivo serve para máquinas sem keyring.
2. Só arquivo `0600`: simples, mas protege apenas contra vazamento do banco.
3. Passphrase no boot: a mais forte, mas impede rodar como serviço sem interação.

**Cifra**

1. **AES-256-GCM (stdlib):** AEAD, sem dependência.
2. `age`: ótimo para arquivos, mas é dependência a mais para cifrar campos curtos.

## Decisão

- **`KeyProvider`** com dois adapters: `keyring` (padrão, via `zalando/go-keyring`) e `file` (`$XDG_CONFIG_HOME/regente/master.key`, `0600`, diretório `0700`, **fora** da pasta de dados). A escolha é **explícita** (`REGENTE_KEY_SOURCE`), **sem fallback automático**: trocar de origem sozinho geraria uma chave nova e tornaria o cofre ilegível e a auditoria inverificável.
- **Impressão digital:** no primeiro boot, `HKDF(chave, "regente key-id v1")` truncado é gravado em `app_meta`. Se a chave apresentada depois não bater, **o Regente não sobe**.
- A chave mestra (32 bytes) **nunca é usada diretamente**: subchaves por HKDF-SHA256 (`regente vault aes v1`, `regente audit hmac v1`).
- **Cifra:** AES-256-GCM, nonce aleatório de 12 bytes por gravação, **AAD = id do segredo e versão**, o que impede trocar o ciphertext de um segredo pelo de outro no banco.
- A API do cofre **nunca devolve o valor**, só `Hint()` (os últimos 4 caracteres, se o segredo tiver 12 ou mais). Ler o valor só acontece dentro do processo, no ponto de uso (`secret.Secret.Reveal()`), e **todo acesso é auditado**.

## Consequências

- (+) Banco ou backup do banco vazado não expõe segredos.
- (+) Rodar como serviço systemd continua possível (keyring da sessão ou arquivo).
- (−) Uma dependência (`go-keyring`, que usa D-Bus no Linux).
- (−) **Backup da chave mestra é responsabilidade de cada um** (runbook). Perdê-la significa perder o cofre e a verificabilidade da auditoria.
- (−) Rotação da chave mestra (recifrar tudo) fica para a Fase 10.
