package mcp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/rossetv/wolt-mcp/internal/access"
	"github.com/rossetv/wolt-mcp/internal/accounts"
)

const (
	// callsAtOnce is how many requests or tool calls one person may have in progress; the rate to Wolt is shared by everyone.
	callsAtOnce = 4
	// callsInLine is how many of one person's requests may be here at all, in progress or waiting with their bodies in memory.
	callsInLine = 20
	// requestsAtOnce is how many requests the whole server handles at once, whoever sent them.
	requestsAtOnce = 16
	// seatWait, with callTimeout after it, stays under the web server's time limit for an answer.
	seatWait = 10 * time.Second
)

// gate counts each account's calls in progress. An account with none has no entry.
type gate struct {
	mu   sync.Mutex
	held map[string]*seats
}

type seats struct {
	taken chan struct{}
	users int // calls inside or waiting
}

func newGate() *gate { return &gate{held: map[string]*seats{}} }

// join counts one more call of the account, inside or waiting, and says how many that makes. The caller runs
// forget when the call is over.
func (g *gate) join(id string) (s *seats, users int, forget func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s = g.held[id]
	if s == nil {
		s = &seats{taken: make(chan struct{}, callsAtOnce)}
		g.held[id] = s
	}
	s.users++
	return s, s.users, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if s.users--; s.users == 0 {
			delete(g.held, id)
		}
	}
}

// seatedKey marks the context of a request that Limit let in, whose tool call needs no second seat.
type seatedKey struct{}

// enter waits for a seat for the account until ctx ends or the HTTP request that asked for it is gone, so no
// call starts for nobody. The caller runs leave when done.
func (g *gate) enter(ctx context.Context, id string) (leave func(), err error) {
	// Nil, so never ready, where no HTTP request carries the call.
	gone, _ := ctx.Value(requestGoneKey{}).(<-chan struct{})
	if ctx.Value(seatedKey{}) != nil {
		select {
		case <-gone:
			return nil, context.Canceled
		default:
			return func() {}, nil
		}
	}
	s, _, forget := g.join(id)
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

// Limit shares the server out between the people who use it, over the site and /mcp together. It acts only
// before a request's work starts: one that has its seat keeps it to the end.
type Limit struct {
	d       *Deps
	persons *gate
	all     chan struct{}
}

// NewLimit makes the one limit that every part of the server goes through.
func NewLimit(d *Deps) *Limit {
	return &Limit{d: d, persons: newGate(), all: make(chan struct{}, requestsAtOnce)}
}

// Handler lets a request through to next, a part of the site, once there is a seat for the person who sent it
// and then a place on the server, so nobody waits for a place with more requests than they have seats.
func (l *Limit) Handler(part access.Part, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		email, err := l.d.Check.Email(r.Header, part)
		if err != nil {
			next.ServeHTTP(w, r) // which refuses it, in its own way, before any work
			return
		}
		id := l.d.IDs.AccountID(email)
		busy := func() {
			l.d.Log.Warn("request refused: too many at once", "account", accounts.ShortID(id))
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Retry-After", "5")
			http.Error(w, "Too many requests at once. Try again in a moment.", http.StatusServiceUnavailable)
		}
		s, users, forget := l.persons.join(id)
		defer forget()
		if users > callsInLine {
			busy()
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), seatedKey{}, true))
		whole := readAhead(r)

		wait, cancel := context.WithDeadline(r.Context(), start.Add(seatWait))
		defer cancel()
		if !take(wait, s.taken) {
			if r.Context().Err() == nil {
				busy()
			}
			return
		}
		defer func() { <-s.taken }()
		if !take(wait, l.all) {
			if r.Context().Err() == nil {
				busy()
			}
			return
		}
		defer func() { <-l.all }()
		if whole {
			// The server's limit for reading a request also ends its context, and the wait has used some of it.
			_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		}
		next.ServeHTTP(w, r)
	})
}

// take waits for a place in c until ctx ends.
func take(ctx context.Context, c chan struct{}) bool {
	select {
	case c <- struct{}{}:
		// A place can come free just as ctx ends, and select then picks either.
		if ctx.Err() == nil {
			return true
		}
		<-c
	case <-ctx.Done():
	}
	return false
}

// readAhead takes in the body, up to more than any handler accepts, and says whether that was all of it. The
// server notices that a client has gone only once the body is read, and a slow body then holds no seat.
func readAhead(r *http.Request) bool {
	n := r.ContentLength
	if n < 0 || n > maxBody {
		n = maxBody
	}
	ahead := bufio.NewReaderSize(r.Body, int(n)+1)
	_, err := ahead.Peek(int(n) + 1)
	r.Body = struct {
		io.Reader
		io.Closer
	}{ahead, r.Body}
	return errors.Is(err, io.EOF)
}
