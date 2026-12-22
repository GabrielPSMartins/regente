package budget

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
)

// Service registra o consumo e decide se uma execução pode começar.
type Service struct {
	repo      UsageRepository
	agents    AgentOwners
	audit     auditlog.Logger
	maxWindow float64
	log       *slog.Logger
	now       func() time.Time

	mu      sync.Mutex
	windows map[string]Windows // dono → última leitura (cada dono tem a própria assinatura)
}

// NewService cria o serviço. maxWindow (0 a 1) é a utilização das janelas da
// assinatura a partir da qual novas execuções são recusadas.
func NewService(repo UsageRepository, agents AgentOwners, audit auditlog.Logger, maxWindow float64, log *slog.Logger) *Service {
	return &Service{repo: repo, agents: agents, audit: audit, maxWindow: maxWindow, log: log, now: time.Now, windows: map[string]Windows{}}
}

// CheckStart recusa a execução se a assinatura está perto do limite ou se
// um limite mensal foi atingido. Erro de leitura também recusa.
func (s *Service) CheckStart(ctx context.Context, owner, agentID string) error {
	now := s.now()
	s.mu.Lock()
	w := s.windows[owner]
	s.mu.Unlock()
	if w.FiveHour.blocks(s.maxWindow, now) || w.SevenDay.blocks(s.maxWindow, now) {
		return ErrWindowExhausted
	}

	limits, err := s.repo.Limits(ctx, owner)
	if err != nil {
		return fmt.Errorf("orçamento: ler limites: %w", err)
	}
	if len(limits) == 0 {
		return nil
	}
	from, to := monthRange(now)
	total, agent, err := s.repo.Spent(ctx, owner, agentID, from, to)
	if err != nil {
		return fmt.Errorf("orçamento: somar uso: %w", err)
	}
	for _, l := range limits {
		if (l.AgentID == "" && exceeded(total, l.MonthlyUSD)) || (l.AgentID == agentID && exceeded(agent, l.MonthlyUSD)) {
			return ErrExceeded
		}
	}
	return nil
}

// RecordUsage grava o consumo de uma execução terminada.
func (s *Service) RecordUsage(ctx context.Context, r Record) error {
	if r.FinishedAt.IsZero() {
		r.FinishedAt = s.now()
	}
	return s.repo.AddUsage(ctx, r)
}

// ObserveWindows guarda a última leitura das janelas da assinatura do dono.
// Janela zerada = o CLI não informou: mantém a leitura anterior, para que um
// evento incompleto não libere execuções.
func (s *Service) ObserveWindows(owner string, fiveHour, sevenDay Window) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[owner]
	if fiveHour != (Window{}) {
		w.FiveHour = fiveHour
	}
	if sevenDay != (Window{}) {
		w.SevenDay = sevenDay
	}
	w.ObservedAt = s.now().UTC()
	s.windows[owner] = w
}

// Report devolve o consumo do usuário no mês ("AAAA-MM"; vazio = corrente).
func (s *Service) Report(ctx context.Context, userID, month string) (Report, error) {
	t, err := parseMonth(month, s.now())
	if err != nil {
		return Report{}, err
	}
	from, to := monthRange(t)
	r := Report{Month: from.Format(monthLayout)}
	if r.Agents, err = s.repo.UsageByAgent(ctx, userID, from, to); err != nil {
		return Report{}, err
	}
	for _, a := range r.Agents {
		r.Total.add(a.Totals)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if w, ok := s.windows[userID]; ok {
		r.Windows = &w
	}
	return r, nil
}

// Limits devolve os limites do usuário com o gasto do mês corrente.
func (s *Service) Limits(ctx context.Context, userID string) ([]Status, error) {
	limits, err := s.repo.Limits(ctx, userID)
	if err != nil {
		return nil, err
	}
	from, to := monthRange(s.now())
	usage, err := s.repo.UsageByAgent(ctx, userID, from, to)
	if err != nil {
		return nil, err
	}
	spent := map[string]float64{}
	for _, u := range usage {
		spent[u.AgentID] = u.CostUSD
		spent[""] += u.CostUSD
	}
	out := make([]Status, 0, len(limits))
	for _, l := range limits {
		sp := spent[l.AgentID]
		out = append(out, Status{Limit: l, SpentUSD: sp, Exceeded: exceeded(sp, l.MonthlyUSD)})
	}
	return out, nil
}

// SetLimit cria ou troca um limite. agentID vazio = total da pessoa.
func (s *Service) SetLimit(ctx context.Context, userID, agentID string, monthlyUSD float64) error {
	err := s.setLimit(ctx, userID, agentID, monthlyUSD)
	return s.record(ctx, userID, "budget.set", agentID, err,
		map[string]string{"monthly_usd": strconv.FormatFloat(monthlyUSD, 'f', -1, 64)})
}

func (s *Service) setLimit(ctx context.Context, userID, agentID string, monthlyUSD float64) error {
	if !validLimit(monthlyUSD) {
		return ErrInvalidLimit
	}
	if agentID != "" {
		owner, err := s.agents.OwnerOf(ctx, agentID)
		if err != nil {
			return err
		}
		if owner != userID {
			return ErrForbidden
		}
	}
	return s.repo.SetLimit(ctx, userID, Limit{AgentID: agentID, MonthlyUSD: monthlyUSD, UpdatedAt: s.now().UTC()})
}

// DeleteLimit remove um limite do usuário.
func (s *Service) DeleteLimit(ctx context.Context, userID, agentID string) error {
	err := s.repo.DeleteLimit(ctx, userID, agentID)
	return s.record(ctx, userID, "budget.delete", agentID, err, nil)
}

func (s *Service) record(ctx context.Context, userID, action, agentID string, err error, details map[string]string) error {
	out := auditlog.Success
	switch {
	case errors.Is(err, ErrForbidden):
		out = auditlog.Denied
	case err != nil:
		out = auditlog.Failure
	}
	target := "user:" + userID
	if agentID != "" {
		target = "agent:" + agentID
	}
	// A mudança já foi feita: audita mesmo que o cliente tenha desconectado.
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	aerr := s.audit.Record(actx, auditlog.Entry{Actor: "user:" + userID, Action: action, Target: target, Outcome: out, Details: details})
	if aerr != nil { // a resposta HTTP só mostra o erro de domínio; a falha da auditoria não pode sumir
		s.log.ErrorContext(ctx, "auditar orçamento", "action", action, "err", aerr)
	}
	return errors.Join(err, aerr)
}
