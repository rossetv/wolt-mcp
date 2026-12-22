package mcp

import (
	"context"
	"sync"
)

// callsAtOnce is how many tool calls one person may have in progress, so one cannot take the shared rate to Wolt from the rest.
const callsAtOnce = 4

// gate counts each account's tool calls in progress. An account with none has no entry.
type gate struct {
	mu   sync.Mutex
	held map[string]*seats
}

type seats struct {
	taken chan struct{}
	users int // calls inside or waiting
}

func newGate() *gate { return &gate{held: map[string]*seats{}} }

// enter waits for a seat for the account until ctx ends. The caller runs leave when done.
func (g *gate) enter(ctx context.Context, id string) (leave func(), err error) {
	g.mu.Lock()
	s := g.held[id]
	if s == nil {
		s = &seats{taken: make(chan struct{}, callsAtOnce)}
		g.held[id] = s
	}
	s.users++
	g.mu.Unlock()
	gone := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if s.users--; s.users == 0 {
			delete(g.held, id)
		}
	}
	select {
	case s.taken <- struct{}{}:
		return func() { <-s.taken; gone() }, nil
	case <-ctx.Done():
		gone()
		return nil, ctx.Err()
	}
}
