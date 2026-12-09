package eventbus

import (
	"errors"
	"sync"
	"sync/atomic"
)

// Motivos de encerramento de uma assinatura, disponíveis em Subscription.Err.
var (
	// ErrSlowConsumer: o buffer do assinante encheu e ele foi desconectado
	// (ADR-010). O cliente deve se reconectar e retomar do último evento.
	ErrSlowConsumer = errors.New("eventbus: assinante lento desconectado")
	// ErrClosed: o bus foi fechado (encerramento do processo).
	ErrClosed = errors.New("eventbus: bus fechado")
	// ErrUnsubscribed: o próprio assinante cancelou.
	ErrUnsubscribed = errors.New("eventbus: assinatura cancelada")
)

// Bus é um pub/sub em memória, por tópico, com buffer limitado por
// assinante. Publish nunca bloqueia: um assinante cujo buffer está cheio é
// desconectado. Não use o Bus para consumidores que não podem perder eventos
// (auditoria, budget): esses gravam de forma síncrona pelo próprio port.
type Bus[T any] struct {
	bufSize int

	mu     sync.Mutex // protege subs, nextID e closed; envios e fechamentos acontecem sob ele
	subs   map[string]map[uint64]*Subscription[T]
	nextID uint64
	closed bool

	published atomic.Uint64
	evicted   atomic.Uint64
}

// Stats são contadores para métricas.
type Stats struct {
	Published   uint64 // eventos publicados
	Evicted     uint64 // assinantes desconectados por lentidão
	Subscribers int    // assinaturas ativas
}

// New cria um Bus. bufSize é o buffer de cada assinante (mínimo 1).
func New[T any](bufSize int) *Bus[T] {
	if bufSize < 1 {
		bufSize = 1
	}
	return &Bus[T]{bufSize: bufSize, subs: make(map[string]map[uint64]*Subscription[T])}
}

// Subscription recebe os eventos de um tópico em C. C é fechado quando a
// assinatura termina; Err diz o motivo.
type Subscription[T any] struct {
	C <-chan T

	bus   *Bus[T]
	topic string
	id    uint64
	ch    chan T
	err   error // escrito sob bus.mu antes de fechar ch
}

// Subscribe cria uma assinatura do tópico. Falha com ErrClosed se o bus já foi fechado.
func (b *Bus[T]) Subscribe(topic string) (*Subscription[T], error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrClosed
	}
	b.nextID++
	ch := make(chan T, b.bufSize)
	s := &Subscription[T]{C: ch, bus: b, topic: topic, id: b.nextID, ch: ch}
	if b.subs[topic] == nil {
		b.subs[topic] = make(map[uint64]*Subscription[T])
	}
	b.subs[topic][s.id] = s
	return s, nil
}

// Publish entrega ev a todos os assinantes do tópico, sem bloquear, e
// devolve quantos receberam. Assinantes com buffer cheio são desconectados.
// Publicar num bus fechado não faz nada.
func (b *Bus[T]) Publish(topic string, ev T) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0
	}
	b.published.Add(1)
	delivered := 0
	for _, s := range b.subs[topic] {
		select {
		case s.ch <- ev:
			delivered++
		default:
			b.evicted.Add(1)
			b.removeLocked(s, ErrSlowConsumer)
		}
	}
	return delivered
}

// Unsubscribe encerra a assinatura. Idempotente.
func (s *Subscription[T]) Unsubscribe() {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	s.bus.removeLocked(s, ErrUnsubscribed)
}

// Err devolve o motivo do encerramento, ou nil se a assinatura está ativa.
func (s *Subscription[T]) Err() error {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	return s.err
}

// Close fecha o bus e todas as assinaturas (com ErrClosed). Idempotente.
func (b *Bus[T]) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, subs := range b.subs {
		for _, s := range subs {
			b.removeLocked(s, ErrClosed)
		}
	}
}

// Stats devolve um retrato dos contadores.
func (b *Bus[T]) Stats() Stats {
	b.mu.Lock()
	n := 0
	for _, subs := range b.subs {
		n += len(subs)
	}
	b.mu.Unlock()
	return Stats{Published: b.published.Load(), Evicted: b.evicted.Load(), Subscribers: n}
}

// removeLocked tira a assinatura do mapa e fecha o canal uma única vez.
// Exige b.mu. Como envios também acontecem sob b.mu, não há envio em canal fechado.
func (b *Bus[T]) removeLocked(s *Subscription[T], reason error) {
	subs, ok := b.subs[s.topic]
	if !ok || subs[s.id] != s {
		return // já removida
	}
	delete(subs, s.id)
	if len(subs) == 0 {
		delete(b.subs, s.topic)
	}
	s.err = reason
	close(s.ch)
}
