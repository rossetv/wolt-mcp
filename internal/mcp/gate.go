package mcp

import (
	"context"
	"sync"
)

// callsAtOnce is how many tool calls one person may have in progress; the rate to Wolt is shared by everyone.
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

// enter waits for a seat for the account until ctx ends or the HTTP request that asked for it is gone, so no
// call starts for nobody. The caller runs leave when done.
func (g *gate) enter(ctx context.Context, id string) (leave func(), err error) {
	g.mu.Lock()
	s := g.held[id]
	if s == nil {
		s = &seats{taken: make(chan struct{}, callsAtOnce)}
		g.held[id] = s
	}
	s.users++
	g.mu.Unlock()
	forget := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if s.users--; s.users == 0 {
			delete(g.held, id)
		}
	}
	// Nil, so never ready, where no HTTP request carries the call.
	gone, _ := ctx.Value(requestGoneKey{}).(<-chan struct{})
	select {
	case s.taken <- struct{}{}:
		// A seat can come free just as the request goes, and select then picks either.
		select {
		case <-gone:
			<-s.taken
		default:
			return func() { <-s.taken; forget() }, nil
		}
	case <-gone:
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
	forget()
	return nil, context.Canceled
}
