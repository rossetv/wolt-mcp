package mcp

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rossetv/wolt-mcp/internal/devwolt"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// historyEnv is a signed-in call against the dev Wolt, with an order on its way and a delivered one.
func historyEnv(t *testing.T) (e basketEnv, onItsWay, delivered string) {
	return historyWorld(t, true)
}

func historyWorld(t *testing.T, active bool) (e basketEnv, onItsWay, delivered string) {
	t.Helper()
	srv := devwolt.New(devwolt.Options{})
	ts := httptest.NewServer(srv)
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
		os[0].DeliveryCode == nil || os[0].DeliveryCode.Text != "482" || os[0].Link == "" {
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
	if d.Placed == nil || d.Placed.Text != "1 Dec 2026, 12:00" {
		t.Fatalf("placed = %+v", d.Placed)
	}
	if !strings.Contains(said, "grams") {
		t.Fatalf("said %q", said)
	}
}

func TestPlacedTextKeepsAnUnreadableDateAsItIs(t *testing.T) {
	t.Parallel()
	if got := placedText("14/03/2027, 19:05"); got != "14 Mar 2027, 19:05" {
		t.Fatalf("got %q", got)
	}
	if got := placedText("Today"); got != "Today" {
		t.Fatalf("got %q", got)
	}
}

func TestWeighedLineInHistoryCarriesGramsNotQuantity(t *testing.T) {
	t.Parallel()
	v, err := historyView("en", wolt.Order{ID: "x", Items: []wolt.OrderItem{{ID: "a", Name: "Apples", Count: 1, Grams: 500}, {ID: "b", Name: "Milk", Count: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v.Items)
	if !strings.Contains(string(b), `"grams":500`) || strings.Contains(string(b), `"quantity":1`) || !strings.Contains(string(b), `"quantity":2`) {
		t.Fatalf("items = %s", b)
	}
}
