// Package order prepares an order for a person to agree to and keeps the single-use codes that
// later place it.
package order

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	// DefaultTTL is how long a code can be used after it is made.
	DefaultTTL = 5 * time.Minute
	// MaxLive is how many unused, unexpired codes one account can hold; the oldest go first.
	MaxLive = 5
	// maxKept bounds all entries of one account, used ones included.
	maxKept = 20
	// usedKept is how long a used code goes on answering with its first outcome.
	usedKept = time.Hour
)

var (
	// ErrUnknown means no such code for this account; it may never have existed or been dropped.
	ErrUnknown = errors.New("order: that code is not known; prepare the order again")
	// ErrExpired means the code is too old.
	ErrExpired = errors.New("order: that code has expired; prepare the order again")
	// ErrMismatch means the store or total is not what the code was made for. The code stays usable.
	ErrMismatch = errors.New("order: the store or total is not the one that was shown")
	// ErrChanged means the basket, fees, card or address are no longer what was shown. The code is spent.
	ErrChanged = errors.New("order: the basket, fees, card or address changed; prepare the order again")
)

// Quote is everything a person agrees to, and everything placing the order needs.
type Quote struct {
	Code            string
	Account         string
	StoreID         string
	Bill            shop.Bill // the priced basket; Bill.Checkout is Wolt's preview, with its id and validation
	Total           wolt.Money
	Card            wolt.Card
	CardLabel       string
	Address         wolt.Address
	AddressName     string
	Expected        string
	Acknowledgments []string            // in Wolt's words
	Items           []wolt.PurchaseItem // the order's lines, with the restrictions Wolt gave them
	DeliveryPrice   int64
	PreEstimate     string // the delivery estimate Wolt showed, such as "30-40"
	Expires         time.Time
	Fingerprint     string
}

// Fingerprint summarises what a person is agreeing to: the lines, every fee and total, the card
// and the address, and the notices and restrictions that are ticked on the person's behalf. Two equal fingerprints mean the order is as it was shown.
func Fingerprint(b shop.Bill, cardID, addressID string, acks []string) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode(struct {
		Venue, Currency string
		Lines           []wolt.BasketItem
		Rows            []wolt.Row
		Total, Payable  wolt.Money
		Card, Address   string
		Acks            []string
	}{b.Basket.VenueID, b.Basket.Currency, b.Basket.Items, b.Checkout.Rows, b.Checkout.Total,
		b.Checkout.Payable, cardID, addressID, acks})
	return hex.EncodeToString(h.Sum(nil))
}

type entry struct {
	q       Quote
	created time.Time
	used    bool
	outcome any
}

// Quotes holds the codes in memory. It is bounded: expired codes are dropped whenever it is used,
// and an account holds a few at a time.
type Quotes struct {
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// TTL is how long a code lasts; DefaultTTL when zero.
	TTL time.Duration

	mu      sync.Mutex
	entries map[string]*entry
}

func (s *Quotes) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Quotes) ttl() time.Duration {
	if s.TTL > 0 {
		return s.TTL
	}
	return DefaultTTL
}

var codeEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// Add gives the quote a fresh random code and an expiry, stores it and returns it.
func (s *Quotes) Add(q Quote) (Quote, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Quote{}, err
	}
	now := s.now()
	q.Code = codeEnc.EncodeToString(raw[:])
	q.Expires = now.Add(s.ttl())

	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	if s.entries == nil {
		s.entries = map[string]*entry{}
	}
	s.entries[q.Code] = &entry{q: q, created: now}
	s.limit(q.Account)
	return q, nil
}

// prune drops what can no longer be used or answered. The caller holds the lock.
func (s *Quotes) prune(now time.Time) {
	for c, e := range s.entries {
		if (e.used && now.After(e.created.Add(usedKept))) || (!e.used && !now.Before(e.q.Expires)) {
			delete(s.entries, c)
		}
	}
}

// limit keeps one account within its caps, dropping the oldest. The caller holds the lock.
func (s *Quotes) limit(account string) {
	var all, live []*entry
	for _, e := range s.entries {
		if e.q.Account != account {
			continue
		}
		all = append(all, e)
		if !e.used {
			live = append(live, e)
		}
	}
	drop := func(es []*entry, keep int) {
		if len(es) <= keep {
			return
		}
		sort.Slice(es, func(i, j int) bool { return es[i].created.Before(es[j].created) })
		for _, e := range es[:len(es)-keep] {
			delete(s.entries, e.q.Code)
		}
	}
	drop(live, MaxLive)
	all = all[:0]
	for _, e := range s.entries {
		if e.q.Account == account {
			all = append(all, e)
		}
	}
	drop(all, maxKept)
}

// Len is how many codes are held, for tests and metrics.
func (s *Quotes) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// Taken is the result of Take.
type Taken struct {
	Quote Quote
	// Used is set when the code was spent before; Prior is then what its first use recorded, nil
	// while that is not known yet. A used code never places another order.
	Used  bool
	Prior any
	s     *Quotes
}

// Record keeps what happened to the order, so a later use of the code can return it. It does
// nothing on a code that was already used before this Take.
func (t Taken) Record(outcome any) {
	if t.Used {
		return
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if e := t.s.entries[t.Quote.Code]; e != nil {
		e.outcome = outcome
	}
}

// Prior gives what the first use of a code recorded, and whether the code was used. It spends nothing.
func (s *Quotes) Prior(account, code string) (outcome any, used bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(s.now())
	if e := s.entries[code]; e != nil && e.q.Account == account && e.used {
		return e.outcome, true
	}
	return nil, false
}

// Settle spends the code on an outcome that needs no request, such as an order that is already
// placed. It checks the code as Take does, except the fingerprint, and returns the quote it was made for.
func (s *Quotes) Settle(account, code, storeID string, total wolt.Money, outcome func(Quote) any) (Quote, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(s.now())
	e := s.entries[code]
	if e == nil || e.q.Account != account {
		return Quote{}, ErrUnknown
	}
	if e.used {
		return Quote{}, refusePlace("Check order_history.", "this code was used and what happened to it is not known")
	}
	if e.q.StoreID != storeID || e.q.Total != total {
		return Quote{}, ErrMismatch
	}
	e.used = true
	e.outcome = outcome(e.q)
	return e.q, nil
}

// Take spends the code. It checks that the code belongs to the account, is fresh, was made for
// this store and total, and that fingerprint (worked out from a fresh quote) is the one shown. A
// code that is already used gives its first outcome and checks nothing else. A wrong store or
// total leaves the code usable; a changed fingerprint spends it, so the order must be prepared again.
func (s *Quotes) Take(account, code, storeID string, total wolt.Money, fingerprint string) (Taken, error) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	e := s.entries[code]
	if e == nil || e.q.Account != account {
		return Taken{}, ErrUnknown
	}
	if e.used {
		return Taken{Quote: e.q, Used: true, Prior: e.outcome, s: s}, nil
	}
	if e.q.StoreID != storeID || e.q.Total != total {
		return Taken{}, ErrMismatch
	}
	e.used = true
	if e.q.Fingerprint != fingerprint {
		e.outcome = ErrChanged.Error()
		return Taken{}, ErrChanged
	}
	return Taken{Quote: e.q, s: s}, nil
}
