package audit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

// ChainVersion identifica a forma canônica e o esquema de hash (ADR-012).
const ChainVersion = 1

// TimeLayout é o formato fixo do timestamp na forma canônica (sem cortar zeros).
const TimeLayout = "2006-01-02T15:04:05.000000000Z"

// Limites de saneamento.
const (
	maxDetails     = 32
	maxValueLen    = 512
	maxFieldLength = 200
)

// HashSize é o tamanho de cada elo da cadeia.
const HashSize = sha256.Size

var actionPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)*$`)

// Event é um evento persistido e encadeado.
type Event struct {
	Seq       int64
	Time      time.Time
	Actor     string
	Action    string
	Target    string
	Outcome   auditlog.Outcome
	RequestID string
	Details   map[string]string
	Version   int
	PrevHash  []byte
	Hash      []byte
}

// Head é o último elo da cadeia (Seq 0 e hash zero quando vazia).
type Head struct {
	Seq  int64
	Hash []byte
}

// GenesisHash é o elo anterior ao primeiro evento.
func GenesisHash() []byte { return make([]byte, HashSize) }

// newEvent valida e saneia a entrada e monta o próximo evento da cadeia.
func newEvent(e auditlog.Entry, head Head, now time.Time, requestID string, key []byte) (Event, error) {
	if err := validate(e); err != nil {
		return Event{}, err
	}
	ev := Event{
		Seq:       head.Seq + 1,
		Time:      now.UTC().Truncate(time.Nanosecond),
		Actor:     e.Actor,
		Action:    e.Action,
		Target:    e.Target,
		Outcome:   e.Outcome,
		RequestID: requestID,
		Details:   sanitize(e.Details),
		Version:   ChainVersion,
		PrevHash:  head.Hash,
	}
	h, err := computeHash(key, ev)
	if err != nil {
		return Event{}, err
	}
	ev.Hash = h
	return ev, nil
}

func validate(e auditlog.Entry) error {
	var errs []error
	if e.Actor == "" || len(e.Actor) > maxFieldLength {
		errs = append(errs, errors.New("actor obrigatório (até 200 caracteres)"))
	}
	if !actionPattern.MatchString(e.Action) || len(e.Action) > maxFieldLength {
		errs = append(errs, fmt.Errorf("action %q inválida (ex.: auth.login)", e.Action))
	}
	if len(e.Target) > maxFieldLength {
		errs = append(errs, errors.New("target com mais de 200 caracteres"))
	}
	switch e.Outcome {
	case auditlog.Success, auditlog.Failure, auditlog.Denied:
	default:
		errs = append(errs, fmt.Errorf("outcome %q inválido", e.Outcome))
	}
	if len(e.Details) > maxDetails {
		errs = append(errs, fmt.Errorf("details com mais de %d campos", maxDetails))
	}
	return errors.Join(errs...)
}

// sanitize redige campos com cara de segredo e trunca valores longos.
// Sempre devolve um mapa não nulo, para a forma canônica ser estável.
func sanitize(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		switch {
		case secret.LooksSensitive(k):
			v = secret.Redacted
		case len(v) > maxValueLen:
			cut := maxValueLen
			for cut > 0 && !utf8.RuneStart(v[cut]) {
				cut--
			}
			v = v[:cut] + "…"
		}
		out[k] = v
	}
	return out
}

// canonical é a forma serializada que entra no HMAC. A ordem dos campos é a
// da struct; as chaves de Details saem ordenadas (encoding/json ordena mapas).
type canonical struct {
	V         int               `json:"v"`
	Seq       int64             `json:"seq"`
	TS        string            `json:"ts"`
	Actor     string            `json:"actor"`
	Action    string            `json:"action"`
	Target    string            `json:"target"`
	Outcome   string            `json:"outcome"`
	RequestID string            `json:"request_id"`
	Details   map[string]string `json:"details"`
}

func canonicalBytes(ev Event) ([]byte, error) {
	d := ev.Details
	if d == nil {
		d = map[string]string{}
	}
	return json.Marshal(canonical{
		V: ev.Version, Seq: ev.Seq, TS: ev.Time.UTC().Format(TimeLayout),
		Actor: ev.Actor, Action: ev.Action, Target: ev.Target, Outcome: string(ev.Outcome),
		RequestID: ev.RequestID, Details: d,
	})
}

// computeHash = HMAC-SHA256(key, prev ‖ canonical(ev)).
func computeHash(key []byte, ev Event) ([]byte, error) {
	if len(ev.PrevHash) != HashSize {
		return nil, errors.New("elo anterior com tamanho inválido")
	}
	c, err := canonicalBytes(ev)
	if err != nil {
		return nil, fmt.Errorf("forma canônica: %w", err)
	}
	m := hmac.New(sha256.New, key)
	m.Write(ev.PrevHash)
	m.Write(c)
	return m.Sum(nil), nil
}

// Verification é o resultado de uma verificação da cadeia.
type Verification struct {
	OK         bool      `json:"ok"`
	Checked    int64     `json:"checked"`             // eventos verificados
	FirstBad   int64     `json:"first_bad,omitempty"` // seq do primeiro problema
	Reason     string    `json:"reason,omitempty"`    // descrição curta, sem conteúdo do evento
	VerifiedAt time.Time `json:"verified_at"`
}

// verifier percorre a cadeia em ordem e para no primeiro problema.
type verifier struct {
	key  []byte
	prev []byte
	next int64
	res  Verification
}

func newVerifier(key []byte) *verifier {
	return &verifier{key: key, prev: GenesisHash(), next: 1, res: Verification{OK: true}}
}

// errStop interrompe a varredura depois do primeiro problema.
var errStop = errors.New("parar")

func (v *verifier) check(ev Event) error {
	fail := func(reason string) error {
		v.res.OK, v.res.FirstBad, v.res.Reason = false, ev.Seq, reason
		return errStop
	}
	switch {
	case ev.Seq != v.next:
		v.res.OK, v.res.FirstBad, v.res.Reason = false, v.next, fmt.Sprintf("sequência quebrada: esperado %d, encontrado %d", v.next, ev.Seq)
		return errStop
	case ev.Version != ChainVersion:
		return fail(fmt.Sprintf("versão de cadeia desconhecida: %d", ev.Version))
	case !hmac.Equal(ev.PrevHash, v.prev):
		return fail("elo anterior não confere")
	}
	h, err := computeHash(v.key, ev)
	if err != nil {
		return fail("não foi possível recalcular o hash")
	}
	if !hmac.Equal(h, ev.Hash) {
		return fail("hash não confere (evento alterado ou chave diferente)")
	}
	v.prev, v.next = ev.Hash, ev.Seq+1
	v.res.Checked++
	return nil
}
