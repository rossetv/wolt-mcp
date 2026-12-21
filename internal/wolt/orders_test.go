package wolt

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	activeID = "a1f0c2d3e4b5968778695a4b"
	doneID   = "b2e1d3c4f5a6978869584a3b"
	northID  = "8103c4446a50ecfeeda48265"
)

// ordersServer answers the list and the details from the fixtures and counts the detail calls.
func ordersServer(t *testing.T, details *int) http.HandlerFunc {
	t.Helper()
	list, err := os.ReadFile("testdata/orders.json")
	if err != nil {
		t.Fatal(err)
	}
	det, err := os.ReadFile("testdata/order_details.json")
	if err != nil {
		t.Fatal(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/order-xp/web/v1/pages/orders":
			_, _ = w.Write(list)
		case "/v2/order_details/by_ids":
			*details++
			if r.URL.Query().Get("purchases") != activeID {
				_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + r.URL.Query().Get("purchases") + `","payment_time":{"$date":1804000000000}}]}`))
				return
			}
			_, _ = w.Write(det)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}
}

func TestOrderHistoryReadsOrdersAndHonoursLimit(t *testing.T) {
	var n int
	c := testClient(t, ordersServer(t, &n))
	hist, err := c.OrderHistory(context.Background(), "tok", 10)
	if err != nil || len(hist) != 2 {
		t.Fatalf("err=%v orders=%d", err, len(hist))
	}
	a := hist[0]
	if a.ID != activeID || a.StoreSlug != "northside-market" || a.Status != "In progress" || a.StatusCode != "IN_PROGRESS" ||
		!a.Active || a.TotalMinor != 2430 || a.Currency != "EUR" || len(a.Items) != 2 || a.Items[0].Count != 2 {
		t.Fatalf("active order = %+v", a)
	}
	if hist[1].Active || hist[1].Status != "Delivered" {
		t.Fatalf("delivered order = %+v", hist[1])
	}
	one, _ := c.OrderHistory(context.Background(), "tok", 1)
	if len(one) != 1 || one[0].ID != activeID {
		t.Fatalf("limit 1 gave %+v", one)
	}
}

func TestTrackOrderGivesStatusEstimateAndCodeButNothingPersonal(t *testing.T) {
	var n int
	c := testClient(t, ordersServer(t, &n))
	tr, err := c.TrackOrder(context.Background(), "tok", activeID)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Status != "Being prepared" || tr.StatusCode != "acknowledged" || tr.Estimate != "30-40" || tr.DeliveryCode != "482" ||
		tr.StoreName != "Northside Market" || tr.TotalMinor != 2430 || tr.Currency != "EUR" ||
		!tr.PlacedAt.Equal(time.UnixMilli(1805000700000)) {
		t.Fatalf("tracking = %+v", tr)
	}
	// Nothing of the address, card or phone number in the fixture reaches the result.
	if s := strings.ToLower(strings.Join([]string{tr.Status, tr.StoreName, tr.Estimate, tr.DeliveryCode}, " ")); strings.Contains(s, "esimerkki") || strings.Contains(s, "+358") {
		t.Fatalf("personal data leaked: %q", s)
	}
}

func TestTrackOrderUsesHistoryWordsForAnUnknownCode(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/orders") {
			_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"` + activeID + `","status":{"value":"Almost there"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + activeID + `","status":"mystery_code"}]}`))
	})
	tr, err := c.TrackOrder(context.Background(), "tok", activeID)
	if err != nil || tr.Status != "Almost there" {
		t.Fatalf("tr=%+v err=%v", tr, err)
	}
}

func TestTrackOrderKeepsStatusCodeWordsWhenNotInHistory(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/orders") {
			_, _ = w.Write([]byte(`{"orders":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + activeID + `","status":"mystery_code"}]}`))
	})
	tr, err := c.TrackOrder(context.Background(), "tok", activeID)
	if err != nil || tr.Status != "Mystery code" {
		t.Fatalf("tr=%+v err=%v", tr, err)
	}
}

func TestTrackOrderRefusesABadIDBeforeAnyCall(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("a request was made") })
	if _, err := c.TrackOrder(context.Background(), "tok", "../../x"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("err = %v", err)
	}
}

func TestFindOrderMatchesStoreWindowAndTotal(t *testing.T) {
	paid := time.UnixMilli(1805000700000)
	cases := []struct {
		name  string
		q     OrderQuery
		found bool
	}{
		{"in the window", OrderQuery{StoreID: northID, Since: paid.Add(-time.Minute), Until: paid.Add(time.Minute)}, true},
		{"with the total", OrderQuery{StoreID: northID, TotalMinor: 2430, Since: paid.Add(-time.Minute), Until: paid.Add(time.Minute)}, true},
		{"a total that differs from the history's", OrderQuery{StoreID: northID, TotalMinor: 999, Since: paid.Add(-time.Minute), Until: paid.Add(time.Minute)}, true},
		{"before the window", OrderQuery{StoreID: northID, Since: paid.Add(time.Hour), Until: paid.Add(2 * time.Hour)}, false},
		{"another store", OrderQuery{StoreID: "415423f56be2c870389b5259", Since: paid.Add(-time.Hour), Until: paid.Add(time.Hour)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var n int
			c := testClient(t, ordersServer(t, &n))
			o, err := c.FindOrder(context.Background(), "tok", tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if (o != nil) != tc.found {
				t.Fatalf("found = %v, want %v", o != nil, tc.found)
			}
			if o != nil && (o.ID != activeID || !o.PlacedAt.Equal(paid)) {
				t.Fatalf("order = %+v", o)
			}
		})
	}
}

func TestFindOrderPicksTheClosestTotalAmongOrdersInTheWindow(t *testing.T) {
	const nearID, farID = "c3d2e4f5a6b7889970685a4b", "d4e3f5a6b7c8990a81796b5c"
	order := func(id string, minor int) string {
		return `{"purchase_id":"` + id + `","timestamp":"14/03/2027, 19:05","total":"EUR1.00",` +
			`"telemetry":{"end_amount":` + strconv.Itoa(minor) + `},` +
			`"venue":{"id":"` + northID + `","slug":"northside-market","name":"Northside Market"}}`
	}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/order-xp/web/v1/pages/orders":
			_, _ = w.Write([]byte(`{"orders":[` + order(farID, 5000) + `,` + order(nearID, 2440) + `]}`))
		default:
			_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + r.URL.Query().Get("purchases") + `","payment_time":{"$date":1805000700000}}]}`))
		}
	})
	paid := time.UnixMilli(1805000700000)
	q := OrderQuery{StoreID: northID, TotalMinor: 2430, Since: paid.Add(-time.Minute), Until: paid.Add(time.Minute)}
	o, err := c.FindOrder(context.Background(), "tok", q)
	if err != nil || o == nil || o.ID != nearID {
		t.Fatalf("order = %+v, err = %v", o, err)
	}
}

func TestOrderLinkOnlyForWellFormedParts(t *testing.T) {
	if got := OrderLink("en", activeID); got != "https://wolt.com/en/me/order-tracking-v2/"+activeID {
		t.Fatalf("link = %q", got)
	}
	if OrderLink("en", "x/../y") != "" || OrderLink("e/vil", activeID) != "" {
		t.Fatal("a malformed part made a link")
	}
}

func TestTrackOrderUsesTheAppsWordsForEachStageOfADelivery(t *testing.T) {
	for code, want := range map[string]string{"production": "Being prepared", "ready": "Being delivered", "delivered": "Order delivered"} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + activeID + `","status":"` + code + `","delivery_handshake_code":"123"}]}`))
		})
		tr, err := c.TrackOrder(context.Background(), "tok", activeID)
		if err != nil || tr.Status != want || tr.StatusCode != code {
			t.Fatalf("%s: tr=%+v err=%v", code, tr, err)
		}
	}
}

func TestFindOrderByIDFindsTheNamedOrderWhateverItsTotalOrTime(t *testing.T) {
	const nearID, farID = "c3d2e4f5a6b7889970685a4b", "d4e3f5a6b7c8990a81796b5c"
	order := func(id string, minor int) string {
		return `{"purchase_id":"` + id + `","timestamp":"14/03/2027, 19:05","total":"EUR1.00",` +
			`"telemetry":{"end_amount":` + strconv.Itoa(minor) + `},` +
			`"venue":{"id":"` + northID + `","slug":"northside-market","name":"Northside Market"}}`
	}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/order-xp/web/v1/pages/orders" {
			_, _ = w.Write([]byte(`{"orders":[` + order(nearID, 2440) + `,` + order(farID, 5000) + `]}`))
			return
		}
		_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + r.URL.Query().Get("purchases") + `","payment_time":{"$date":1805000700000}}]}`))
	})
	paid := time.UnixMilli(1805000700000)
	q := OrderQuery{StoreID: northID, TotalMinor: 2430, Since: paid.Add(-time.Minute), Until: paid.Add(time.Minute), OrderID: farID}
	o, err := c.FindOrder(context.Background(), "tok", q)
	if err != nil || o == nil || o.ID != farID {
		t.Fatalf("order = %+v, err = %v", o, err)
	}
	q.OrderID = "e5f4a6b7c8d9a0b192807c6d"
	o, err = c.FindOrder(context.Background(), "tok", q)
	if err != nil || o != nil {
		t.Fatalf("absent id: order = %+v, err = %v", o, err)
	}
}
