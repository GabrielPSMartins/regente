package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
)

// Service gerencia agentes. Só o dono vê e altera os próprios agentes; o
// compartilhamento em canais chega na Fase 9 (ADR-005).
type Service struct {
	repo  Repository
	runs  ActiveRuns
	audit auditlog.Logger
	now   func() time.Time
}

// NewService cria o serviço.
func NewService(repo Repository, runs ActiveRuns, audit auditlog.Logger) *Service {
	return &Service{repo: repo, runs: runs, audit: audit, now: time.Now}
}

func (s *Service) record(ctx context.Context, userID, action, id string, err error, details map[string]string) error {
	out := auditlog.Success
	switch {
	case errors.Is(err, ErrForbidden):
		out = auditlog.Denied
	case err != nil:
		out = auditlog.Failure
	}
	aerr := s.audit.Record(ctx, auditlog.Entry{Actor: "user:" + userID, Action: action, Target: "agent:" + id, Outcome: out, Details: details})
	return errors.Join(err, aerr)
}

// Create cria um agente do usuário.
func (s *Service) Create(ctx context.Context, userID string, spec Spec) (Agent, error) {
	a, err := s.create(ctx, userID, spec)
	return a, s.record(ctx, userID, "agent.create", a.ID, err, map[string]string{"name": a.Name, "model": a.Model})
}

func (s *Service) create(ctx context.Context, userID string, spec Spec) (Agent, error) {
	spec, err := spec.normalize()
	if err != nil {
		return Agent{}, err
	}
	now := s.now().UTC()
	a := Agent{ID: newID(), Owner: userID, CreatedAt: now, UpdatedAt: now}
	a.apply(spec)
	if err := s.repo.Insert(ctx, a); err != nil {
		return Agent{}, err
	}
	return a, nil
}

// Get devolve um agente do usuário.
func (s *Service) Get(ctx context.Context, userID, id string) (Agent, error) {
	return s.owned(ctx, userID, id)
}

// GetForRun devolve o agente para o runtime, sem checar dono: quem chama
// (runtime) aplica a regra de dono e de runner (ADR-014).
func (s *Service) GetForRun(ctx context.Context, id string) (Agent, error) {
	return s.repo.Get(ctx, id)
}

// List devolve os agentes do usuário.
func (s *Service) List(ctx context.Context, userID string) ([]Agent, error) {
	return s.repo.ListByOwner(ctx, userID)
}

// Update substitui os campos editáveis.
func (s *Service) Update(ctx context.Context, userID, id string, spec Spec) (Agent, error) {
	a, changed, err := s.update(ctx, userID, id, spec)
	return a, s.record(ctx, userID, "agent.update", id, err, changed)
}

func (s *Service) update(ctx context.Context, userID, id string, spec Spec) (Agent, map[string]string, error) {
	a, err := s.owned(ctx, userID, id)
	if err != nil {
		return Agent{}, nil, err
	}
	spec, err = spec.normalize()
	if err != nil {
		return Agent{}, nil, err
	}
	before := a
	a.apply(spec)
	a.UpdatedAt = s.now().UTC()
	if err := s.repo.Update(ctx, a); err != nil {
		return Agent{}, nil, err
	}
	return a, diff(before, a), nil
}

// diff lista os campos alterados para a auditoria. Instruções entram só
// como "alterado" (podem ser longas).
func diff(a, b Agent) map[string]string {
	d := map[string]string{}
	set := func(k, x, y string) {
		if x != y {
			d[k] = x + " → " + y
		}
	}
	set("name", a.Name, b.Name)
	set("model", a.Model, b.Model)
	set("effort", a.Effort, b.Effort)
	set("tools", strings.Join(a.Tools, ","), strings.Join(b.Tools, ","))
	set("max_turns", fmt.Sprint(a.MaxTurns), fmt.Sprint(b.MaxTurns))
	set("max_duration", a.MaxDuration.String(), b.MaxDuration.String())
	if a.Description != b.Description {
		d["description"] = "alterada"
	}
	if a.Instructions != b.Instructions {
		d["instructions"] = "alteradas"
	}
	return d
}

// Delete apaga um agente do usuário.
func (s *Service) Delete(ctx context.Context, userID, id string) error {
	err := s.delete(ctx, userID, id)
	return s.record(ctx, userID, "agent.delete", id, err, nil)
}

func (s *Service) delete(ctx context.Context, userID, id string) error {
	if _, err := s.owned(ctx, userID, id); err != nil {
		return err
	}
	// Apagar o agente apaga as conversas em cascata; com uma execução em
	// andamento, ninguém mais conseguiria cancelá-la.
	if s.runs.AgentBusy(id) {
		return ErrBusy
	}
	return s.repo.Delete(ctx, id)
}

func (s *Service) owned(ctx context.Context, userID, id string) (Agent, error) {
	a, err := s.repo.Get(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	if a.Owner != userID {
		return Agent{}, ErrForbidden
	}
	return a, nil
}
