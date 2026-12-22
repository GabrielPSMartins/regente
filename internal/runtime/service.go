package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
)

// Erros do serviço.
var (
	ErrAgentNotFound = errors.New("agente não encontrado")
	ErrForbidden     = errors.New("o agente pertence a outra pessoa")
	ErrNoRunner      = errors.New("runner indisponível: este Hub só executa agentes do usuário configurado em REGENTE_RUNNER_USER")
	ErrTooManyRuns   = errors.New("limite de execuções simultâneas atingido; aguarde uma terminar")
	ErrRunNotFound   = errors.New("execução não encontrada")
	ErrBadPrompt     = errors.New("mensagem vazia, maior que 100 KiB ou com UTF-8 inválido")
	ErrShuttingDown  = errors.New("o servidor está encerrando")
	ErrOverBudget    = errors.New("limite mensal de uso atingido")
	ErrUsageWindow   = errors.New("a assinatura está perto do limite da janela de uso; aguarde ela renovar")
)

// MaxPromptSize limita o tamanho de uma mensagem.
const MaxPromptSize = 100 << 10

// MaxResultSize limita o texto parcial guardado de uma resposta.
const MaxResultSize = 1 << 20

// Config são os limites do runtime.
type Config struct {
	// MaxConcurrentPerUser limita execuções simultâneas por pessoa (protege
	// também o limite da assinatura).
	MaxConcurrentPerUser int
	// WorkspaceRoot é <data-dir>/workspaces.
	WorkspaceRoot string
}

// StartRequest é um pedido para executar um agente.
type StartRequest struct {
	UserID          string
	AgentID         string
	Prompt          string
	ResumeSessionID string
	// ResumeExecutor é quem abriu a sessão. Se o executor de agora for
	// outro, a sessão não existe para ele e a conversa começa uma nova.
	ResumeExecutor string
	// Topic é um tópico extra onde os eventos também saem (ex.:
	// "conversation:<id>"). Quem chama assina ANTES do Start, para não
	// perder os primeiros eventos.
	Topic string
}

// Run é uma execução em andamento ou terminada.
type Run struct {
	ID        string
	AgentID   string
	UserID    string
	StartedAt time.Time

	topic  string
	exec   AgentExecutor
	cancel context.CancelFunc
	done   chan struct{}
	result RunFinished
}

// Executor é o nome do executor desta execução.
func (r *Run) Executor() string { return r.exec.Name() }

// Done fecha quando a execução termina.
func (r *Run) Done() <-chan struct{} { return r.done }

// Result devolve o resultado; só é válido depois de Done.
func (r *Run) Result() RunFinished { <-r.done; return r.result }

// Service controla o ciclo de vida das execuções.
type Service struct {
	cfg     Config
	agents  AgentSource
	runners RunnerRegistry
	usage   UsageGate
	perms   Permissions
	pub     Publisher
	audit   auditlog.Logger
	log     *slog.Logger
	now     func() time.Time

	wg       sync.WaitGroup
	mu       sync.Mutex
	runs     map[string]*Run
	perUser  map[string]int
	stopping bool
}

// NewService cria o serviço.
func NewService(cfg Config, agents AgentSource, runners RunnerRegistry, usage UsageGate, perms Permissions, pub Publisher, audit auditlog.Logger, log *slog.Logger) *Service {
	if cfg.MaxConcurrentPerUser <= 0 {
		cfg.MaxConcurrentPerUser = 2
	}
	return &Service{
		cfg: cfg, agents: agents, runners: runners, usage: usage, perms: perms, pub: pub, audit: audit, log: log, now: time.Now,
		runs: map[string]*Run{}, perUser: map[string]int{},
	}
}

// Start valida o pedido e inicia a execução em segundo plano. Os eventos
// saem no tópico RunTopic(run.ID).
func (s *Service) Start(ctx context.Context, req StartRequest) (*Run, error) {
	run, spec, maxDur, err := s.prepare(ctx, req)
	target := "agent:" + req.AgentID
	if err != nil {
		out := auditlog.Failure
		if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNoRunner) || errors.Is(err, ErrTooManyRuns) ||
			errors.Is(err, ErrOverBudget) || errors.Is(err, ErrUsageWindow) {
			out = auditlog.Denied
		}
		return nil, errors.Join(err, s.audit.Record(ctx, auditlog.Entry{Actor: "user:" + req.UserID, Action: "run.start",
			Target: target, Outcome: out, Details: map[string]string{"reason": err.Error()}}))
	}
	if err := s.audit.Record(ctx, auditlog.Entry{Actor: "user:" + req.UserID, Action: "run.start", Target: target,
		Outcome: auditlog.Success, Details: map[string]string{
			"run_id": run.ID, "executor": run.exec.Name(), "model": spec.Model, "resume": strconv.FormatBool(spec.ResumeSessionID != ""),
		}}); err != nil {
		s.release(run) // sem auditoria, não executa
		s.wg.Done()
		return nil, err
	}

	// A execução sobrevive à requisição HTTP (WithoutCancel mantém os valores,
	// como o request_id) e termina por Cancel, Close ou duração máxima. O
	// contexto é criado aqui, antes da goroutine, para que um Cancel logo
	// após o Start sempre funcione.
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxDur)
	s.mu.Lock()
	run.cancel = cancel
	if s.stopping { // Close chegou entre o prepare e aqui: já nasce cancelada
		cancel()
	}
	s.mu.Unlock()
	go s.execute(runCtx, cancel, run, spec)
	return run, nil
}

func (s *Service) prepare(ctx context.Context, req StartRequest) (*Run, RunSpec, time.Duration, error) {
	if req.Prompt == "" || len(req.Prompt) > MaxPromptSize || !utf8.ValidString(req.Prompt) {
		return nil, RunSpec{}, 0, ErrBadPrompt
	}
	a, err := s.agents.AgentForRun(ctx, req.AgentID)
	if err != nil {
		return nil, RunSpec{}, 0, err
	}
	if a.Owner != req.UserID {
		return nil, RunSpec{}, 0, ErrForbidden
	}
	// Regra 1 do projeto: só executa com a assinatura de quem é dono do agente.
	exec, err := s.runners.RunnerFor(ctx, a.Owner)
	if err != nil {
		return nil, RunSpec{}, 0, err
	}
	if err := s.usage.CheckStart(ctx, a.Owner, a.ID); err != nil {
		return nil, RunSpec{}, 0, err
	}
	if req.ResumeExecutor != exec.Name() {
		req.ResumeSessionID = ""
	}
	ws := filepath.Join(s.cfg.WorkspaceRoot, a.ID)
	if err := os.MkdirAll(ws, 0o700); err != nil {
		return nil, RunSpec{}, 0, fmt.Errorf("criar workspace: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stopping:
		return nil, RunSpec{}, 0, ErrShuttingDown
	case s.perUser[req.UserID] >= s.cfg.MaxConcurrentPerUser:
		return nil, RunSpec{}, 0, ErrTooManyRuns
	}
	run := &Run{ID: newRunID(), AgentID: a.ID, UserID: req.UserID, StartedAt: s.now().UTC(), topic: req.Topic, exec: exec, done: make(chan struct{})}
	s.runs[run.ID] = run
	s.perUser[req.UserID]++
	s.wg.Add(1) // reservado aqui, sob o lock que confere stopping: Close sempre espera por esta execução
	spec := RunSpec{
		RunID: run.ID, AgentID: a.ID, OwnerID: a.Owner, Model: a.Model, Effort: a.Effort,
		Instructions: a.Instructions, Prompt: req.Prompt, ResumeSessionID: req.ResumeSessionID,
		MaxTurns: a.MaxTurns, Workspace: ws, Tools: a.Tools,
	}
	return run, spec, a.MaxDuration, nil
}

func (s *Service) execute(ctx context.Context, cancel context.CancelFunc, run *Run, spec RunSpec) {
	defer s.wg.Done()
	defer cancel()

	var (
		mu      sync.Mutex // os avisos de aprovação chegam de outras goroutines
		seq     int
		ended   bool
		started RunStarted
		text    strings.Builder // texto recebido, para guardar resposta parcial (ADR-016)
	)
	emit := func(ev Event) {
		mu.Lock()
		defer mu.Unlock()
		if ended {
			return // nada sai depois do run_finished
		}
		switch ev.Kind {
		case KindRunFinished:
			return // só o serviço publica o fim (contrato do executor)
		case KindRunStarted:
			if ev.Started != nil {
				started = *ev.Started
			}
		case KindRateLimit:
			if ev.RateLimit != nil {
				s.usage.ObserveRateLimit(spec.OwnerID, *ev.RateLimit)
			}
		case KindTextDelta:
			if text.Len() < MaxResultSize {
				text.WriteString(ev.Text)
			}
		}
		seq++
		ev.RunID, ev.Seq, ev.Time = run.ID, seq, s.now().UTC()
		s.publish(run, ev)
	}

	if len(spec.Tools) > 0 {
		spec.Authorize = s.authorizer(run, spec, emit)
	}
	res := s.runExecutor(ctx, run.exec, spec, emit)
	mu.Lock()
	ended = true
	mu.Unlock()
	if res.Status == StatusCancelled && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.Status = StatusTimeout
	}
	res.Model, res.CLIVersion = started.Model, started.CLIVersion
	if res.SessionID == "" {
		res.SessionID = started.SessionID
	}
	if res.Result == "" && text.Len() > 0 {
		res.Result = text.String()
	}
	res.Partial = res.Status != StatusCompleted && res.Result != ""
	if res.DurationMS == 0 {
		res.DurationMS = s.now().Sub(run.StartedAt).Milliseconds()
	}

	actx, acancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer acancel()
	// Antes do run_finished: quem recebe o evento já encontra o consumo gravado.
	if err := s.usage.RecordUsage(actx, UsageRecord{RunID: run.ID, OwnerID: spec.OwnerID, AgentID: run.AgentID,
		FinishedAt: s.now().UTC(), Result: res}); err != nil {
		s.log.Error("registrar consumo", "run_id", run.ID, "err", err)
	}
	seq++
	s.publish(run, Event{RunID: run.ID, Seq: seq, Time: s.now().UTC(), Kind: KindRunFinished, Finished: &res})

	out := auditlog.Success
	if res.Status != StatusCompleted {
		out = auditlog.Failure
	}
	// Prazo próprio: um registro de consumo demorado não pode custar a auditoria.
	auctx, aucancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer aucancel()
	if err := s.audit.Record(auctx, auditlog.Entry{Actor: "agent:" + run.AgentID, Action: "run.finish", Target: "run:" + run.ID,
		Outcome: out, Details: map[string]string{
			"status": string(res.Status), "turns": strconv.Itoa(res.NumTurns),
			"output_tokens": strconv.FormatInt(res.Usage.OutputTokens, 10), "duration_ms": strconv.FormatInt(res.DurationMS, 10),
		}}); err != nil {
		s.log.Error("auditar fim de execução", "run_id", run.ID, "err", err)
	}

	run.result = res
	s.release(run)
	close(run.done)
}

func (s *Service) publish(run *Run, ev Event) {
	s.pub.Publish(RunTopic(run.ID), ev)
	if run.topic != "" {
		s.pub.Publish(run.topic, ev)
	}
}

// runExecutor isola panics do adapter: uma execução com defeito vira
// StatusFailed e não derruba o Hub.
func (s *Service) runExecutor(ctx context.Context, exec AgentExecutor, spec RunSpec, emit Emit) (res RunFinished) {
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("panic no executor", "run_id", spec.RunID, "panic", fmt.Sprint(p))
			res = RunFinished{Status: StatusFailed, Error: "erro interno do executor"}
		}
	}()
	return exec.Execute(ctx, spec, emit)
}

func (s *Service) release(run *Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[run.ID]; !ok {
		return
	}
	delete(s.runs, run.ID)
	if s.perUser[run.UserID]--; s.perUser[run.UserID] <= 0 {
		delete(s.perUser, run.UserID)
	}
}

// Cancel interrompe uma execução do usuário.
func (s *Service) Cancel(ctx context.Context, userID, runID string) error {
	err := s.cancel(userID, runID)
	out := auditlog.Success
	switch {
	case errors.Is(err, ErrForbidden):
		out = auditlog.Denied
	case err != nil:
		out = auditlog.Failure
	}
	return errors.Join(err, s.audit.Record(ctx, auditlog.Entry{Actor: "user:" + userID, Action: "run.cancel", Target: "run:" + runID, Outcome: out}))
}

func (s *Service) cancel(userID, runID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	switch {
	case !ok:
		return ErrRunNotFound
	case run.UserID != userID:
		return ErrForbidden
	}
	if run.cancel != nil {
		run.cancel()
	}
	return nil
}

// AgentBusy informa se o agente tem execução em andamento.
func (s *Service) AgentBusy(agentID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.AgentID == agentID {
			return true
		}
	}
	return false
}

// Get devolve uma execução ativa do usuário.
func (s *Service) Get(userID, runID string) (*Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok || run.UserID != userID {
		return nil, ErrRunNotFound
	}
	return run, nil
}

// Close cancela todas as execuções e espera terminarem (ou ctx expirar).
func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	s.stopping = true
	for _, r := range s.runs {
		if r.cancel != nil {
			r.cancel()
		}
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("runtime: execuções não terminaram a tempo: %w", ctx.Err())
	}
}

func newRunID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}
