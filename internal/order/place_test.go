package order

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	northside = "8103c4446a50ecfeeda48265"
	milk      = "8d3adf81d8bd50a1bfaf646f"
	rye       = "5e7d0e5b5d71701d3c17a4ee"
	cornerID  = "415423f56be2c870389b5259"
	beer      = "3067f7b51f1016be633e471e"
)

// memAccounts is the account store and the session, in memory.
type memAccounts struct {
	mu  sync.Mutex
	rec accounts.Record
	set accounts.Settings
	tok string
}

func (m *memAccounts) WithSession(ctx context.Context, _ string, fn func(context.Context, string) error) error {
	return fn(ctx, m.tok)
}
func (m *memAccounts) Settings(context.Context, string) (accounts.Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.set, nil
}
func (m *memAccounts) Get(string) (accounts.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rec
	r.Attempts = append([]accounts.Attempt(nil), r.Attempts...)
	return r, nil
}
func (m *memAccounts) Update(_ string, fn func(*accounts.Record) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return fn(&m.rec)
}

func (m *memAccounts) attempts() []accounts.Attempt { r, _ := m.Get(""); return r.Attempts }

type pricer struct{ c *wolt.Client }

func (p pricer) Quote(ctx context.Context, tok string, b wolt.Basket, a wolt.Address) (shop.Bill, error) {
	return shop.Quote(ctx, p.c, tok, b, a)
}

type world struct {
	fake *devwolt.Server
	c    *wolt.Client
	acc  *memAccounts
	p    *Placer
	now  time.Time
	// beforeSend runs inside Purchase, just before the request is made.
	beforeSend func()
	// answer, when set, replaces Wolt's answer to the order request (after the request is sent).
	answer *wolt.Outcome
}

func (w *world) Purchase(ctx context.Context, tok string, r wolt.PurchaseRequest) wolt.Outcome {
	if w.beforeSend != nil {
		w.beforeSend()
	}
	out := w.c.Purchase(ctx, tok, r)
	if w.answer != nil {
		return *w.answer
	}
	return out
}
func (w *world) FindOrder(ctx context.Context, tok string, q wolt.OrderQuery) (*wolt.Order, error) {
	return w.c.FindOrder(ctx, tok, q)
}
func (w *world) DeleteBaskets(ctx context.Context, tok string, ids []string) error {
	return w.c.DeleteBaskets(ctx, tok, ids)
}

func newWorld(t *testing.T) *world {
	t.Helper()
	fake := devwolt.New(devwolt.Options{})
	ts := httptest.NewServer(fake)
	t.Cleanup(ts.Close)
	var opts []wolt.Option
	for _, h := range []wolt.Host{wolt.HostRestaurant, wolt.HostConsumer, wolt.HostAuth, wolt.HostPayment} {
		opts = append(opts, wolt.WithBaseURL(h, ts.URL))
	}
	opts = append(opts, wolt.WithOrdering(), wolt.WithLimiter(wolt.NewLimiter(1000, 1000, time.Now)))
	c := wolt.New(opts...)
	ctx := context.Background()
	tk, err := c.Refresh(ctx, devwolt.DevRefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	addrs, err := c.DeliveryInfo(ctx, tk.Access)
	if err != nil || len(addrs) == 0 {
		t.Fatal(err)
	}
	limit := wolt.Money{Amount: 100000, Currency: "EUR"}
	acc := &memAccounts{tok: tk.Access, set: accounts.Settings{Ordering: true, Limit: &limit, AddressID: addrs[0].ID}}
	w := &world{fake: fake, c: c, acc: acc, now: noon}
	qs := &Quotes{Now: func() time.Time { return w.now }, TTL: 2 * time.Hour}
	w.p = &Placer{
		Preparer: &Preparer{Accounts: acc, Wolt: c, Shop: pricer{c}, Quotes: qs},
		Wolt:     w, Attempts: acc, Now: func() time.Time { return w.now }, SendTimeout: 300 * time.Millisecond,
	}
	return w
}

func (w *world) fill(t *testing.T, store string, lines ...shop.Line) {
	t.Helper()
	slug := map[string]string{northside: "northside-market", cornerID: "corner-grocer"}[store]
	_, _, err := shop.Update(context.Background(), w.c, w.acc.tok, "acct", shop.Venue{ID: store, Slug: slug, Currency: "EUR"}, lines)
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) prepare(t *testing.T, store string) Quote {
	t.Helper()
	q, err := w.p.Preparer.Prepare(context.Background(), "acct", shop.Venue{ID: store})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func (w *world) basketLeft(t *testing.T, store string) bool {
	t.Helper()
	bs, err := w.c.Baskets(context.Background(), w.acc.tok)
	if err != nil {
		t.Fatal(err)
	}
	_, ok := shop.FindBasket(bs, store)
	return ok
}

// milkOrder fills a basket big enough to pay no small-order fee and prepares it.
func (w *world) milkOrder(t *testing.T) Quote {
	t.Helper()
	w.fill(t, northside, shop.Line{ItemID: milk, Quantity: 8})
	return w.prepare(t, northside)
}

func (w *world) place(q Quote) (Result, error) {
	return w.p.Place(context.Background(), "acct", q.Code, q.StoreID, q.Total)
}

func TestPlaceOrdersOnceAndRemovesTheBasket(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	res, err := w.place(q)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusPlaced || res.OrderID == "" || res.Charged != q.Total || res.Tracking == "" || len(res.Notes) == 0 {
		t.Fatalf("result = %+v", res)
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases", n)
	}
	if w.basketLeft(t, northside) {
		t.Fatal("the basket is still there after the order")
	}
	if a := w.acc.attempts(); len(a) != 1 || a[0].State != accounts.AttemptPlaced || a[0].OrderID != res.OrderID {
		t.Fatalf("attempts = %+v", a)
	}
}

func TestUsingTheCodeAgainReturnsTheFirstResultAndSendsNothing(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	first, err := w.place(q)
	if err != nil {
		t.Fatal(err)
	}
	again, err := w.place(q)
	if err != nil || again.OrderID != first.OrderID || again.Status != StatusPlaced {
		t.Fatalf("again = %+v, %v", again, err)
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases", n)
	}
}

func TestTwoPlacesWithOneCodeAtOnceSendOneOrder(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = w.place(q)
		}()
	}
	wg.Wait()
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases", n)
	}
}

func TestAnAttemptIsOnRecordAsSendingBeforeTheRequestGoes(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	var during []accounts.Attempt
	w.beforeSend = func() { during = w.acc.attempts() }
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 || during[0].State != accounts.AttemptSending {
		t.Fatalf("attempts while sending = %+v", during)
	}
}

func TestACancelledCallerDoesNotCutTheOrderShort(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	ctx, cancel := context.WithCancel(context.Background())
	w.beforeSend = cancel
	res, err := w.p.Place(ctx, "acct", q.Code, q.StoreID, q.Total)
	if err != nil || res.Status != StatusPlaced {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if a := w.acc.attempts(); len(a) != 1 || a[0].State != accounts.AttemptPlaced {
		t.Fatalf("attempts = %+v", a)
	}
	if w.basketLeft(t, northside) {
		t.Fatal("the basket was not removed")
	}
}

func TestATimedOutOrderLocksTheStoreUntilTheHistoryShowsItOrTimePasses(t *testing.T) {
	w := newWorld(t)
	w.fake.SetPurchaseMode(devwolt.PurchaseTimeout)
	q := w.milkOrder(t)
	res, err := w.place(q)
	if err != nil || res.Status != StatusUnknown {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if !w.basketLeft(t, northside) {
		t.Fatal("the basket went although the outcome is unknown")
	}
	if a := w.acc.attempts(); len(a) != 1 || a[0].State != accounts.AttemptUnknown {
		t.Fatalf("attempts = %+v", a)
	}
	// Same code: what happened the first time, no second request.
	if again, err := w.place(q); err != nil || again.Status != StatusUnknown {
		t.Fatalf("again = %+v, %v", again, err)
	}

	// A new code for the same store is refused while the earlier order is not found.
	w.fake.SetPurchaseMode(devwolt.PurchaseOK)
	q2 := w.prepare(t, northside)
	if _, err := w.place(q2); err == nil {
		t.Fatal("a second order was placed while the first is unknown")
	} else if ref, ok := IsRefusal(err); !ok || !ref.Placing {
		t.Fatalf("err = %v", err)
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases", n)
	}

	// The order shows in the history: the attempt is settled and the person can order again.
	id := w.fake.AddOrder(northside, map[string]int{milk: 8}, devwolt.StatusReceived, noon.Add(time.Minute))
	w.now = noon.Add(5 * time.Minute)
	res, err = w.place(q2)
	if err != nil || res.Status != StatusPlaced {
		t.Fatalf("after reconcile: %+v, %v", res, err)
	}
	if a := w.acc.attempts(); a[0].State != accounts.AttemptPlaced || a[0].OrderID != id {
		t.Fatalf("attempts = %+v", a)
	}
}

func TestTheLockEndsAfterTheSetTime(t *testing.T) {
	w := newWorld(t)
	w.fake.SetPurchaseMode(devwolt.PurchaseCut)
	q := w.milkOrder(t)
	if res, err := w.place(q); err != nil || res.Status != StatusUnknown {
		t.Fatalf("result = %+v, %v", res, err)
	}
	w.fake.SetPurchaseMode(devwolt.PurchaseOK)
	q2 := w.prepare(t, northside)
	if _, err := w.place(q2); err == nil {
		t.Fatal("ordered inside the lock time")
	}
	w.now = noon.Add(DefaultLockFor + time.Minute)
	if res, err := w.place(q2); err != nil || res.Status != StatusPlaced {
		t.Fatalf("after the lock time: %+v, %v", res, err)
	}
}

func TestACardConfirmationIsLeftToTheAppAndNotRetried(t *testing.T) {
	want := map[devwolt.PurchaseMode]string{devwolt.PurchaseCardConfirmation: StatusUnknown, devwolt.PurchaseRefused: StatusNeedsApp}
	for mode, status := range want {
		w := newWorld(t)
		w.fake.SetPurchaseMode(mode)
		q := w.milkOrder(t)
		res, err := w.place(q)
		if err != nil || res.Status != status || res.Reason == "" {
			t.Fatalf("mode %d: %+v, %v", mode, res, err)
		}
		if again, _ := w.place(q); again.Status != status {
			t.Fatalf("mode %d: again = %+v", mode, again)
		}
		if n := len(w.fake.Purchases()); n != 1 {
			t.Fatalf("mode %d: %d purchases", mode, n)
		}
		if !w.basketLeft(t, northside) {
			t.Fatalf("mode %d: the basket went", mode)
		}
	}
}

func TestAChangedBasketIsNotOrdered(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	w.fill(t, northside, shop.Line{ItemID: rye, Quantity: 1})
	if _, err := w.place(q); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v", err)
	}
	if n := len(w.fake.Purchases()); n != 0 {
		t.Fatalf("%d purchases", n)
	}
	if _, err := w.place(q); err == nil || len(w.fake.Purchases()) != 0 {
		t.Fatal("the spent code placed an order")
	}
}

func TestAnOrderAboveTheLimitOrWithTheWrongTotalIsNotOrdered(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	wrong := q.Total
	wrong.Amount--
	if _, err := w.p.Place(context.Background(), "acct", q.Code, q.StoreID, wrong); !errors.Is(err, ErrMismatch) {
		t.Fatalf("err = %v", err)
	}
	if _, err := w.p.Place(context.Background(), "acct", q.Code, cornerID, q.Total); err == nil {
		t.Fatal("ordered at another store")
	}
	low := wolt.Money{Amount: 500, Currency: "EUR"}
	w.acc.set.Limit = &low
	if _, err := w.place(q); err == nil {
		t.Fatal("ordered above the limit")
	} else if _, ok := IsRefusal(err); !ok {
		t.Fatalf("err = %v", err)
	}
	if n := len(w.fake.Purchases()); n != 0 {
		t.Fatalf("%d purchases", n)
	}
}

func TestRestrictedItemsAreListedAndTravelWithTheOrder(t *testing.T) {
	w := newWorld(t)
	w.fill(t, cornerID, shop.Line{ItemID: beer, Quantity: 6})
	q := w.prepare(t, cornerID)
	found := false
	for _, a := range q.Acknowledgments {
		found = found || bytes.Contains([]byte(a), []byte("Lager beer"))
	}
	if !found {
		t.Fatalf("acknowledgments = %v", q.Acknowledgments)
	}
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	if got := w.fake.Purchases(); len(got) != 1 || !bytes.Contains(got[0], []byte(`"type":"alcohol"`)) {
		t.Fatalf("purchase body lacks the restriction: %q", got)
	}
}

func TestAnOrderFoundInHistoryIsReturnedAndNothingNewIsSent(t *testing.T) {
	w := newWorld(t)
	w.fake.SetPurchaseMode(devwolt.PurchaseTimeout)
	q := w.milkOrder(t)
	if res, err := w.place(q); err != nil || res.Status != StatusUnknown {
		t.Fatalf("first: %+v, %v", res, err)
	}
	w.fake.SetPurchaseMode(devwolt.PurchaseOK)
	id := w.fake.AddOrder(northside, map[string]int{milk: 8}, devwolt.StatusReceived, noon.Add(time.Minute))
	q2 := w.prepare(t, northside)
	w.now = noon.Add(5 * time.Minute)

	res, err := w.place(q2)
	if err != nil || res.Status != StatusPlaced || res.OrderID != id || res.Tracking == "" || len(res.Notes) == 0 ||
		!strings.Contains(res.Notes[0], "already placed") {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases, want the one that timed out", n)
	}
	if w.basketLeft(t, northside) {
		t.Fatal("the basket is still there beside an order that exists")
	}
	if again, err := w.place(q2); err != nil || again.OrderID != id || len(w.fake.Purchases()) != 1 {
		t.Fatalf("second use of the code: %+v, %v", again, err)
	}
}

func TestThePurchaseCarriesTheBillAndTheItemFieldsWoltGave(t *testing.T) {
	w := newWorld(t)
	q := w.milkOrder(t)
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Items         []json.RawMessage `json:"items"`
		DeliveryPrice int64             `json:"delivery_price"`
		PreEstimate   string            `json:"client_pre_estimate"`
		Links         struct {
			ReturnURL string `json:"return_url"`
		} `json:"payment_links"`
		Shadow struct {
			DeliveryPrice int64 `json:"delivery_price"`
		} `json:"price_shadowing"`
	}
	if err := json.Unmarshal(w.fake.Purchases()[0], &body); err != nil {
		t.Fatal(err)
	}
	var bill struct {
		DeliveryPrice int64 `json:"delivery_price"`
	}
	_ = json.Unmarshal(q.Bill.Checkout.PurchaseValidation, &bill)
	if bill.DeliveryPrice == 0 || body.DeliveryPrice != bill.DeliveryPrice || body.Shadow.DeliveryPrice != bill.DeliveryPrice {
		t.Fatalf("delivery price %d, the bill says %d", body.DeliveryPrice, bill.DeliveryPrice)
	}
	if body.PreEstimate == "" || !strings.HasPrefix(body.Links.ReturnURL, "https://wolt.com/en/") ||
		!strings.HasSuffix(body.Links.ReturnURL, "/venue/northside-market/checkout") {
		t.Fatalf("estimate %q, return url %q", body.PreEstimate, body.Links.ReturnURL)
	}

	want, err := os.ReadFile("../wolt/testdata/purchase_request.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Items json.RawMessage `json:"items"`
	}
	_ = json.Unmarshal(want, &golden)
	got, _ := json.Marshal(map[string]any{"items": body.Items})
	wantItems, _ := json.Marshal(map[string]any{"items": golden.Items})
	if diff, err := shapeDiff(got, wantItems); err != nil || len(diff) > 0 {
		t.Fatalf("items differ from the web app's: %v, %v", diff, err)
	}
	var item map[string]any
	_ = json.Unmarshal(body.Items[0], &item)
	for _, k := range []string{"checksum", "vat_category_code", "vat_percentage_decimal", "baseprice", "original_price", "vat_percentage"} {
		if v, _ := item[k]; v == nil || v == "" || v == float64(0) {
			t.Fatalf("item has no %s: %v", k, item)
		}
	}
	if tags, _ := item["product_hierarchy_tags"].([]any); len(tags) == 0 {
		t.Fatalf("item has no hierarchy tags: %v", item)
	}
}

// shapeDiff lists the keys in which two JSON bodies differ, ignoring the values.
func shapeDiff(got, want []byte) ([]string, error) {
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(want, &w); err != nil {
		return nil, err
	}
	var out []string
	var walk func(path string, g, w any)
	walk = func(path string, g, w any) {
		switch gv := g.(type) {
		case map[string]any:
			wv, ok := w.(map[string]any)
			if !ok {
				return
			}
			for k, v := range gv {
				if x, ok := wv[k]; ok {
					walk(path+"."+k, v, x)
				} else {
					out = append(out, path+"."+k+": not in want")
				}
			}
			for k := range wv {
				if _, ok := gv[k]; !ok {
					out = append(out, path+"."+k+": missing")
				}
			}
		case []any:
			if wv, ok := w.([]any); ok && len(gv) > 0 && len(wv) > 0 {
				walk(path+"[]", gv[0], wv[0])
			}
		}
	}
	walk("", g, w)
	return out, nil
}

// timedOutOrder sends an order that times out and then shows up in the history.
func (w *world) timedOutOrder(t *testing.T) (Quote, string) {
	t.Helper()
	w.fake.SetPurchaseMode(devwolt.PurchaseTimeout)
	q := w.milkOrder(t)
	if res, err := w.place(q); err != nil || res.Status != StatusUnknown {
		t.Fatalf("first: %+v, %v", res, err)
	}
	w.fake.SetPurchaseMode(devwolt.PurchaseOK)
	return q, w.fake.AddOrder(northside, map[string]int{milk: 8}, devwolt.StatusReceived, noon.Add(time.Minute))
}

func TestAFoundOrderIsNotOrderedAgainWhenTheOldCodeIsGone(t *testing.T) {
	w := newWorld(t)
	q, id := w.timedOutOrder(t)
	w.now = noon.Add(5 * time.Minute)
	// The server restarted: the codes are gone.
	w.p.Preparer.Quotes = &Quotes{Now: func() time.Time { return w.now }, TTL: 2 * time.Hour}

	res, err := w.place(q)
	if err != nil || res.Status != StatusPlaced || res.OrderID != id || res.Tracking == "" {
		t.Fatalf("stale code: %+v, %v", res, err)
	}
	if w.basketLeft(t, northside) {
		t.Fatal("the basket is still there beside an order that exists")
	}
	if a := w.acc.attempts(); a[0].State != accounts.AttemptPlaced || a[0].OrderID != id {
		t.Fatalf("attempts = %+v", a)
	}
}

func TestPreparingAgainAfterAStaleCodeFindsNoBasketAndOrdersOnce(t *testing.T) {
	w := newWorld(t)
	q, _ := w.timedOutOrder(t)
	w.now = noon.Add(5 * time.Minute)
	w.p.Preparer.Quotes = &Quotes{Now: func() time.Time { return w.now }, TTL: 2 * time.Hour}
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	// Nothing is left to order: preparing again finds no basket.
	if _, err := w.p.Preparer.Prepare(context.Background(), "acct", shop.Venue{ID: northside}); err == nil {
		t.Fatal("prepared an order with no basket")
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases, want 1", n)
	}
}

func TestAnUnknownOrderIsStillLookedForAfterTheLock(t *testing.T) {
	w := newWorld(t)
	w.fake.SetPurchaseMode(devwolt.PurchaseTimeout)
	q := w.milkOrder(t)
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	w.fake.SetPurchaseMode(devwolt.PurchaseOK)
	id := w.fake.AddOrder(northside, map[string]int{milk: 8}, devwolt.StatusReceived, noon.Add(time.Minute))
	w.now = noon.Add(DefaultLockFor + time.Hour)
	q2 := w.prepare(t, northside)
	res, err := w.place(q2)
	if err != nil || res.OrderID != id || res.Status != StatusPlaced {
		t.Fatalf("after the lock: %+v, %v", res, err)
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases, want 1", n)
	}
	if w.basketLeft(t, northside) {
		t.Fatal("the basket was left")
	}
}

func TestAFoundOrderIsNotTakenForADifferentBasket(t *testing.T) {
	w := newWorld(t)
	w.fake.SetPurchaseMode(devwolt.PurchaseTimeout)
	q := w.milkOrder(t)
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	w.fake.SetPurchaseMode(devwolt.PurchaseOK)
	id := w.fake.AddOrder(northside, map[string]int{milk: 8}, devwolt.StatusReceived, noon.Add(time.Minute))
	w.fill(t, northside, shop.Line{ItemID: rye, Quantity: 1})
	q2 := w.prepare(t, northside)
	w.now = noon.Add(5 * time.Minute)

	_, err := w.place(q2)
	if ref, ok := IsRefusal(err); !ok || !strings.Contains(ref.Error(), id) {
		t.Fatalf("err = %v, want a refusal naming %s", err, id)
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases", n)
	}
	if !w.basketLeft(t, northside) {
		t.Fatal("the other basket was removed although nothing was sent for it")
	}
	if a := w.acc.attempts(); a[0].State != accounts.AttemptPlaced || a[0].OrderID != id {
		t.Fatalf("attempts = %+v", a)
	}
	// The same code later gets the same refusal, and still sends nothing.
	if _, err := w.place(q2); err == nil || len(w.fake.Purchases()) != 1 {
		t.Fatalf("second use: %v", err)
	}
}

func TestAnUnknownAnswerKeepsItsOrderIdAndIsConfirmedByTheHistory(t *testing.T) {
	w := newWorld(t)
	w.answer = &wolt.Outcome{Kind: wolt.OutcomeUnknown, OrderID: "a0000000000000000000beef", Reason: "status pending"}
	q := w.milkOrder(t)
	res, err := w.place(q)
	if err != nil || res.Status != StatusUnknown || res.OrderID != "a0000000000000000000beef" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if a := w.acc.attempts(); a[0].State != accounts.AttemptUnknown || a[0].OrderID != "a0000000000000000000beef" {
		t.Fatalf("attempts = %+v", a)
	}
	// The store is locked: Wolt named an order the history does not show, so nothing else is sent.
	w.answer = nil
	q2 := w.prepare(t, northside)
	if _, err := w.place(q2); err == nil {
		t.Fatal("ordered while the named order is not in the history")
	}
	if n := len(w.fake.Purchases()); n != 1 {
		t.Fatalf("%d purchases", n)
	}
}

func TestAnOrderInTheHistoryIsNotTakenForOneWoltNamedDifferently(t *testing.T) {
	w := newWorld(t)
	w.answer = &wolt.Outcome{Kind: wolt.OutcomeUnknown}
	q := w.milkOrder(t)
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	// The request really went through on the fake; the attempt names a different order, so the
	// history's order is not accepted for it.
	w.acc.rec.Attempts[0].OrderID = "a0000000000000000000dead"
	w.answer = nil
	q2 := w.prepare(t, northside)
	if _, err := w.place(q2); err == nil {
		t.Fatal("a different order was taken for the one Wolt named")
	}
}

func TestAttemptsStayBounded(t *testing.T) {
	w := newWorld(t)
	for i := range 50 {
		w.acc.rec.Attempts = append(w.acc.rec.Attempts, accounts.Attempt{
			Key: "old" + string(rune('a'+i%26)), Store: cornerID, State: accounts.AttemptPlaced,
			StartedAt: noon.Add(-30 * 24 * time.Hour), FinishedAt: noon.Add(-30 * 24 * time.Hour)})
	}
	q := w.milkOrder(t)
	if _, err := w.place(q); err != nil {
		t.Fatal(err)
	}
	if a := w.acc.attempts(); len(a) != 1 {
		t.Fatalf("%d attempts kept", len(a))
	}
}
