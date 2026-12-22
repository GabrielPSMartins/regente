package approvals

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
)

// Service guarda os pedidos e acorda quem espera por eles.
type Service struct {
	repo  Repository
	rules Rules
	audit auditlog.Logger
	log   *slog.Logger
	now   func() time.Time
	ttl   time.Duration

	mu      sync.Mutex
	waiters map[string]chan bool // id -> liberado?
}

// NewService cria o serviço. ttl <= 0 usa DefaultTTL.
func NewService(repo Repository, rules Rules, ttl time.Duration, audit auditlog.Logger, log *slog.Logger) *Service {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Service{repo: repo, rules: rules, audit: audit, log: log, now: time.Now, ttl: ttl, waiters: map[string]chan bool{}}
}

// Recover encerra pedidos de um processo anterior: quem esperava morreu.
func (s *Service) Recover(ctx context.Context) error {
	n, err := s.repo.ExpireAll(ctx, s.now().UTC())
	if err != nil || n == 0 {
		return err
	}
	return s.audit.Record(ctx, auditlog.Entry{Actor: "system", Action: "approval.expire", Outcome: auditlog.Denied,
		Details: map[string]string{"reason": "reinício do servidor", "count": strconv.FormatInt(n, 10)}})
}

// Ask cria o pedido, avisa por created (opcional) e bloqueia até a decisão,
// o prazo ou o fim de ctx. Só Approved com erro nil libera a ação.
func (s *Service) Ask(ctx context.Context, req Request, created func(Approval)) (Status, error) {
	if !req.valid() {
		return Denied, ErrBadRequest
	}
	now := s.now().UTC()
	a := Approval{
		ID: newID(), OwnerID: req.OwnerID, AgentID: req.AgentID, RunID: req.RunID, Tool: req.Tool, Input: req.Input,
		Reason: req.Reason, RememberScope: req.RememberScope, Status: Pending, CreatedAt: now, ExpiresAt: now.Add(s.ttl),
	}
	// Registrado antes do Insert: a decisão pode chegar logo em seguida.
	ch := make(chan bool, 1)
	s.mu.Lock()
	s.waiters[a.ID] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiters, a.ID)
		s.mu.Unlock()
	}()

	if err := s.repo.Insert(ctx, a); err != nil {
		return Denied, err
	}
	timer := time.NewTimer(s.ttl)
	defer timer.Stop()
	if err := s.record(ctx, "agent:"+a.AgentID, "approval.request", a, auditlog.Success, nil); err != nil {
		return s.abandon(ctx, a, Cancelled, ch), err // sem auditoria, não executa
	}
	if created != nil {
		created(a)
	}
	select {
	case ok := <-ch:
		return statusOf(ok), nil
	case <-timer.C:
		return s.abandon(ctx, a, Expired, ch), nil
	case <-ctx.Done():
		s.abandon(ctx, a, Cancelled, ch)
		return Cancelled, ctx.Err() // mesmo se aprovado agora: não há mais quem execute
	}
}

// abandon encerra um pedido sem decisão. Se a pessoa decidiu no mesmo
// instante, vale a decisão dela.
func (s *Service) abandon(ctx context.Context, a Approval, st Status, ch <-chan bool) Status {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := s.repo.Finish(fctx, a.ID, st, s.now().UTC())
	switch {
	case errors.Is(err, ErrNotPending):
		select {
		case ok := <-ch: // Decide sempre avisa depois de um Finish com sucesso
			return statusOf(ok)
		case <-fctx.Done():
			return Denied
		}
	case err != nil:
		s.log.ErrorContext(ctx, "encerrar aprovação", "approval_id", a.ID, "err", err)
		return Denied
	}
	action := "approval.cancel"
	if st == Expired {
		action = "approval.expire"
	}
	_ = s.record(ctx, "system", action, a, auditlog.Denied, nil) // já negado; record registra a falha no log
	return st
}

// Decide grava a resposta da pessoa e acorda a execução.
func (s *Service) Decide(ctx context.Context, userID, id string, d Decision) (Decided, error) {
	a, err := s.Get(ctx, userID, id)
	if err == nil && d.Remember && (!d.Approve || a.RememberScope == nil) {
		err = ErrCannotRemember
	}
	st := statusOf(d.Approve)
	now := s.now().UTC()
	if err == nil {
		err = s.repo.Finish(ctx, id, st, now)
	}
	details := map[string]string{"decision": string(st), "remember": strconv.FormatBool(d.Remember)}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Decided{}, err // id inexistente: nada a auditar
		}
		out := auditlog.Failure
		if errors.Is(err, ErrForbidden) {
			out = auditlog.Denied
		}
		a.ID = id
		return Decided{}, errors.Join(err, s.record(ctx, "user:"+userID, "approval.decide", a, out, details))
	}
	a.Status, a.DecidedAt = st, &now
	if err := s.record(ctx, "user:"+userID, "approval.decide", a, auditlog.Success, details); err != nil {
		s.wake(id, false) // sem auditoria, não executa
		return Decided{}, err
	}
	res := Decided{Approval: a}
	if d.Remember {
		// A decisão já vale: o cliente desconectar não pode perder a regra.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if res.RuleID, err = s.rules.Allow(rctx, userID, a.AgentID, a.Tool, *a.RememberScope); err != nil {
			s.log.WarnContext(ctx, "lembrar aprovação", "approval_id", id, "err", err)
			res.RuleID, res.RuleError = "", "aprovado só desta vez: não foi possível criar a regra"
		}
	}
	s.wake(id, d.Approve)
	return res, nil
}

func (s *Service) wake(id string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.waiters[id]; ch != nil {
		select {
		case ch <- ok:
		default: // Finish só tem sucesso uma vez; não acontece
		}
	}
}

// Get devolve um pedido da pessoa, com a entrada completa.
func (s *Service) Get(ctx context.Context, userID, id string) (Approval, error) {
	a, err := s.repo.Get(ctx, id)
	if err != nil {
		return Approval{}, err
	}
	if a.OwnerID != userID {
		return Approval{}, ErrForbidden
	}
	return a, nil
}

// List devolve os pedidos da pessoa, sem a entrada.
func (s *Service) List(ctx context.Context, userID string, onlyPending bool) ([]Approval, error) {
	return s.repo.List(ctx, userID, onlyPending, maxList)
}

func statusOf(ok bool) Status {
	if ok {
		return Approved
	}
	return Denied
}

// record audita sem a entrada da ferramenta, que pode ter conteúdo sensível:
// o id leva ao pedido completo.
func (s *Service) record(ctx context.Context, actor, action string, a Approval, out auditlog.Outcome, details map[string]string) error {
	d := map[string]string{}
	for k, v := range details {
		d[k] = v
	}
	if a.Tool != "" {
		d["tool"], d["agent_id"], d["run_id"] = a.Tool, a.AgentID, a.RunID
	}
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := s.audit.Record(actx, auditlog.Entry{Actor: actor, Action: action, Target: "approval:" + a.ID, Outcome: out, Details: d})
	if err != nil {
		s.log.ErrorContext(ctx, "auditar aprovação", "action", action, "approval_id", a.ID, "err", err)
	}
	return err
}
