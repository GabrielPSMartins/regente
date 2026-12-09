// Package auditlog é o contrato de escrita da auditoria (ADR-012). Qualquer
// módulo registra ações por esta interface, sem importar o módulo audit
// (ADR-001); a implementação é ligada em cmd/regente.
package auditlog

import "context"

// Outcome é o resultado da ação auditada.
type Outcome string

// Resultados possíveis.
const (
	Success Outcome = "success" // a ação aconteceu
	Failure Outcome = "failure" // a ação falhou (erro, credencial inválida...)
	Denied  Outcome = "denied"  // a política ou um humano negou
)

// Entry é uma ação a registrar. Nunca coloque segredos em Details: registre
// referências (ids, nomes), não valores. Chaves com cara de segredo são
// redigidas e valores longos são truncados pela implementação.
type Entry struct {
	Actor   string            // quem: "user:<id>", "agent:<id>", "system"
	Action  string            // o quê: "auth.login", "vault.secret.read"...
	Target  string            // sobre o quê (opcional): "secret:<id>"
	Outcome Outcome           // resultado
	Details map[string]string // contexto adicional, sem segredos
}

// Logger grava entradas na auditoria. Record é síncrono: quando retorna nil,
// o evento está persistido e encadeado.
type Logger interface {
	Record(ctx context.Context, e Entry) error
}
