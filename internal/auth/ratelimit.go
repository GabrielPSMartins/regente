package auth

import (
	"sync"
	"time"
)

// Política de bloqueio progressivo (ADR-011): depois de freeFailures falhas
// seguidas, cada nova falha dobra a espera, até maxLockout.
const (
	freeFailures = 5
	maxLockout   = 15 * time.Minute
	forgetAfter  = time.Hour // sem falhas por esse tempo, o contador zera
	sweepEvery   = 1024      // limpa entradas antigas a cada N registros
)

type limitEntry struct {
	fails int
	until time.Time
	last  time.Time
}

// limiter guarda falhas por chave ("ip:..." e "user:..."). Em memória: zera
// ao reiniciar, o que é aceitável para 2 usuários (a auditoria guarda tudo).
type limiter struct {
	mu    sync.Mutex
	m     map[string]*limitEntry
	now   func() time.Time
	calls int
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{m: make(map[string]*limitEntry), now: now}
}

// allow informa se as chaves podem tentar agora e, se não, quanto esperar.
func (l *limiter) allow(keys ...string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var wait time.Duration
	for _, k := range keys {
		if e, ok := l.m[k]; ok && now.Before(e.until) {
			wait = max(wait, e.until.Sub(now))
		}
	}
	return wait == 0, wait
}

// fail registra uma falha em cada chave.
func (l *limiter) fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, k := range keys {
		e, ok := l.m[k]
		if !ok || now.Sub(e.last) > forgetAfter {
			e = &limitEntry{}
			l.m[k] = e
		}
		e.fails++
		e.last = now
		if e.fails >= freeFailures {
			shift := min(e.fails-freeFailures, 20)
			e.until = now.Add(min(time.Second<<shift, maxLockout))
		}
	}
	l.calls++
	if l.calls%sweepEvery == 0 {
		for k, e := range l.m {
			if now.Sub(e.last) > forgetAfter && now.After(e.until) {
				delete(l.m, k)
			}
		}
	}
}

// success zera o contador das chaves.
func (l *limiter) success(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.m, k)
	}
}
