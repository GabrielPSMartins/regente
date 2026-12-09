# ADR-012: Auditoria append-only com cadeia HMAC-SHA256

- **Status:** Aceita (Gabriel, 2026-12-08; amigo: pendente)
- **Data:** 2026-12-08
- **Decisores:** Gabriel, amigo

## Contexto

O plano (seção 5.2) prevê `hash_n = SHA-256(hash_{n-1} || evento_n)`. Problema: quem tiver escrita no arquivo do banco consegue alterar um evento e **recalcular a cadeia inteira**, e a verificação continua passando.

## Opções consideradas

1. **SHA-256 simples:** detecta corrupção e edição ingênua, mas não um adversário que recalcula a cadeia.
2. **HMAC-SHA256 com chave fora do banco:** sem a chave não dá para produzir elos válidos. Custo: a chave precisa de backup, e a verificação exige a chave.
3. **SHA-256 + checkpoints externos:** forte, mas exige uma rotina de exportação da cabeça da cadeia para fora da máquina.

## Decisão

**Opção 2.**

- `hash_n = HMAC-SHA256(K_audit, hash_{n-1} ‖ canonical(evento_n))`, com `hash_0` = 32 bytes zero.
- `K_audit = HKDF-SHA256(chave_mestra, info="regente audit hmac v1")`. A chave mestra vem do `KeyProvider` (ADR-013) e nunca está no banco.
- **Forma canônica:** JSON de uma struct Go com campos em ordem fixa (`seq`, `ts` em UTC com nanossegundos, `actor`, `action`, `target`, `outcome`, `request_id`, `details` com chaves ordenadas). Mudar a forma canônica exige versão nova (`v2`) no `info` do HKDF e na coluna `chain_version`.
- **Append-only no banco:** triggers `BEFORE UPDATE` e `BEFORE DELETE` abortam. É defesa adicional: o HMAC é o que garante a integridade.
- **Ordem:** cada append roda numa transação `IMMEDIATE` no pool de escrita (uma conexão): lê o último elo, calcula e insere `seq = último + 1`.
- **Conteúdo:** `details` passa por saneamento (chaves com cara de segredo são redigidas, valores truncados em 512 caracteres). Nunca registrar segredos, só referências.
- **Verificação:** percorre a cadeia do início e informa o primeiro `seq` inválido. Roda sob demanda (`GET /api/audit/verify`) e periodicamente, e o resultado vai para o log e para a tela 10.
- O contrato de escrita (`auditlog.Logger`, `auditlog.Entry`) fica em `internal/platform/auditlog`, para que qualquer módulo audite sem importar o módulo `audit` (ADR-001).

## Consequências

- (+) Adulterar um evento, inserir no meio ou apagar invalida a cadeia, mesmo para quem tem o banco.
- (−) **Backup da chave mestra é obrigatório:** sem ela, a cadeia não pode ser verificada (e o cofre não pode ser lido). Documentar no runbook.
- (−) Apagar o **final** da cadeia (truncar) não é detectável só pela cadeia. Mitigação futura: exportar a cabeça periodicamente (opção 3, Fase 10).
