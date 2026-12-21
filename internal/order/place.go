package order

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	// DefaultLockFor is how long an order whose outcome is unknown keeps its store locked.
	DefaultLockFor = 30 * time.Minute
	// DefaultSendTimeout bounds the order request and the work around it, whatever the caller does.
	DefaultSendTimeout = 60 * time.Second
	// historySlack widens the window in which a lost order is looked for in the history.
	historySlack = 2 * time.Minute
	// attemptsKeptFor is how long finished attempts stay on the record.
	attemptsKeptFor = 7 * 24 * time.Hour
)

// Placement statuses.
const (
	StatusPlaced   = "placed"    // Wolt confirmed the order
	StatusNeedsApp = "needs_app" // nothing was ordered, or not by this server: finish it in the Wolt app
	StatusUnknown  = "unknown"   // the order may exist: check order_history
)

// Result is what happened to an order. It is kept so the same code later gets the same answer.
type Result struct {
	Status  string
	OrderID string
	Charged wolt.Money
	ETA     string
	// Tracking is the Wolt page that follows the order.
	Tracking string
	// Reason is in Wolt's words when Wolt gave any.
	Reason string
	// Notes are what the person should be told besides.
	Notes []string
}

// Purchaser is what Place needs of Wolt; *wolt.Client gives all of it.
type Purchaser interface {
	Purchase(ctx context.Context, tok string, r wolt.PurchaseRequest) wolt.Outcome
	FindOrder(ctx context.Context, tok string, q wolt.OrderQuery) (*wolt.Order, error)
	DeleteBaskets(ctx context.Context, tok string, ids []string) error
}

// AttemptStore keeps the attempts durably; *accounts.Store does.
type AttemptStore interface {
	Get(id string) (accounts.Record, error)
	Update(id string, fn func(*accounts.Record) error) error
}

// Placer places orders that were prepared, once each.
type Placer struct {
	Preparer *Preparer
	Wolt     Purchaser
	Attempts AttemptStore
	// Lang is the language of the tracking link; "en" when empty.
	Lang string
	// LockFor and SendTimeout default to DefaultLockFor and DefaultSendTimeout.
	LockFor, SendTimeout time.Duration
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

func (p *Placer) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Placer) lockFor() time.Duration {
	if p.LockFor > 0 {
		return p.LockFor
	}
	return DefaultLockFor
}

func (p *Placer) sendTimeout() time.Duration {
	if p.SendTimeout > 0 {
		return p.SendTimeout
	}
	return DefaultSendTimeout
}

func refusePlace(advice, format string, a ...any) error {
	return &Refusal{Reason: fmt.Sprintf(format, a...), Placing: true, Advice: advice}
}

const prepareAgain = "Prepare the order again."

// Place orders what the code was prepared for, if the store and total are the ones shown and the
// order is still exactly as shown. The request to Wolt is sent at most once per code, never retried,
// and finishes even if ctx is cancelled. A refusal is a *Refusal or one of the Err values of Quotes.
func (p *Placer) Place(ctx context.Context, account, code, storeID string, total wolt.Money) (Result, error) {
	defer shop.Lock(account, storeID)()
	qs := p.Preparer.Quotes

	if prior, used := qs.Prior(account, code); used {
		switch r := prior.(type) {
		case Result:
			return r, nil
		case string:
			return Result{}, refusePlace(prepareAgain, "%s", r)
		}
		return Result{}, refusePlace("Check order_history.", "this code was used and what happened to it is not known")
	}
	found, earlier, err := p.reconcile(ctx, account, storeID)
	if err != nil {
		return Result{}, err
	}
	if found != nil {
		return p.settleFound(ctx, account, code, storeID, total, found, earlier)
	}

	fresh, err := p.Preparer.Preview(ctx, account, shop.Venue{ID: storeID})
	if err != nil {
		var ref *Refusal
		if errors.As(err, &ref) {
			ref.Placing = true
		}
		return Result{}, err
	}
	taken, err := qs.Take(account, code, storeID, total, fresh.Fingerprint)
	if err != nil {
		return Result{}, err
	}

	res := p.send(ctx, account, code, fresh)
	taken.Record(res)
	return res, nil
}

// send records the attempt, sends the order once and records what came of it. The request runs on a
// context of its own so a caller who gives up cannot cut it short.
func (p *Placer) send(ctx context.Context, account, code string, q Quote) Result {
	started := p.now()
	key := accounts.AttemptKey(code)
	err := p.Attempts.Update(account, func(r *accounts.Record) error {
		accounts.PruneAttempts(r, started, attemptsKeptFor)
		r.Attempts = append(r.Attempts, accounts.Attempt{
			Key: key, Store: q.StoreID, Total: q.Total, Fingerprint: q.Fingerprint, State: accounts.AttemptSending, StartedAt: started})
		return nil
	})
	if err != nil {
		return Result{Status: StatusNeedsApp, Reason: "the order could not be recorded, so nothing was ordered"}
	}

	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.sendTimeout())
	defer cancel()
	var out wolt.Outcome
	sent := false
	req := p.purchaseRequest(q)
	err = p.session(dctx, account, func(ctx context.Context, tok string) error {
		sent = true
		out = p.Wolt.Purchase(ctx, tok, req)
		return nil
	})
	if !sent {
		p.finish(account, key, accounts.AttemptFailed, "", "no session, nothing sent")
		return Result{Status: StatusNeedsApp, Reason: "Wolt could not be reached with the sign-in, so nothing was ordered"}
	}
	if err != nil && out.Kind == 0 {
		out = wolt.Outcome{Kind: wolt.OutcomeUnknown}
	}

	switch out.Kind {
	case wolt.OutcomeSuccess:
		p.finish(account, key, accounts.AttemptPlaced, out.OrderID, "")
		return p.placed(dctx, account, q, out)
	case wolt.OutcomeUnknown:
		p.finish(account, key, accounts.AttemptUnknown, out.OrderID, out.Reason)
		return Result{Status: StatusUnknown, OrderID: out.OrderID, Reason: out.Reason, Notes: []string{
			"The order may or may not have gone through. Do not place it again: ordering at this store is locked for a while. Check order_history."}}
	default:
		p.finish(account, key, accounts.AttemptFailed, "", out.Reason)
		return Result{Status: StatusNeedsApp, Reason: out.Reason, Notes: []string{
			"Nothing was ordered. Finish this order in the Wolt app."}}
	}
}

func (p *Placer) session(ctx context.Context, account string, fn func(context.Context, string) error) error {
	return p.Preparer.Accounts.WithSession(ctx, account, fn)
}

// purchaseRequest is the order for a quote, in the one currency, to the one card and address shown.
func (p *Placer) purchaseRequest(q Quote) wolt.PurchaseRequest {
	b := q.Bill.Basket
	ret := wolt.AppLink(p.lang(), b.Country, b.CitySlug, b.Slug)
	if ret == "" {
		ret = "https://wolt.com/" + p.lang()
	}
	return wolt.PurchaseRequest{
		VenueID: b.VenueID, Country: b.Country, Currency: q.Total.Currency,
		ReturnURL: ret + "/checkout", PreEstimate: q.PreEstimate,
		Items: q.Items, CardID: q.Card.ID, DeliveryInfoID: q.Address.ID,
		Total: q.Total.Amount, DeliveryPrice: q.DeliveryPrice, CheckoutID: q.Bill.Checkout.ID,
	}
}

// placed builds the answer for a confirmed order and removes the basket. A basket that cannot be
// removed is reported, not fatal: the order exists.
func (p *Placer) placed(ctx context.Context, account string, q Quote, out wolt.Outcome) Result {
	res := Result{Status: StatusPlaced, OrderID: out.OrderID, Charged: out.Charged, ETA: out.ETA,
		Tracking: wolt.OrderLink(p.lang(), out.OrderID)}
	if res.Charged.Amount == 0 {
		res.Charged = q.Total
	}
	if res.ETA == "" {
		res.ETA = q.Expected
	}
	res.Notes = []string{"Loose items and substitutions can change the final charge slightly. Cancelling and refunds are done in the Wolt app."}
	p.dropBasket(ctx, account, q, &res)
	return res
}

// dropBasket removes the basket of an order that exists, and says so in res when it cannot.
func (p *Placer) dropBasket(ctx context.Context, account string, q Quote, res *Result) {
	id := q.Bill.Basket.ID
	if id == "" {
		return
	}
	err := p.session(ctx, account, func(ctx context.Context, tok string) error {
		return p.Wolt.DeleteBaskets(ctx, tok, []string{id})
	})
	if err != nil {
		res.Notes = append(res.Notes, "The order is placed, but the basket could not be removed; it can be cleared in the Wolt app.")
	}
}

// alreadyPlaced is the answer for an earlier order that was found in the history.
func (p *Placer) alreadyPlaced(q Quote, o *wolt.Order) Result {
	charged := q.Total
	if o.Currency != "" && o.TotalMinor > 0 {
		charged = wolt.Money{Amount: o.TotalMinor, Currency: o.Currency}
	}
	return Result{Status: StatusPlaced, OrderID: o.ID, Charged: charged, ETA: q.Expected,
		Tracking: wolt.OrderLink(p.lang(), o.ID),
		Notes:    []string{"This order was already placed earlier and was found in the order history, so nothing new was sent. Cancelling and refunds are done in the Wolt app."}}
}

func (p *Placer) lang() string {
	if p.Lang != "" {
		return p.Lang
	}
	return "en"
}

// finish records how an attempt ended. A failure to write is logged only: the attempt stays
// "sending", which a restart turns into unknown, which locks the store and is looked up in history.
func (p *Placer) finish(account, key string, state accounts.AttemptState, orderID, outcome string) {
	now := p.now()
	err := p.Attempts.Update(account, func(r *accounts.Record) error {
		if a := accounts.FindAttempt(r, key); a != nil {
			a.State, a.FinishedAt, a.OrderID, a.Outcome = state, now, orderID, outcome
		}
		return nil
	})
	if err != nil {
		log.Printf("order: could not record the end of an attempt")
	}
}

// settleFound answers a place request when the history shows an earlier, unconfirmed order. It never
// sends. When the basket is the one that order was made from, the answer is that order and the
// basket is removed, whatever the state of the code. When it is another basket, the request is
// refused and the basket left. The earlier attempt is recorded as placed only once that is done.
func (p *Placer) settleFound(ctx context.Context, account, code, storeID string, total wolt.Money, found *wolt.Order, earlier accounts.Attempt) (Result, error) {
	same := func(fingerprint string) bool { return earlier.Fingerprint != "" && fingerprint == earlier.Fingerprint }
	other := refusePlace("Check order_history.",
		"order %s was already placed at this store; this basket is a different order, so nothing was sent", found.ID)

	var res Result
	q, err := p.Preparer.Quotes.Settle(account, code, storeID, total, func(q Quote) any {
		if !same(q.Fingerprint) {
			return other.Error()
		}
		res = p.alreadyPlaced(q, found)
		return res
	})
	switch {
	case err == nil:
		if !same(q.Fingerprint) {
			p.finish(account, earlier.Key, accounts.AttemptPlaced, found.ID, "found in order history")
			return Result{}, other
		}
		p.dropBasket(ctx, account, q, &res)
	case errors.Is(err, ErrMismatch):
		return Result{}, err
	default:
		// The code is no longer usable, so the basket as it stands is checked instead.
		fresh, perr := p.Preparer.Preview(ctx, account, shop.Venue{ID: storeID})
		switch {
		case perr != nil:
			res = p.alreadyPlaced(Quote{Total: earlier.Total}, found)
			res.Notes = append(res.Notes, "The basket could not be checked, so it was left; clear it in the Wolt app if it is still there.")
		case !same(fresh.Fingerprint):
			p.finish(account, earlier.Key, accounts.AttemptPlaced, found.ID, "found in order history")
			return Result{}, other
		default:
			res = p.alreadyPlaced(fresh, found)
			p.dropBasket(ctx, account, fresh, &res)
		}
	}
	p.finish(account, earlier.Key, accounts.AttemptPlaced, found.ID, "found in order history")
	return res, nil
}

// reconcile looks in the person's history for the order of an earlier attempt at this store whose
// outcome is unknown, however long ago it started. One that is found is returned with its attempt.
// One that is not found refuses the new order until LockFor has passed since it started; after that
// it is no longer waited for, but is still looked for each time.
func (p *Placer) reconcile(ctx context.Context, account, storeID string) (*wolt.Order, accounts.Attempt, error) {
	rec, err := p.Attempts.Get(account)
	if err != nil {
		return nil, accounts.Attempt{}, refusePlace("Try again shortly.", "the person's earlier orders could not be read")
	}
	now := p.now()
	for _, a := range rec.Attempts {
		if a.Store != storeID || (a.State != accounts.AttemptUnknown && a.State != accounts.AttemptSending) {
			continue
		}
		var found *wolt.Order
		lookErr := p.session(ctx, account, func(ctx context.Context, tok string) error {
			var err error
			found, err = p.Wolt.FindOrder(ctx, tok, wolt.OrderQuery{
				StoreID: storeID, Since: a.StartedAt.Add(-historySlack),
				Until: a.StartedAt.Add(p.sendTimeout() + historySlack), TotalMinor: a.Total.Amount, OrderID: a.OrderID})
			return err
		})
		// When Wolt named the order, only that order counts, and it is looked for by id.
		if lookErr == nil && found != nil && (a.OrderID == "" || found.ID == a.OrderID) {
			return found, a, nil
		}
		if lookErr != nil || now.Sub(a.StartedAt) < p.lockFor() {
			return nil, accounts.Attempt{}, refusePlace("Check order_history; do not order again until it shows the earlier order or has had time to.",
				"an earlier order's outcome is unknown")
		}
	}
	return nil, accounts.Attempt{}, nil
}
