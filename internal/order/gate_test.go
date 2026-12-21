package order

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// sim is Wolt and the account store in memory, scripted step by step, with a model of when a
// purchase may go out: once one went out, no other may until Wolt refused it, Wolt's details showed
// the order cancelled, or resolve_order recorded that nothing was ordered.
type sim struct {
	f   *fake
	acc *memAccounts
	now time.Time
	p   *Placer

	next        string // what the next purchase does
	lookup      string // how an order is answered by id
	deleteFails bool

	seq     int
	pending string               // the order Wolt last named
	made    map[string]time.Time // orders that exist, by id
	order   []string             // their ids, oldest first

	open      bool
	purchases int
	violation string
}

func newSim() *sim {
	f := happy()
	f.bill.Checkout.Toasts = nil
	s := &sim{f: f, acc: &memAccounts{}, now: noon, next: "ok", lookup: "live", made: map[string]time.Time{}, open: true}
	s.restart()
	return s
}

func (s *sim) restart() {
	accounts.MarkStaleSending(&s.acc.rec, s.now)
	clock := func() time.Time { return s.now }
	s.p = &Placer{Preparer: &Preparer{Accounts: s.f, Wolt: s.f, Shop: s.f, Quotes: &Quotes{Now: clock}},
		Wolt: s, Attempts: s.acc, Now: clock}
}

func (s *sim) Purchase(_ context.Context, _ string, r wolt.PurchaseRequest) wolt.Outcome {
	s.purchases++
	if !s.open {
		s.violation = fmt.Sprintf("purchase %d went out while an earlier one may stand", s.purchases)
	}
	s.open = false
	s.seq++
	id := fmt.Sprintf("%024x", s.seq)
	exists := func() {
		s.made[id] = s.now
		s.order = append(s.order, id)
	}
	switch s.next {
	case "ok":
		exists()
		return wolt.Outcome{Kind: wolt.OutcomeSuccess, OrderID: id, Charged: wolt.Money{Amount: r.Total, Currency: r.Currency}}
	case "lost": // it went through and the answer was lost
		exists()
		return wolt.Outcome{Kind: wolt.OutcomeUnknown}
	case "cut": // it never reached Wolt
		return wolt.Outcome{Kind: wolt.OutcomeUnknown}
	case "named":
		exists()
		s.pending = id
		return wolt.Outcome{Kind: wolt.OutcomeUnknown, OrderID: id}
	case "named-not":
		s.pending = id
		return wolt.Outcome{Kind: wolt.OutcomeUnknown, OrderID: id}
	}
	s.open = true
	return wolt.Outcome{Kind: wolt.OutcomeNeedsApp, Reason: "refused"}
}

func (s *sim) OrderByID(_ context.Context, _, id string) (*wolt.Tracking, error) {
	code := "received"
	switch s.lookup {
	case "error":
		return nil, &wolt.TransientError{Reason: "timeout"}
	case "not found":
		return nil, &wolt.StatusError{Status: 404}
	case "cancelled":
		code = "cancelled"
		if id == s.pending {
			s.open = true
		}
	}
	return &wolt.Tracking{OrderID: id, StoreID: "v1", StatusCode: code, PlacedAt: s.made[id]}, nil
}

func (s *sim) OrderHistory(context.Context, string, int) ([]wolt.Order, error) {
	var out []wolt.Order
	for _, id := range slices.Backward(s.order) {
		out = append(out, wolt.Order{ID: id, StoreID: "v1"})
	}
	return out, nil
}

func (s *sim) DeleteBaskets(_ context.Context, _ string, ids []string) error {
	if s.deleteFails {
		return &wolt.TransientError{Reason: "status 503"}
	}
	s.f.baskets = slices.DeleteFunc(s.f.baskets, func(b wolt.Basket) bool { return slices.Contains(ids, b.ID) })
	return nil
}

// simSteps are the steps a run draws from; preparing and placing come up most, so runs reach far.
var simSteps = []string{
	"prepare", "prepare", "prepare", "place last", "place last", "place last", "place any", "restart", "later",
	"next ok", "next lost", "next cut", "next named", "next named-not", "next refused",
	"lookup live", "lookup cancelled", "lookup not found", "lookup error",
	"delete fails", "delete works", "resolve ordered", "resolve not ordered",
}

func (s *sim) step(ctx context.Context, op string, codes *[]Quote, rng *rand.Rand) {
	place := func(q Quote) { _, _ = s.p.Place(ctx, "acc", q.Code, q.StoreID, q.Total) }
	switch kind, arg, _ := strings.Cut(op, " "); kind {
	case "prepare":
		if q, err := s.p.Prepare(ctx, "acc", venue); err == nil {
			*codes = append(*codes, q)
		}
	case "place":
		if len(*codes) == 0 {
			return
		}
		if arg == "last" {
			place((*codes)[len(*codes)-1])
		} else {
			place((*codes)[rng.IntN(len(*codes))])
		}
	case "restart":
		s.restart()
	case "later":
		s.now = s.now.Add(time.Hour)
	case "next":
		s.next = arg
	case "lookup":
		s.lookup = arg
	case "delete":
		s.deleteFails = arg == "fails"
	case "resolve":
		ordered := arg == "ordered"
		if _, err := s.p.Resolve(ctx, "acc", "v1", ordered, ""); err == nil && !ordered {
			s.open = true
		}
	}
}

func TestNoSecondPurchaseGoesOutWhileAnEarlierOneMayStand(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	ctx := context.Background()
	for run := range 1000 {
		s := newSim()
		var codes []Quote
		var done []string
		for range 30 {
			op := simSteps[rng.IntN(len(simSteps))]
			done = append(done, op)
			s.step(ctx, op, &codes, rng)
			if s.violation != "" {
				t.Fatalf("run %d: %s after: %s", run, s.violation, strings.Join(done, ", "))
			}
		}
	}
}
