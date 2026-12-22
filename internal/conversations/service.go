package conversations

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

// persistTimeout limita gravações que não podem ser abandonadas quando o
// cliente desconecta (auditoria, mensagem de uma execução já iniciada).
const persistTimeout = 5 * time.Second

// MaxPage limita mensagens e conversas por página.
const MaxPage = 500

// Service implementa os casos de uso de conversa.
type Service struct {
	repo   Repository
	agents AgentOwners
	runs   Runs
	audit  auditlog.Logger
	log    *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	active   map[string]string // conversa → execução em andamento ("" = reservada)
	stopping bool
	wg       sync.WaitGroup
}

// NewService cria o serviço.
func NewService(repo Repository, agents AgentOwners, runs Runs, audit auditlog.Logger, log *slog.Logger) *Service {
	return &Service{repo: repo, agents: agents, runs: runs, audit: audit, log: log, now: time.Now, active: map[string]string{}}
}

// Recover marca como interrompidas execuções que ficaram abertas porque o
// Hub caiu. Chamar na inicialização, antes de aceitar requisições.
func (s *Service) Recover(ctx context.Context) error {
	n, err := s.repo.InterruptRunning(ctx, s.now().UTC())
	if err != nil {
		return fmt.Errorf("conversas: recuperar execuções: %w", err)
	}
	if n > 0 {
		s.log.WarnContext(ctx, "execuções interrompidas por queda do Hub", "count", n)
	}
	return nil
}

func (s *Service) record(ctx context.Context, userID, action, target string, err error, details map[string]string) error {
	out := auditlog.Success
	switch {
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrNoRunner), errors.Is(err, ErrTooManyRuns),
		errors.Is(err, ErrOverBudget), errors.Is(err, ErrUsageWindow):
		out = auditlog.Denied
	case err != nil:
		out = auditlog.Failure
	}
	// A ação já aconteceu: audita mesmo que o cliente tenha desconectado.
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	aerr := s.audit.Record(actx, auditlog.Entry{Actor: "user:" + userID, Action: action, Target: target, Outcome: out, Details: details})
	if aerr != nil { // a resposta HTTP só mostra o erro de domínio; a falha da auditoria não pode sumir
		s.log.ErrorContext(ctx, "auditar conversa", "action", action, "err", aerr)
	}
	return errors.Join(err, aerr)
}

// Create abre uma conversa com um agente do usuário.
func (s *Service) Create(ctx context.Context, userID, agentID, title string) (Conversation, error) {
	c, err := s.create(ctx, userID, agentID, title)
	return c, s.record(ctx, userID, "conversation.create", "conversation:"+c.ID, err, map[string]string{"agent_id": agentID})
}

func (s *Service) create(ctx context.Context, userID, agentID, title string) (Conversation, error) {
	title, err := cleanTitle(title)
	if err != nil {
		return Conversation{}, err
	}
	owner, err := s.agents.OwnerOf(ctx, agentID)
	if err != nil {
		return Conversation{}, err
	}
	if owner != userID {
		return Conversation{}, ErrForbidden
	}
	now := s.now().UTC()
	c := Conversation{ID: newID(), Owner: userID, AgentID: agentID, Title: title, CreatedAt: now, UpdatedAt: now}
	return c, s.repo.CreateConversation(ctx, c)
}

// Get devolve a conversa e uma página de mensagens (seq > afterSeq).
func (s *Service) Get(ctx context.Context, userID, id string, afterSeq, limit int) (Conversation, []Message, error) {
	c, err := s.owned(ctx, userID, id)
	if err != nil {
		return Conversation{}, nil, err
	}
	if limit <= 0 || limit > MaxPage {
		limit = MaxPage
	}
	ms, err := s.repo.Messages(ctx, id, max(afterSeq, 0), limit)
	return c, ms, err
}

// List devolve as conversas do usuário, mais recentes primeiro.
func (s *Service) List(ctx context.Context, userID string) ([]Conversation, error) {
	cs, err := s.repo.ListConversations(ctx, userID, MaxPage)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range cs {
		cs[i].ActiveRunID = s.active[cs[i].ID]
	}
	return cs, nil
}

// Delete apaga a conversa (não pode haver resposta em andamento).
func (s *Service) Delete(ctx context.Context, userID, id string) error {
	err := s.delete(ctx, userID, id)
	return s.record(ctx, userID, "conversation.delete", "conversation:"+id, err, nil)
}

func (s *Service) delete(ctx context.Context, userID, id string) error {
	if _, err := s.owned(ctx, userID, id); err != nil {
		return err
	}
	// Reserva a conversa enquanto apaga: um Send concorrente recebe ErrBusy
	// em vez de iniciar uma execução numa conversa que está sumindo.
	if err := s.reserve(id); err != nil {
		return err
	}
	defer s.wg.Done()
	defer s.unreserve(id)
	return s.repo.DeleteConversation(ctx, id)
}

// Send grava a mensagem do usuário e inicia a resposta do agente. Os
// eventos saem no tópico Topic(convID); a resposta final é gravada ao fim.
func (s *Service) Send(ctx context.Context, userID, convID, content string) (Message, string, error) {
	m, runID, err := s.send(ctx, userID, convID, content)
	return m, runID, s.record(ctx, userID, "conversation.message", "conversation:"+convID, err,
		map[string]string{"run_id": runID, "chars": strconv.Itoa(len([]rune(content)))})
}

func (s *Service) send(ctx context.Context, userID, convID, content string) (Message, string, error) {
	c, err := s.owned(ctx, userID, convID)
	if err != nil {
		return Message{}, "", err
	}
	if err := s.reserve(convID); err != nil {
		return Message{}, "", err
	}
	runID, wait, err := s.runs.Start(ctx, RunRequest{
		UserID: userID, AgentID: c.AgentID, Prompt: content, ResumeSessionID: c.SessionID,
		ResumeExecutor: c.SessionExecutor, Topic: Topic(convID),
	})
	if err != nil {
		s.unreserve(convID)
		s.wg.Done()
		return Message{}, "", err
	}

	// A partir daqui a execução existe: a finalização roda mesmo que algo
	// abaixo falhe, para nunca deixar a conversa travada como "ocupada".
	s.mu.Lock()
	s.active[convID] = runID
	s.mu.Unlock()
	now := s.now().UTC()
	bg := context.WithoutCancel(ctx)
	pctx, cancel := context.WithTimeout(bg, persistTimeout)
	defer cancel()

	msg, err := s.repo.AppendMessage(pctx, Message{ID: newID(), ConversationID: convID, Role: RoleUser, Content: content,
		RunID: runID, Status: MessageComplete, CreatedAt: now})
	if err == nil {
		err = s.repo.CreateRun(pctx, RunRecord{ID: runID, ConversationID: convID, AgentID: c.AgentID, Owner: userID,
			Status: "running", StartedAt: now})
	}
	if err == nil && c.Title == "" {
		c.Title, c.UpdatedAt = titleFrom(content), now
		err = s.repo.UpdateConversation(pctx, c)
	}
	go s.finish(bg, c, runID, wait)
	if err != nil {
		_ = s.runs.Cancel(bg, userID, runID)
		return Message{}, runID, err
	}
	return msg, runID, nil
}

// finish espera o fim da execução e grava a resposta e o resumo.
func (s *Service) finish(ctx context.Context, c Conversation, runID string, wait func() RunResult) {
	defer s.wg.Done()
	defer s.unreserve(c.ID)
	res := wait()
	now := s.now().UTC()

	status := MessageComplete
	content := res.Result
	switch {
	case res.Status != "completed" && content == "":
		status, content = MessageFailed, res.Error
		if content == "" {
			content = "(resposta " + res.Status + ")"
		}
	case res.Partial || res.Status != "completed":
		status = MessagePartial
	}
	if _, err := s.repo.AppendMessage(ctx, Message{ID: newID(), ConversationID: c.ID, Role: RoleAssistant, Content: content,
		RunID: runID, Status: status, CreatedAt: now}); err != nil {
		s.log.ErrorContext(ctx, "gravar resposta", "conversation_id", c.ID, "run_id", runID, "err", err)
	}
	if err := s.repo.FinishRun(ctx, RunRecord{ID: runID, Status: res.Status, Error: res.Error, SessionID: res.SessionID,
		Model: res.Model, CLIVersion: res.CLIVersion, Usage: res.Usage, CostUSD: res.CostUSD, NumTurns: res.NumTurns,
		DurationMS: res.DurationMS, FinishedAt: now}); err != nil {
		s.log.ErrorContext(ctx, "gravar execução", "run_id", runID, "err", err)
	}
	// O título pode ter sido definido em send; relê para não sobrescrever.
	cur, err := s.repo.Conversation(ctx, c.ID)
	if err != nil {
		return // conversa apagada no meio: nada a atualizar
	}
	if res.SessionID != "" {
		cur.SessionID, cur.SessionExecutor = res.SessionID, res.Executor
	}
	cur.UpdatedAt = now
	if err := s.repo.UpdateConversation(ctx, cur); err != nil {
		s.log.ErrorContext(ctx, "atualizar conversa", "conversation_id", c.ID, "err", err)
	}
}

// Cancel interrompe a resposta em andamento.
func (s *Service) Cancel(ctx context.Context, userID, convID string) error {
	err := s.cancel(ctx, userID, convID)
	return s.record(ctx, userID, "conversation.cancel", "conversation:"+convID, err, nil)
}

func (s *Service) cancel(ctx context.Context, userID, convID string) error {
	if _, err := s.owned(ctx, userID, convID); err != nil {
		return err
	}
	s.mu.Lock()
	runID := s.active[convID]
	s.mu.Unlock()
	if runID == "" {
		return ErrNotRunning
	}
	return s.runs.Cancel(ctx, userID, runID)
}

// CanWatch informa se o usuário pode acompanhar a conversa (WebSocket).
func (s *Service) CanWatch(ctx context.Context, userID, convID string) error {
	_, err := s.owned(ctx, userID, convID)
	return err
}

// Close espera as finalizações pendentes (chamar depois de fechar o runtime).
func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("conversas: finalizações pendentes: %w", ctx.Err())
	}
}

func (s *Service) reserve(convID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return ErrShuttingDown
	}
	if _, busy := s.active[convID]; busy {
		return ErrBusy
	}
	s.active[convID] = ""
	s.wg.Add(1) // sob o lock que confere stopping: Close sempre espera esta finalização
	return nil
}

func (s *Service) unreserve(convID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, convID)
}

func (s *Service) owned(ctx context.Context, userID, id string) (Conversation, error) {
	c, err := s.repo.Conversation(ctx, id)
	if err != nil {
		return Conversation{}, err
	}
	if c.Owner != userID {
		return Conversation{}, ErrForbidden
	}
	s.mu.Lock()
	c.ActiveRunID = s.active[id]
	s.mu.Unlock()
	return c, nil
}
