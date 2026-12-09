package vault

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

// Service gerencia segredos. Toda operação é auditada, inclusive falhas de
// autorização e leituras.
type Service struct {
	repo   Repository
	sealer *Sealer
	audit  auditlog.Logger
	now    func() time.Time
}

// NewService cria o serviço.
func NewService(repo Repository, sealer *Sealer, audit auditlog.Logger) *Service {
	return &Service{repo: repo, sealer: sealer, audit: audit, now: time.Now}
}

func actor(userID string) string { return "user:" + userID }

func (s *Service) record(ctx context.Context, userID, action, target string, err error, details map[string]string) error {
	out := auditlog.Success
	switch {
	case errors.Is(err, ErrForbidden):
		out = auditlog.Denied
	case err != nil:
		out = auditlog.Failure
	}
	if aerr := s.audit.Record(ctx, auditlog.Entry{Actor: actor(userID), Action: action, Target: target, Outcome: out, Details: details}); aerr != nil {
		return errors.Join(err, aerr)
	}
	return err
}

// Create cria um segredo do usuário. O valor nunca é devolvido.
func (s *Service) Create(ctx context.Context, userID, name string, value secret.Secret) (Meta, error) {
	m, err := s.create(ctx, userID, name, value)
	return m, s.record(ctx, userID, "vault.secret.create", "secret:"+m.ID, err, map[string]string{"name": name})
}

func (s *Service) create(ctx context.Context, userID, name string, value secret.Secret) (Meta, error) {
	if err := validateValue(name, value); err != nil {
		return Meta{}, err
	}
	now := s.now().UTC()
	m := Meta{ID: newID(), Owner: userID, Name: name, Version: 1, Hint: value.Hint(), CreatedAt: now, UpdatedAt: now}
	nonce, ct := s.sealer.Seal([]byte(value.Reveal()), secretAAD(m))
	if err := s.repo.Insert(ctx, Record{Meta: m, Nonce: nonce, Ciphertext: ct}); err != nil {
		return Meta{}, err
	}
	return m, nil
}

// Rotate troca o valor de um segredo do usuário, incrementando a versão.
func (s *Service) Rotate(ctx context.Context, userID, id string, value secret.Secret) (Meta, error) {
	m, err := s.rotate(ctx, userID, id, value)
	return m, s.record(ctx, userID, "vault.secret.rotate", "secret:"+id, err, map[string]string{"version": fmt.Sprint(m.Version)})
}

func (s *Service) rotate(ctx context.Context, userID, id string, value secret.Secret) (Meta, error) {
	r, err := s.owned(ctx, userID, id)
	if err != nil {
		return Meta{}, err
	}
	if err := validateValue(r.Name, value); err != nil {
		return Meta{}, err
	}
	m := r.Meta
	m.Version++
	m.Hint = value.Hint()
	m.UpdatedAt = s.now().UTC()
	nonce, ct := s.sealer.Seal([]byte(value.Reveal()), secretAAD(m))
	if err := s.repo.Update(ctx, Record{Meta: m, Nonce: nonce, Ciphertext: ct}); err != nil {
		return Meta{}, err
	}
	return m, nil
}

// Reveal decifra o valor para uso DENTRO do processo (ex.: env de um servidor
// MCP). Nunca exponha o resultado pela API. purpose vai para a auditoria.
func (s *Service) Reveal(ctx context.Context, userID, id, purpose string) (secret.Secret, error) {
	v, err := s.reveal(ctx, userID, id)
	return v, s.record(ctx, userID, "vault.secret.read", "secret:"+id, err, map[string]string{"purpose": purpose})
}

func (s *Service) reveal(ctx context.Context, userID, id string) (secret.Secret, error) {
	r, err := s.owned(ctx, userID, id)
	if err != nil {
		return secret.Secret{}, err
	}
	pt, err := s.sealer.Open(r.Nonce, r.Ciphertext, secretAAD(r.Meta))
	if err != nil {
		return secret.Secret{}, err
	}
	return secret.New(string(pt)), nil
}

// List devolve os metadados dos segredos do usuário.
func (s *Service) List(ctx context.Context, userID string) ([]Meta, error) {
	return s.repo.List(ctx, userID)
}

// Delete apaga um segredo do usuário.
func (s *Service) Delete(ctx context.Context, userID, id string) error {
	err := s.delete(ctx, userID, id)
	return s.record(ctx, userID, "vault.secret.delete", "secret:"+id, err, nil)
}

func (s *Service) delete(ctx context.Context, userID, id string) error {
	if _, err := s.owned(ctx, userID, id); err != nil {
		return err
	}
	return s.repo.Delete(ctx, id)
}

// owned busca o segredo e exige que pertença ao usuário.
func (s *Service) owned(ctx context.Context, userID, id string) (Record, error) {
	r, err := s.repo.Get(ctx, id)
	if err != nil {
		return Record{}, err
	}
	if r.Owner != userID {
		return Record{}, ErrForbidden
	}
	return r, nil
}

func validateValue(name string, v secret.Secret) error {
	if err := validateName(name); err != nil {
		return err
	}
	switch {
	case v.IsZero():
		return ErrEmptyValue
	case len(v.Reveal()) > MaxValueSize:
		return ErrTooLarge
	}
	return nil
}
