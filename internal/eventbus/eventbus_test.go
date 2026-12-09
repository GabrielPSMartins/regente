package eventbus

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func drain[T any](c <-chan T) []T {
	var out []T
	for v := range c {
		out = append(out, v)
	}
	return out
}

func TestDeliveryInOrderPerTopic(t *testing.T) {
	b := New[int](16)
	a, _ := b.Subscribe("run:1")
	other, _ := b.Subscribe("run:2")

	for i := range 10 {
		if n := b.Publish("run:1", i); n != 1 {
			t.Fatalf("entregue a %d assinantes, queria 1", n)
		}
	}
	a.Unsubscribe()
	got := drain(a.C)
	for i, v := range got {
		if v != i {
			t.Fatalf("ordem quebrada: %v", got)
		}
	}
	if len(got) != 10 {
		t.Fatalf("recebeu %d eventos", len(got))
	}
	if len(other.C) != 0 {
		t.Fatal("evento vazou para outro tópico")
	}
	if !errors.Is(a.Err(), ErrUnsubscribed) || other.Err() != nil {
		t.Fatalf("Err: a=%v other=%v", a.Err(), other.Err())
	}
}

func TestFanOut(t *testing.T) {
	b := New[string](4)
	s1, _ := b.Subscribe("t")
	s2, _ := b.Subscribe("t")
	if n := b.Publish("t", "x"); n != 2 {
		t.Fatalf("fan-out para %d", n)
	}
	if <-s1.C != "x" || <-s2.C != "x" {
		t.Fatal("conteúdo errado")
	}
}

func TestSlowConsumerEvictedPublisherNeverBlocks(t *testing.T) {
	b := New[int](4)
	slow, _ := b.Subscribe("t") // nunca lê
	fast, _ := b.Subscribe("t")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // leitor rápido
		defer wg.Done()
		for range fast.C {
		}
	}()

	done := make(chan struct{})
	go func() {
		for i := range 10_000 {
			b.Publish("t", i)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Publish bloqueou por causa do assinante lento")
	}

	if got := drain(slow.C); len(got) != 4 {
		t.Fatalf("lento recebeu %d antes de cair, queria o buffer (4)", len(got))
	}
	if !errors.Is(slow.Err(), ErrSlowConsumer) {
		t.Fatalf("Err = %v, queria ErrSlowConsumer", slow.Err())
	}
	st := b.Stats()
	if st.Evicted < 1 || st.Published != 10_000 {
		t.Fatalf("stats: %+v", st)
	}
	b.Close()
	wg.Wait()
}

func TestCloseAndIdempotency(t *testing.T) {
	b := New[int](1)
	s, _ := b.Subscribe("t")
	s.Unsubscribe()
	s.Unsubscribe() // não pode dar panic
	s2, _ := b.Subscribe("t")

	b.Close()
	b.Close()
	if _, ok := <-s2.C; ok {
		t.Fatal("canal deveria estar fechado")
	}
	if !errors.Is(s2.Err(), ErrClosed) {
		t.Fatalf("Err = %v", s2.Err())
	}
	if !errors.Is(s.Err(), ErrUnsubscribed) {
		t.Fatalf("motivo original sobrescrito: %v", s.Err())
	}
	if n := b.Publish("t", 1); n != 0 {
		t.Fatal("publicou em bus fechado")
	}
	if _, err := b.Subscribe("t"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Subscribe após Close: %v", err)
	}
	if b.Stats().Subscribers != 0 {
		t.Fatal("assinantes restantes")
	}
}

// TestConcurrentStress mistura publicadores, assinantes e cancelamentos.
// Rode com -race: qualquer envio em canal fechado ou acesso sem lock falha.
func TestConcurrentStress(t *testing.T) {
	b := New[int](8)
	var wg sync.WaitGroup
	for p := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 2000 {
				b.Publish(fmt.Sprintf("t%d", (p+i)%4), i)
			}
		}()
	}
	for r := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				s, err := b.Subscribe(fmt.Sprintf("t%d", r%4))
				if err != nil {
					return
				}
				for range 3 {
					select {
					case <-s.C:
					case <-time.After(time.Millisecond):
					}
				}
				s.Unsubscribe()
			}
		}()
	}
	wg.Wait()
	b.Close()
	if b.Stats().Subscribers != 0 {
		t.Fatal("vazamento de assinaturas")
	}
}
