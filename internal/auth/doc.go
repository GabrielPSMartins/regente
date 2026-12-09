// Package auth cuida de usuários, senha (argon2id), TOTP, sessões e CSRF
// (ADR-011). Ports: UserRepository, SessionStore e Cipher (cifra do segredo
// TOTP); a auditoria entra pelo contrato auditlog.Logger.
package auth
