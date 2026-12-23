package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/access"
	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// historyEnv is a signed-in call against the dev Wolt, with an order on its way and a delivered one.
func historyEnv(t *testing.T) (e basketEnv, onItsWay, delivered string) {
	return historyWorld(t, true)
}

// wraps stand between the client and the dev Wolt, to make single answers go wrong.
func historyWorld(t *testing.T, active bool, wraps ...func(*devwolt.Server) http.Handler) (e basketEnv, onItsWay, delivered string) {
	t.Helper()
	srv := devwolt.New(devwolt.Options{})
	var h http.Handler = srv
	for _, wrap := range wraps {
		h = wrap(srv)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	var opts []wolt.Option
	for _, h := range []wolt.Host{wolt.HostRestaurant, wolt.HostConsumer, wolt.HostAuth, wolt.HostPayment} {
		opts = append(opts, wolt.WithBaseURL(h, ts.URL))
	}
	w := wolt.New(append(opts, wolt.WithLimiter(wolt.NewLimiter(1000, 1000, time.Now)))...)
	tk, err := w.Refresh(t.Context(), devwolt.DevRefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	delivered = srv.AddOrder(northsideID, map[string]int{beerID: 1}, devwolt.StatusDelivered, day)
	if active {
		onItsWay = srv.AddOrder(northsideID, map[string]int{milkID: 2}, devwolt.StatusAcknowledged, day.Add(time.Hour))
	}
	acc := &basketAccounts{token: tk.Access}
	d := newDeps(t, acc)
	d.Wolt = w
	return basketEnv{c: &Call{ID: "ann", d: d}, w: w, tok: tk.Access}, onItsWay, delivered
}

func TestOrderHistoryShowsItemsAndLiveStateOnlyForOrdersOnTheirWay(t *testing.T) {
	t.Parallel()
	e, onItsWay, delivered := historyEnv(t)
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	os := out.(historyOut).Orders
	if len(os) != 2 || os[0].OrderID != onItsWay || os[1].OrderID != delivered || !strings.Contains(said, "update_basket") {
		t.Fatalf("orders %+v said %q", os, said)
	}
	a, d := os[0], os[1]
	if !a.OnItsWay || a.Status.Text != "Being prepared" || a.ArrivesInMin == nil || a.ArrivesInMin.Text != "30-40" ||
		a.Link != "https://wolt.com/en/me/order-tracking/"+onItsWay || a.Total == nil || a.Total.Currency != "EUR" ||
		len(a.Items) != 1 || a.Items[0].ID != milkID || a.Items[0].Quantity != 2 {
		t.Fatalf("order on its way = %+v", a)
	}
	if d.OnItsWay || d.Link != "" || d.ArrivesInMin != nil || d.Status.Text != "Delivered" {
		t.Fatalf("delivered order = %+v", d)
	}
	if a.DeliveryCode != nil {
		t.Fatal("history gave a delivery code")
	}
}

func TestOrderHistoryTellsFailedPaymentsApartFromOrders(t *testing.T) {
	t.Parallel()
	var srv *devwolt.Server
	broken := false
	e, _, _ := historyWorld(t, true, func(s *devwolt.Server) http.Handler {
		srv = s
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if broken && r.URL.Path == "/order-tracking-api/v1/order_history/" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			s.ServeHTTP(w, r)
		})
	})
	failed := srv.AddOrder(northsideID, map[string]int{milkID: 1}, devwolt.StatusUnpaid, time.Now())
	srv.AddOrder(northsideID, map[string]int{milkID: 1}, devwolt.StatusUnpaid, time.Now().Add(-8*24*time.Hour))
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	h := out.(historyOut)
	if len(h.Orders) != 2 || len(h.Failed) != 1 || !strings.Contains(said, "payment of 1 order(s) failed") {
		t.Fatalf("%+v said %q", h, said)
	}
	if f := h.Failed[0]; f.OrderID != failed || f.Number != "512" || f.Provider != "devpay" || f.Untrusted.Text != "Payment authorization failed" || f.Total == nil {
		t.Errorf("failed = %+v", f)
	}
	broken = true
	if out, said, err = orderHistory(t.Context(), e.c, historyIn{}); err != nil || len(out.(historyOut).Orders) != 2 || !strings.Contains(said, "could not be read") {
		t.Errorf("%+v said %q, %v", out, said, err)
	}
}

func TestOrderHistoryHonoursTheLimit(t *testing.T) {
	t.Parallel()
	e, _, _ := historyEnv(t)
	out, _, err := orderHistory(t.Context(), e.c, historyIn{Limit: 1})
	if err != nil || len(out.(historyOut).Orders) != 1 {
		t.Fatalf("out %+v err %v", out, err)
	}
}

func TestTrackOrderWithoutAnIDFollowsOnlyOrdersOnTheirWay(t *testing.T) {
	t.Parallel()
	e, onItsWay, _ := historyEnv(t)
	out, _, err := trackOrder(t.Context(), e.c, trackIn{})
	if err != nil {
		t.Fatal(err)
	}
	os := out.(trackOut).Orders
	if len(os) != 1 || os[0].OrderID != onItsWay || os[0].Status.Text != "Being prepared" ||
		os[0].DeliveryCode == nil || os[0].DeliveryCode.Text != "482" || os[0].Link == "" || os[0].Store != "northside-market" {
		t.Fatalf("orders = %+v", os)
	}
}

func TestTrackOrderByIDOfADeliveredOrderHasNoCodeAndSaysDelivered(t *testing.T) {
	t.Parallel()
	e, _, delivered := historyEnv(t)
	out, _, err := trackOrder(t.Context(), e.c, trackIn{OrderID: delivered})
	if err != nil {
		t.Fatal(err)
	}
	o := out.(trackOut).Orders[0]
	if o.Status.Text != "Order delivered" || o.OnItsWay || o.DeliveryCode != nil || o.ArrivesInMin != nil {
		t.Fatalf("order = %+v", o)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(strings.ToLower(string(raw)), "address") {
		t.Fatalf("answer mentions an address: %s", raw)
	}
}

func TestTrackOrderSaysSoWhenNothingIsOnItsWay(t *testing.T) {
	t.Parallel()
	e, _, _ := historyWorld(t, false)
	out, said, err := trackOrder(t.Context(), e.c, trackIn{})
	if err != nil || len(out.(trackOut).Orders) != 0 || !strings.Contains(said, "No orders are on their way") {
		t.Fatalf("out %+v said %q err %v", out, said, err)
	}
}

func TestTrackOrderRefusesABadOrUnknownID(t *testing.T) {
	t.Parallel()
	e, _, _ := historyEnv(t)
	for _, id := range []string{"../x", "ffffffffffffffffffffffff"} {
		if _, _, err := trackOrder(t.Context(), e.c, trackIn{OrderID: id}); err == nil {
			t.Fatalf("id %q was not refused", id)
		} else if !errors.As(err, new(refusal)) {
			t.Fatalf("id %q: err %v is not a plain refusal", id, err)
		}
	}
}

func TestOrderHistoryShowsGramsForAWeighedLineAndAnUnambiguousDate(t *testing.T) {
	t.Parallel()
	e, _, _ := historyEnv(t)
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	d := out.(historyOut).Orders[1]
	if d.Placed == nil || d.Placed.Text != "1 Dec 2026, 12:00 local time, no zone given" {
		t.Fatalf("placed = %+v", d.Placed)
	}
	if !strings.Contains(said, "grams") {
		t.Fatalf("said %q", said)
	}
}

func TestPlacedTextKeepsAnUnreadableDateAsItIs(t *testing.T) {
	t.Parallel()
	if got := placedText("14/03/2027, 19:05"); got != "14 Mar 2027, 19:05 local time, no zone given" {
		t.Fatalf("got %q", got)
	}
	if got := placedText("Today"); got != "Today" {
		t.Fatalf("got %q", got)
	}
}

func TestWeighedLineInHistoryCarriesGramsNotQuantity(t *testing.T) {
	t.Parallel()
	v := historyView("en", wolt.Order{ID: "x", Items: []wolt.OrderItem{{ID: "a", Name: "Apples", Count: 1, Grams: 500}, {ID: "b", Name: "Milk", Count: 2}}})
	b, _ := json.Marshal(v.Items)
	if !strings.Contains(string(b), `"grams":500`) || strings.Contains(string(b), `"quantity":1`) || !strings.Contains(string(b), `"quantity":2`) {
		t.Fatalf("items = %s", b)
	}
}

// twoOnTheirWay has two orders on their way, the newer of which answers its live state with live.
func twoOnTheirWay(t *testing.T, live http.HandlerFunc) (e basketEnv, bad, good string) {
	t.Helper()
	var srv *devwolt.Server
	var failing atomic.Value
	failing.Store("")
	e, good, _ = historyWorld(t, true, func(s *devwolt.Server) http.Handler {
		srv = s
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v2/order_details/by_ids" && r.URL.Query().Get("purchases") == failing.Load() {
				live(w, r)
				return
			}
			s.ServeHTTP(w, r)
		})
	})
	bad = srv.AddOrder(northsideID, map[string]int{milkID: 1}, devwolt.StatusAcknowledged, time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))
	failing.Store(bad)
	return e, bad, good
}

func answering(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
}

func hanging(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func TestOrderHistoryAndTrackingKeepTheRestWhenOneLiveStatusFails(t *testing.T) {
	t.Parallel()
	for name, live := range map[string]http.HandlerFunc{
		"fails": answering(http.StatusBadGateway), "runs out of time": hanging,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, bad, good := twoOnTheirWay(t, live)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			out, said, err := orderHistory(ctx, e.c, historyIn{})
			if err != nil {
				t.Fatal(err)
			}
			os := out.(historyOut).Orders
			if len(os) != 3 || os[0].OrderID != bad || os[0].Problem == "" || os[0].Total == nil || len(os[0].Items) != 1 ||
				os[2].Problem != "" || !strings.Contains(said, "problem") {
				t.Fatalf("orders %+v said %q", os, said)
			}

			ctx, cancel = context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			out, said, err = trackOrder(ctx, e.c, trackIn{})
			if err != nil {
				t.Fatal(err)
			}
			tr := out.(trackOut).Orders
			if len(tr) != 2 || tr[0].OrderID != bad || tr[0].Problem == "" || tr[0].Untrusted.Name == "" ||
				tr[1].OrderID != good || !strings.Contains(said, "problem") {
				t.Fatalf("orders %+v said %q", tr, said)
			}
		})
	}
}

func TestAnOrderWoltHasNoLiveStatusForIsNotCalledPartial(t *testing.T) {
	t.Parallel()
	e, bad, good := twoOnTheirWay(t, answering(http.StatusNotFound))
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	os := out.(historyOut).Orders
	if len(os) != 3 || os[0].OrderID != bad || os[0].Problem != "" || strings.Contains(said, "partial") {
		t.Fatalf("orders %+v said %q", os, said)
	}
	out, said, err = trackOrder(t.Context(), e.c, trackIn{})
	if err != nil {
		t.Fatal(err)
	}
	tr := out.(trackOut).Orders
	if len(tr) != 2 || tr[0].OrderID != bad || tr[0].Problem != "" || tr[0].Untrusted.Name == "" ||
		tr[1].OrderID != good || strings.Contains(said, "partial") {
		t.Fatalf("orders %+v said %q", tr, said)
	}
}

func TestLiveOrdersPastTheCapAreListedWithAProblem(t *testing.T) {
	t.Parallel()
	var srv *devwolt.Server
	e, oldest, _ := historyWorld(t, true, func(s *devwolt.Server) http.Handler {
		srv = s
		return s
	})
	for i := range maxLive {
		srv.AddOrder(northsideID, map[string]int{milkID: 1}, devwolt.StatusAcknowledged, time.Date(2026, 12, 2, i, 0, 0, 0, time.UTC))
	}
	out, _, err := orderHistory(t.Context(), e.c, historyIn{Limit: maxOrders})
	if err != nil {
		t.Fatal(err)
	}
	history := out.(historyOut).Orders
	out, said, err := trackOrder(t.Context(), e.c, trackIn{})
	if err != nil {
		t.Fatal(err)
	}
	for name, os := range map[string][]orderView{"history": history[:maxLive+1], "tracking": out.(trackOut).Orders} {
		if len(os) != maxLive+1 || os[maxLive-1].Problem != "" || os[maxLive].OrderID != oldest || os[maxLive].Problem == "" {
			t.Errorf("%s: %+v", name, os)
		}
	}
	if !strings.Contains(said, "partial") {
		t.Errorf("said %q", said)
	}
}

func TestOrderHistoryAndTrackingStopOnARefusedToken(t *testing.T) {
	t.Parallel()
	e, _, _ := twoOnTheirWay(t, answering(http.StatusUnauthorized))
	if _, _, err := orderHistory(t.Context(), e.c, historyIn{}); !errors.Is(err, wolt.ErrUnauthorized) {
		t.Fatalf("history err = %v", err)
	}
	if _, _, err := trackOrder(t.Context(), e.c, trackIn{}); !errors.Is(err, wolt.ErrUnauthorized) {
		t.Fatalf("track err = %v", err)
	}
}

func TestTrackOrderByIDGivesItsOwnError(t *testing.T) {
	t.Parallel()
	e, bad, _ := twoOnTheirWay(t, answering(http.StatusBadGateway))
	var tr *wolt.TransientError
	if _, _, err := trackOrder(t.Context(), e.c, trackIn{OrderID: bad}); !errors.As(err, &tr) {
		t.Fatalf("err = %v", err)
	}
}

func TestOrdersInAnUnknownCurrencyAreShownWithoutATotal(t *testing.T) {
	t.Parallel()
	var srv *devwolt.Server
	e, onItsWay, delivered := historyWorld(t, true, func(s *devwolt.Server) http.Handler {
		srv = s
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, r)
			body := rec.Body.Bytes()
			switch r.URL.Path {
			case "/order-xp/web/v1/pages/orders": // only the newest order's total
				body = bytes.Replace(body, []byte(`"EUR`), []byte(`"UAH`), 1)
			case "/v2/order_details/by_ids":
				body = bytes.ReplaceAll(body, []byte(`"EUR"`), []byte(`"UAH"`))
			}
			maps.Copy(w.Header(), rec.Header())
			w.Header().Del("Content-Length")
			w.WriteHeader(rec.Code)
			_, _ = w.Write(body)
		})
	})
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	os := out.(historyOut).Orders
	if len(os) != 2 || os[0].Total != nil || !strings.Contains(os[0].Problem, "currency") || os[1].OrderID != delivered ||
		os[1].Total == nil || os[1].Problem != "" || !strings.Contains(said, "problem") {
		t.Fatalf("orders %+v said %q", os, said)
	}
	out, _, err = trackOrder(t.Context(), e.c, trackIn{OrderID: onItsWay})
	if err != nil {
		t.Fatal(err)
	}
	if o := out.(trackOut).Orders[0]; o.Total != nil || !strings.Contains(o.Problem, "currency") {
		t.Fatalf("order = %+v", o)
	}
}

func TestOrderHistoryNamesTheStoreTheOtherToolsTake(t *testing.T) {
	t.Parallel()
	e, _, _ := historyEnv(t)
	out, _, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	o := out.(historyOut).Orders[0]
	if _, err := e.w.VenueDynamic(t.Context(), e.tok, o.Store, 0, 0); err != nil || o.StoreID == "" {
		t.Fatalf("store %q of order %+v: %v", o.Store, o, err)
	}
	b, _ := json.Marshal(historyView("en", wolt.Order{ID: "x"}))
	if strings.Contains(string(b), `"store":`) {
		t.Fatalf("an order without a slug gave %s", b)
	}
}

func TestAnOrderOnItsWayIsTimedInUTCAsOrderMessagesAre(t *testing.T) {
	t.Parallel()
	e, _, _ := historyEnv(t)
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	if o := out.(historyOut).Orders[0]; o.PlacedUTC != "2026-12-01 13:00 UTC" || !strings.Contains(said, "placed_utc") {
		t.Errorf("history: %q, said %q", o.PlacedUTC, said)
	}
	out, _, err = trackOrder(t.Context(), e.c, trackIn{})
	if err != nil {
		t.Fatal(err)
	}
	if o := out.(trackOut).Orders[0]; o.PlacedUTC != "2026-12-01 13:00 UTC" {
		t.Errorf("tracking: %q", o.PlacedUTC)
	}
}

func TestAFinishedOrdersUTCTimeComesFromTrackOrderByID(t *testing.T) {
	t.Parallel()
	e, _, delivered := historyEnv(t)
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	if o := out.(historyOut).Orders[1]; o.PlacedUTC != "" || !strings.Contains(said, "track_order with its id") {
		t.Errorf("history: %q, said %q", o.PlacedUTC, said)
	}
	out, _, err = trackOrder(t.Context(), e.c, trackIn{OrderID: delivered})
	if err != nil {
		t.Fatal(err)
	}
	if o := out.(trackOut).Orders[0]; o.PlacedUTC != "2026-12-01 12:00 UTC" {
		t.Errorf("tracking: %q", o.PlacedUTC)
	}
}

func TestAnAnswerWithoutAListOfOrdersIsNotCalledNoOrders(t *testing.T) {
	t.Parallel()
	for body, listed := range map[string]bool{`{}`: false, `{"orders":[]}`: true} {
		e, _, _ := historyWorld(t, false, func(next *devwolt.Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/pages/orders") {
					_, _ = w.Write([]byte(body))
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		_, history, err := orderHistory(t.Context(), e.c, historyIn{})
		if err != nil {
			t.Fatal(err)
		}
		_, tracked, err := trackOrder(t.Context(), e.c, trackIn{})
		if err != nil {
			t.Fatal(err)
		}
		for said, none := range map[string]string{history: "There are no orders yet.", tracked: "No orders are on their way."} {
			if (said == none) != listed || strings.Contains(said, "no list of orders") == listed {
				t.Errorf("%s: said %q", body, said)
			}
		}
	}
}

func TestOrderHistoryWalksBackThroughEveryOrderByCursor(t *testing.T) {
	t.Parallel()
	var srv *devwolt.Server
	e, _, _ := historyWorld(t, true, func(s *devwolt.Server) http.Handler { srv = s; return s })
	want := 2*devwolt.OrdersPerPage + 7
	day := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for range want - 2 {
		srv.AddOrder(northsideID, map[string]int{milkID: 1}, devwolt.StatusDelivered, day)
	}
	newest := srv.AddOrder(northsideID, map[string]int{milkID: 1}, devwolt.StatusAcknowledged, day)
	want++
	srv.AddOrder(northsideID, map[string]int{milkID: 1}, devwolt.StatusUnpaid, time.Now())

	seen, cursor, said := map[string]bool{}, "", ""
	for call := 0; ; call++ {
		out, s, err := orderHistory(t.Context(), e.c, historyIn{Limit: maxOrders, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		h := out.(historyOut)
		if call == 0 && (h.Orders[0].OrderID != newest || h.Orders[0].Status.Text != "Being prepared" || len(h.Failed) != 1) {
			t.Fatalf("the newest orders = %+v, failed %+v", h.Orders[0], h.Failed)
		}
		if call > 0 && (len(h.Failed) != 0 || strings.Contains(s, "failed")) {
			t.Fatalf("older orders came with failed payments: %+v, said %q", h.Failed, s)
		}
		for _, o := range h.Orders {
			if seen[o.OrderID] {
				t.Fatalf("order %s was listed twice", o.OrderID)
			}
			seen[o.OrderID] = true
		}
		if cursor, said = h.Next, s; cursor == "" {
			break
		}
		if !strings.Contains(s, "pass next_cursor as cursor") || strings.Contains(cursor, "older-than") {
			t.Fatalf("said %q with cursor %q", s, cursor)
		}
		if call > want {
			t.Fatal("the cursor never ends")
		}
	}
	if len(seen) != want || !strings.Contains(said, "These are the oldest") {
		t.Fatalf("%d of %d orders listed, last said %q", len(seen), want, said)
	}
}

func TestOrderHistoryRefusesACursorItDidNotGive(t *testing.T) {
	t.Parallel()
	e, _, _ := historyEnv(t)
	for name, cursor := range map[string]string{
		"not a cursor":            "next",
		"a cursor to nowhere":     historyCursor{}.String(),
		"a page Wolt gave no one": historyCursor{Page: "older-than-ffffffffffffffffffffffff"}.String(),
		"a page of no shape":      historyCursor{Page: "a\nb"}.String(),
	} {
		_, _, err := orderHistory(t.Context(), e.c, historyIn{Cursor: cursor})
		var r refusal
		if !errors.As(err, &r) || !strings.Contains(r.Error(), "Leave cursor out") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestOrderHistorySaysSoWhenOlderOrdersCannotBeFollowed(t *testing.T) {
	t.Parallel()
	e, _, _ := historyWorld(t, false, func(next *devwolt.Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pages/orders") {
				_, _ = w.Write([]byte(`{"orders":[],"next_page_token":{"page":2}}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil || out.(historyOut).Next != "" || !strings.Contains(said, "cannot be followed here") {
		t.Fatalf("out %+v said %q, %v", out, said, err)
	}
}

const purchasePage = "/order-tracking-api/v1/order_history/purchase/"

// chose is a combo's options as the order list gives them: a side, a drink, and extra cheese taken so many times.
func chose(side, drink string, cheese int) string {
	group := func(group, option string, count int) string {
		return fmt.Sprintf(`{"id":"%s","values":[{"id":"%s","count":%d}]}`, comboGroup+group, option, count)
	}
	return "[" + group("2", side, 1) + "," + group("3", drink, 1) + "," + group("5", comboOption+"09", cheese) + "]"
}

// dishWorld has a plain order and a newer one of two combos that differ in their options; answer, unless nil, may
// answer a request itself, by returning true.
func dishWorld(t *testing.T, answer func(w http.ResponseWriter, r *http.Request) bool) (e basketEnv, srv *devwolt.Server, dishes string) {
	t.Helper()
	e, _, _ = historyWorld(t, false, func(s *devwolt.Server) http.Handler {
		srv = s
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if answer == nil || !answer(w, r) {
				s.ServeHTTP(w, r)
			}
		})
	})
	dishes = srv.AddDishes(northsideID, []devwolt.Dish{
		{ItemID: comboID, Count: 2, Options: chose(comboOption+"03", drinkSprite, 2)},
		{ItemID: comboID, Count: 1, Options: chose(comboOption+"02", drinkFanta, 1)},
	}, devwolt.StatusDelivered, time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))
	return e, srv, dishes
}

func TestOrderHistoryNamesTheOptionsChosenOnEachDish(t *testing.T) {
	t.Parallel()
	e, srv, dishes := dishWorld(t, nil)
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	o := out.(historyOut).Orders[0]
	if o.OrderID != dishes || o.Problem != "" || len(o.Items) != 2 || !strings.Contains(said, "[] where it shows []") {
		t.Fatalf("order %+v said %q", o, said)
	}
	var got []string
	for _, l := range o.Items {
		for _, g := range l.Options {
			for _, p := range g.Picks {
				if p.Price == nil || p.Note != "" {
					t.Fatalf("pick = %+v", p)
				}
				got = append(got, fmt.Sprintf("%s: %d %s %s", g.Untrusted.Name, p.Count, p.Untrusted.Name, p.Price))
			}
		}
	}
	want := []string{"Choose a side: 1 Country potatoes EUR 260.00", "Choose a side: 1 Sprite EUR 0.00", "Extras: 2 Extra cheese EUR 230.00",
		"Choose a side: 1 French fries EUR 0.00", "Choose a side: 1 Fanta EUR 0.00", "Extras: 1 Extra cheese EUR 230.00"}
	if !slices.Equal(got, want) {
		t.Errorf("options = %q", got)
	}
	raw, _ := json.Marshal(out)
	for _, personal := range []string{"Esimerkkikatu", "+358", "Ring the bell"} {
		if strings.Contains(string(raw), personal) {
			t.Errorf("the answer holds %q", personal)
		}
	}
	var pages []string
	for _, c := range srv.Calls() {
		if id, ok := strings.CutPrefix(c.Path, purchasePage); ok {
			pages = append(pages, id)
		}
	}
	if !slices.Equal(pages, []string{dishes}) {
		t.Errorf("asked for the pages of %v, want only the order with options", pages)
	}
}

func TestOptionsWhoseNamesCannotBeReadAreStillListedByIDAndCount(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]http.HandlerFunc{
		"fails":             answering(http.StatusBadGateway),
		"is not known":      answering(http.StatusNotFound),
		"runs out of time":  hanging,
		"is another order":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"order_id":"x","items":[]}`)) },
		"has other options": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, dishes := dishWorld(t, func(w http.ResponseWriter, r *http.Request) bool {
				id, page := strings.CutPrefix(r.URL.Path, purchasePage)
				switch {
				case !page:
					return false
				case answer != nil:
					answer(w, r)
				default:
					_, _ = fmt.Fprintf(w, `{"order_id":%q,"currency":"EUR","items":[{"id":%q,"options":[{"id":%q,"name":"Drink","values":[{"id":%q,"name":"Cola","count":1,"price":0}]}]}]}`,
						id, comboID, comboGroup+"3", comboOption+"04")
				}
				return true
			})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			out, said, err := orderHistory(ctx, e.c, historyIn{})
			if err != nil {
				t.Fatal(err)
			}
			os := out.(historyOut).Orders
			if len(os) != 2 || os[0].OrderID != dishes || !strings.Contains(os[0].Problem, "item_options") || os[1].Problem != "" ||
				!strings.Contains(said, "partial") {
				t.Fatalf("orders %+v said %q", os, said)
			}
			extras := os[0].Items[0].Options[2]
			if p := extras.Picks[0]; extras.Group != comboGroup+"5" || p.Option != comboOption+"09" || p.Count != 2 || p.Note != nameNotRead || p.Untrusted != nil {
				t.Errorf("extras = %+v", extras)
			}
		})
	}
}

func TestOptionsThatCannotBeReadAreNotShownAsNone(t *testing.T) {
	t.Parallel()
	e, _, _ := dishWorld(t, func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/pages/orders") {
			_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"a1f0c2d3e4b5968778695a4b","items":[{"id":"a","name":"Bowl","count":1,"options":[{"id":"g"}]},` +
				`{"id":"b","name":"Milk","count":1,"options":[]}]}]}`))
			return true
		}
		return false
	})
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	o := out.(historyOut).Orders[0]
	if o.Items[0].OptionsProblem == "" || o.Items[1].OptionsProblem != "" || !strings.Contains(o.Problem, "options_problem") || !strings.Contains(said, "partial") {
		t.Errorf("order %+v said %q", o, said)
	}
}

func TestARefusedTokenWhileNamingOptionsStopsTheCallSoTheSessionCanRefresh(t *testing.T) {
	t.Parallel()
	e, srv, dishes := dishWorld(t, nil)
	srv.FailNext(purchasePage+dishes, http.StatusUnauthorized)
	if _, _, err := orderHistory(t.Context(), e.c, historyIn{}); !errors.Is(err, wolt.ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
}

func TestOneAnswerNamesTheOptionsOfOnlySoManyOrders(t *testing.T) {
	t.Parallel()
	e, srv, oldest := dishWorld(t, nil)
	for range maxNamed {
		srv.AddDishes(northsideID, []devwolt.Dish{{ItemID: comboID, Count: 1, Options: chose(comboOption+"02", drinkFanta, 1)}},
			devwolt.StatusDelivered, time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	}
	out, _, err := orderHistory(t.Context(), e.c, historyIn{Limit: maxOrders})
	if err != nil {
		t.Fatal(err)
	}
	os := out.(historyOut).Orders
	if last := os[maxNamed-1]; last.Problem != "" || last.Items[0].Options[0].Picks[0].Note != "" {
		t.Errorf("the last one named = %+v", last)
	}
	if past := os[maxNamed]; past.OrderID != oldest || !strings.Contains(past.Problem, "fewer orders") || past.Items[0].Options[0].Picks[0].Note != nameNotRead {
		t.Errorf("the one past the bound = %+v", past)
	}
}

// Not parallel: it changes namesTime.
func TestSlowOptionNamesDoNotHoldUpTheAnswer(t *testing.T) {
	old := namesTime
	namesTime = 200 * time.Millisecond
	t.Cleanup(func() { namesTime = old })
	e, _, _ := dishWorld(t, func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, purchasePage) {
			hanging(w, r)
			return true
		}
		return false
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, _, err := orderHistory(ctx, e.c, historyIn{})
	if err != nil || ctx.Err() != nil || out.(historyOut).Orders[0].Problem == "" {
		t.Fatalf("out %+v, %v, %v", out, err, ctx.Err())
	}
}

// swapped answers for a dishWorld as the dev Wolt would, with old replaced by now in what is under path.
func swapped(srv **devwolt.Server, path, old, now string) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, path) {
			return false
		}
		rec := httptest.NewRecorder()
		(*srv).ServeHTTP(rec, r)
		_, _ = w.Write(bytes.ReplaceAll(rec.Body.Bytes(), []byte(old), []byte(now)))
		return true
	}
}

func TestAnOptionPriceWithoutACurrencyTakesTheListsAndAMissingPriceIsSaid(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		old, now string
		priced   bool
	}{
		"no currency on the page": {`"currency":"EUR"`, `"currency":""`, true},
		"no price on an option":   {`"price":23000`, `"price":null`, false},
	} {
		var e basketEnv
		var srv *devwolt.Server
		e, srv, _ = dishWorld(t, swapped(&srv, purchasePage, tc.old, tc.now))
		out, _, err := orderHistory(t.Context(), e.c, historyIn{})
		if err != nil {
			t.Fatal(err)
		}
		o := out.(historyOut).Orders[0]
		cheese := o.Items[0].Options[2].Picks[0]
		if cheese.Untrusted == nil || cheese.Untrusted.Name != "Extra cheese" || (cheese.Price != nil) != tc.priced || strings.Contains(o.Problem, "price") == tc.priced {
			t.Errorf("%s: cheese %+v, problem %q", name, cheese, o.Problem)
		}
	}
}

// A session refreshes the token once and runs its work again; after that a refusal is the page's own.
func TestAPageThatStillRefusesARefreshedTokenCostsOnlyTheNames(t *testing.T) {
	t.Parallel()
	asked := 0
	e, srv, dishes := dishWorld(t, func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, purchasePage) {
			return false
		}
		asked++
		w.WriteHeader(http.StatusUnauthorized)
		return true
	})
	srv.AddDishes(northsideID, []devwolt.Dish{{ItemID: comboID, Count: 1, Options: chose(comboOption+"02", drinkFanta, 1)}},
		devwolt.StatusDelivered, time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	e.c.d.Accounts = &updAccounts{tok: e.tok, retry: true}
	out, _, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	os := out.(historyOut).Orders
	if len(os) != 3 || os[1].OrderID != dishes || !strings.Contains(os[0].Problem, "names") || !strings.Contains(os[1].Problem, "names") || os[2].Problem != "" {
		t.Errorf("orders = %+v", os)
	}
	if asked != 2 { // once before the refresh and once after it, not once more for every order
		t.Errorf("asked %d times", asked)
	}
}

func TestOptionsAreMatchedByDishWhateverElseTheOrdersPageHolds(t *testing.T) {
	t.Parallel()
	const id = "a1f0c2d3e4b5968778695a4b"
	line := func(item, name, option string) string {
		return `{"id":"` + item + `","options":[{"id":"g","name":"` + name + `","values":[{"id":"v","name":"` + option + `","count":1,"price":50}]}]}`
	}
	listed := func(item string) string {
		return `{"id":"` + item + `","name":"x","count":1,"options":[{"id":"g","values":[{"id":"v","count":1}]}]}`
	}
	e, _, _ := dishWorld(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pages/orders"):
			_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"` + id + `","total":"EUR9.00","items":[` + listed("soup") + `,` + listed("tea") + `]}]}`))
		case r.URL.Path == purchasePage+id:
			_, _ = w.Write([]byte(`{"order_id":"` + id + `","currency":"EUR","items":[{"id":"bag","options":[]},` + line("cake", "Cream", "Whipped") + `,` +
				line("tea", "Milk", "Oat milk") + `,` + line("soup", "Bread", "Rye") + `]}`))
		default:
			return false
		}
		return true
	})
	out, _, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	o := out.(historyOut).Orders[0]
	for i, want := range []string{"Bread: Rye", "Milk: Oat milk"} {
		if g := o.Items[i].Options[0]; o.Problem != "" || g.Untrusted == nil || g.Untrusted.Name+": "+g.Picks[0].Untrusted.Name != want {
			t.Errorf("%s: %+v, problem %q", want, g, o.Problem)
		}
	}
}

func TestASecondRunOfTheHistoryForgetsWhatTheFirstCouldNotRead(t *testing.T) {
	t.Parallel()
	e, srv, dishes := dishWorld(t, nil)
	srv.FailNext("/order-tracking-api/v1/order_history/", http.StatusBadGateway)
	srv.FailNext(purchasePage+dishes, http.StatusUnauthorized)
	e.c.d.Accounts = &updAccounts{tok: e.tok, retry: true}
	out, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil || out.(historyOut).Orders[0].Problem != "" || strings.Contains(said, "could not be read") {
		t.Errorf("out %+v said %q, %v", out, said, err)
	}
}

// A basket has one line for a dish and its options, so lines repeated one by one would leave the last one's quantity.
func TestLinesOfTheSameDishAndOptionsAreShownAsOne(t *testing.T) {
	t.Parallel()
	names := 0
	line := func(id, options, weight string) string {
		names++ // a store can rename a dish between two lines
		return `{"id":"` + id + `","name":"` + fmt.Sprint(id, names) + `","count":1,"options":` + options + `,"weighted_item_info":` + weight + `}`
	}
	const cola, fanta, half = `[{"id":"g","values":[{"id":"cola","count":1}]}]`, `[{"id":"g","values":[{"id":"fanta","count":1}]}]`, `{"count":1,"purchased_weight_in_grams":500}`
	e, _, _ := dishWorld(t, func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/pages/orders") {
			return false
		}
		_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"a1f0c2d3e4b5968778695a4b","items":[` + strings.Join([]string{
			line("combo", cola, "null"), line("combo", fanta, "null"), line("combo", cola, "null"),
			line("apples", "[]", half), line("apples", "[]", half), line("bowl", "{}", "null"), line("bowl", "{}", "null"),
		}, ",") + `]}]}`))
		return true
	})
	out, _, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range out.(historyOut).Orders[0].Items {
		got = append(got, fmt.Sprintf("%s %d %d", l.Untrusted.Name, l.Quantity, l.Grams))
	}
	// What was chosen on the two bowls is not known, so nor is whether they are the same.
	if want := []string{"combo1 2 0", "combo2 1 0", "apples4 0 1000", "bowl6 1 0", "bowl7 1 0"}; !slices.Equal(got, want) {
		t.Errorf("lines = %q", got)
	}
}

// Without its options an item that has some is refused at the first try, even when none were chosen.
func TestALineShowsThatNoOptionsWereChosenInTheWayTheBasketTakesIt(t *testing.T) {
	t.Parallel()
	v := historyView("en", wolt.Order{Items: []wolt.OrderItem{{ID: updMilk, Count: 2}, {ID: updApple, Grams: 700}, {ID: updRye, Count: 1, OptionsUnreadable: true}}})
	var lines []UpdateLine
	for i, want := range []string{`"options":[]`, `"options":[]`, `"options_problem":`} {
		b, _ := json.Marshal(v.Items[i])
		if !strings.Contains(string(b), want) || strings.Contains(string(b), `"options":`) != (i < 2) {
			t.Errorf("line %d = %s, want %s", i, b, want)
		}
		if i < 2 {
			var l UpdateLine
			if err := json.Unmarshal(b, &l); err != nil || l.Options == nil {
				t.Errorf("line %d is read as %+v, %v", i, l, err)
			}
			lines = append(lines, l)
		}
	}
	for _, r := range runUpdate(t, updEnv(t, &updAccounts{}), lines...).Results {
		if r.Result != "added" {
			t.Errorf("%s: %s", r.ItemID, r.Result)
		}
	}
}

// described is what the list of tools says of one.
func described(t *testing.T, name string) string {
	t.Helper()
	_, body := call(t, Handler(newDeps(t, &accountsFake{})), proof(t, "ann@example.test", access.MCP), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var a struct {
		Result struct {
			Tools []struct{ Name, Description string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	for _, tool := range a.Result.Tools {
		if tool.Name == name {
			return tool.Description
		}
	}
	t.Fatalf("%s is not listed", name)
	return ""
}

// A past order can hold paid extras, which nobody asked for again by asking for the dish.
func TestEveryTextRepeatsPastOptionsOnlyForAPersonWhoAsksForTheSame(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"instructions": instructions, "update_basket": described(t, "update_basket"), "order_history": described(t, "order_history"),
	} {
		if !strings.Contains(text, "nly when") || !strings.Contains(text, "the same as in a past order") || !strings.Contains(text, "say which you sent") {
			t.Errorf("%s does not say when past options may be sent, or to say which: %s", name, text)
		}
	}
	if words := resultWords[shop.NeedsOptions]; !strings.Contains(words, "the same as in a past order") {
		t.Errorf("a refusal says %q", words)
	}
}

func TestOrderHistorySaysThatItsOptionPricesAreOfThatOrder(t *testing.T) {
	t.Parallel()
	e, _, _ := dishWorld(t, nil)
	_, said, err := orderHistory(t.Context(), e.c, historyIn{})
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"description": described(t, "order_history"), "answer": said} {
		if !strings.Contains(text, "added in that order") || !strings.Contains(text, "tell the person if it rose") || strings.Contains(text, "free picks") {
			t.Errorf("%s: %s", name, text)
		}
	}
}

// Sent as none, options that could not be read would order the dish without them.
func TestAPastDishWithUnreadableOptionsLeadsToAskingThePerson(t *testing.T) {
	t.Parallel()
	if !strings.Contains(lineUnreadable, "To order it again, ask the person which they want.") {
		t.Errorf("the line says %q", lineUnreadable)
	}
	if words := resultWords[shop.NeedsOptions]; !strings.Contains(words, "ask the person unless") ||
		!strings.Contains(words, "the same as in a past order whose options order_history shows") {
		t.Errorf("a refusal says %q", words)
	}
}
