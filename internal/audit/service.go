package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/logging"
)

// Limites de paginação.
const (
	DefaultPageSize = 50
	MaxPageSize     = 500
)

// Service implementa auditlog.Logger e as consultas da auditoria.
type Service struct {
	store Store
	key   []byte
	now   func() time.Time
	log   *slog.Logger

	mu   sync.Mutex
	last *Verification
}

var _ auditlog.Logger = (*Service)(nil)

// NewService cria o serviço. key é a subchave HMAC (keys.PurposeAuditHMAC).
func NewService(store Store, key []byte, log *slog.Logger) *Service {
	return &Service{store: store, key: key, now: time.Now, log: log}
}

// Record valida, saneia, encadeia e persiste a entrada.
func (s *Service) Record(ctx context.Context, e auditlog.Entry) error {
	reqID := logging.RequestID(ctx)
	_, err := s.store.Append(ctx, func(head Head) (Event, error) {
		return newEvent(e, head, s.now(), reqID, s.key)
	})
	if err != nil {
		return fmt.Errorf("auditoria: %w", err)
	}
	return nil
}

// List devolve uma página de eventos após afterSeq.
func (s *Service) List(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = DefaultPageSize
	}
	limit = min(limit, MaxPageSize)
	if afterSeq < 0 {
		afterSeq = 0
	}
	return s.store.List(ctx, afterSeq, limit)
}

// Verify percorre a cadeia inteira e guarda o resultado.
func (s *Service) Verify(ctx context.Context) (Verification, error) {
	v := newVerifier(s.key)
	err := s.store.Scan(ctx, v.check)
	if err != nil && !errors.Is(err, errStop) {
		return Verification{}, fmt.Errorf("auditoria: verificar: %w", err)
	}
	v.res.VerifiedAt = s.now().UTC()
	s.mu.Lock()
	res := v.res
	s.last = &res
	s.mu.Unlock()
	if !res.OK {
		s.log.ErrorContext(ctx, "cadeia de auditoria inválida", "first_bad", res.FirstBad, "reason", res.Reason)
	}
	return res, nil
}

// LastVerification devolve o último resultado, se houver.
func (s *Service) LastVerification() (Verification, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		return Verification{}, false
	}
	return *s.last, true
}

// RunVerifier verifica a cadeia na hora e depois a cada interval, até ctx terminar.
func (s *Service) RunVerifier(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if res, err := s.Verify(ctx); err != nil {
			s.log.ErrorContext(ctx, "falha ao verificar auditoria", "err", err)
		} else if res.OK {
			s.log.InfoContext(ctx, "cadeia de auditoria verificada", "events", res.Checked)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
