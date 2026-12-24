package wolt

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	activeID    = "a1f0c2d3e4b5968778695a4b"
	doneID      = "b2e1d3c4f5a6978869584a3b"
	bowlOrderID = "c3d2e1f4a5b6978879685a4c"
	northID     = "8103c4446a50ecfeeda48265"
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
	if err != nil || len(hist) != 3 {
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

func TestHistoryPageSaysWhenThereMayBeOlderOrders(t *testing.T) {
	for name, tc := range map[string]struct {
		next  string
		limit int
		more  bool
	}{
		"Wolt names no next page": {"null", 10, false},
		"Wolt names a next page":  {`"abc"`, 10, true},
		"the page is full":        {"null", 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"` + activeID + `"}],"next_page_token":` + tc.next + `}`))
			})
			_, more, err := c.HistoryPage(context.Background(), "tok", tc.limit)
			if err != nil || more != tc.more {
				t.Fatalf("more = %v, %v", more, err)
			}
		})
	}
}

// Read as an empty history, an answer without its list would prove that nothing was ordered.
func TestAHistoryAnswerWithoutItsListDoesNotReachBack(t *testing.T) {
	for answer, more := range map[string]bool{`{}`: true, `{"orders":null}`: true, `null`: true, `{"orders":[]}`: false} {
		c := testClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) })
		if _, got, err := c.HistoryPage(context.Background(), "tok", 50); err != nil || got != more {
			t.Errorf("%s: more = %v, %v, want %v", answer, got, err, more)
		}
	}
}

func TestDetailsThatDoNotSayWhichOrdersTheyHoldAreNotAnUnknownOrder(t *testing.T) {
	for _, answer := range []string{`{}`, `{"order_details":null}`, `{"order_details":[{"status":"received"}]}`} {
		c := testClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) })
		_, err := c.OrderByID(context.Background(), "tok", activeID)
		var shape *shapeError
		if !errors.As(err, &shape) {
			t.Errorf("%s: err = %v", answer, err)
		}
	}
}

func TestTrackOrderGivesStatusEstimateAndCodeButNothingPersonal(t *testing.T) {
	var n int
	c := testClient(t, ordersServer(t, &n))
	tr, err := c.TrackOrder(context.Background(), "tok", activeID, nil)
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
	tr, err := c.TrackOrder(context.Background(), "tok", activeID, nil)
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
	tr, err := c.TrackOrder(context.Background(), "tok", activeID, nil)
	if err != nil || tr.Status != "Mystery code" {
		t.Fatalf("tr=%+v err=%v", tr, err)
	}
}

func TestTrackOrderRefusesABadIDBeforeAnyCall(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("a request was made") })
	if _, err := c.TrackOrder(context.Background(), "tok", "../../x", nil); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("err = %v", err)
	}
}

func TestOrderLinkOnlyForWellFormedParts(t *testing.T) {
	if got := OrderLink("en", activeID); got != "https://wolt.com/en/me/order-tracking/"+activeID {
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
		tr, err := c.TrackOrder(context.Background(), "tok", activeID, nil)
		if err != nil || tr.Status != want || tr.StatusCode != code {
			t.Fatalf("%s: tr=%+v err=%v", code, tr, err)
		}
	}
}

func TestOrderByIDReadsTheDetailsAloneAndNamesAnUnknownIDNotFound(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/order_details/by_ids" {
			t.Errorf("unexpected %s", r.URL.Path)
		}
		if r.URL.Query().Get("purchases") != activeID {
			_, _ = w.Write([]byte(`{"order_details":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + activeID + `","venue_id":"` + northID + `","status":"cancelled"}]}`))
	})
	o, err := c.OrderByID(context.Background(), "tok", activeID)
	if err != nil || o.OrderID != activeID || o.StoreID != northID || o.StatusCode != "cancelled" {
		t.Fatalf("order = %+v, err = %v", o, err)
	}
	var se *StatusError
	if _, err := c.OrderByID(context.Background(), "tok", doneID); !errors.As(err, &se) || se.Status != http.StatusNotFound {
		t.Fatalf("unknown id: err = %v", err)
	}
	if _, err := c.OrderByID(context.Background(), "tok", "../x"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("bad id: err = %v", err)
	}
}

func TestOrderHistoryKeepsTheGramsOfAWeighedLine(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"` + activeID + `","items":[
			{"id":"a","name":"Apples","count":1,"end_amount":165,"weighted_item_info":{"count":1,"purchased_weight_in_grams":500}},
			{"id":"b","name":"Milk","count":2,"end_amount":298,"weighted_item_info":null}]}]}`))
	})
	hist, err := c.OrderHistory(context.Background(), "tok", 5)
	if err != nil || len(hist) != 1 || len(hist[0].Items) != 2 {
		t.Fatalf("err=%v hist=%+v", err, hist)
	}
	if got := hist[0].Items; got[0].Grams != 500 || got[0].Count != 1 || got[1].Grams != 0 || got[1].Count != 2 {
		t.Fatalf("items = %+v", got)
	}
}

func TestOrderHistoryGivesTheOptionsChosenOnADish(t *testing.T) {
	var n int
	hist, err := testClient(t, ordersServer(t, &n)).OrderHistory(context.Background(), "tok", 10)
	if err != nil {
		t.Fatal(err)
	}
	if milk := hist[0].Items[0]; len(milk.Options) != 0 || milk.OptionsUnreadable {
		t.Errorf("milk = %+v", milk)
	}
	want := `[{"id":"5a0e17c3d94b4f2a8c61e0b7","values":[{"id":"7c544d067e580a156b71fdfa","count":1}]},` +
		`{"id":"e3b86d0f12a947c5b9d4a623","values":[{"id":"88c0a6ea5faa3d99797dc521","count":2}]}]`
	if bowl := hist[2].Items[0]; bowl.Options.Key() != want || bowl.OptionsUnreadable {
		t.Errorf("bowl = %+v", bowl)
	}
}

func TestOptionsOfAnOrderedLineThatCannotBeReadAreNotNone(t *testing.T) {
	for options, want := range map[string]struct {
		unreadable bool
		groups     int
	}{
		``:                        {true, 0},
		`,"options":null`:         {true, 0},
		`,"options":{}`:           {true, 0},
		`,"options":[{"id":"g"}]`: {true, 0},
		`,"options":[{"id":"g","values":[{"id":"v"}]}]`: {true, 0},
		`,"options":[]`: {false, 0},
		`,"options":[{"id":"g","new":1,"values":[{"id":"v","count":1,"new":"field"}]}]`: {false, 1},
	} {
		c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"` + activeID + `","items":[{"id":"a","name":"Bowl","count":1` + options + `}]}]}`))
		})
		hist, err := c.OrderHistory(context.Background(), "tok", 5)
		if err != nil || len(hist) != 1 || len(hist[0].Items) != 1 {
			t.Fatalf("%s: %+v, %v", options, hist, err)
		}
		if l := hist[0].Items[0]; l.OptionsUnreadable != want.unreadable || len(l.Options) != want.groups {
			t.Errorf("%s: %+v", options, l)
		}
	}
}

func TestOrderedDishesNamesAndPricesWhatWasChosen(t *testing.T) {
	answer, err := os.ReadFile("testdata/order_purchase.json")
	if err != nil {
		t.Fatal(err)
	}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/order-tracking-api/v1/order_history/purchase/"+bowlOrderID+"?tips_use_percentage=true" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("asked %s", r.URL)
		}
		_, _ = w.Write(answer)
	})
	dishes, err := c.OrderedDishes(context.Background(), "tok", Order{ID: bowlOrderID})
	if err != nil || len(dishes) != 1 || dishes[0].ItemID != "8d1a791cf21e2e59e70053d3" || len(dishes[0].Groups) != 2 {
		t.Fatalf("dishes = %+v, %v", dishes, err)
	}
	toppings := dishes[0].Groups[1]
	if toppings.Name != "Toppings" || len(toppings.Options) != 1 || toppings.Options[0].Name != "Feta" ||
		toppings.Options[0].Price != (Money{80, "EUR"}) || dishes[0].Chosen[1].Picks[0].Count != 2 {
		t.Errorf("dish = %+v", dishes[0])
	}
}

func TestOrderedDishesLeavesOutALineItCannotNameWhole(t *testing.T) {
	const good = `{"id":"g","name":"Side","values":[{"id":"v","name":"Fries","count":1}]}`
	for options, want := range map[string]int{
		good: 1,
		`{"id":"g","name":"Side","values":[{"id":"v","count":1}]}`:      0,
		`{"id":"g","values":[{"id":"v","name":"Fries","count":1}]}`:     0,
		`{"id":"g","name":"Side","values":[{"id":"v","name":"Fries"}]}`: 0,
		good + "," + good: 0,
		`{"id":"g","name":"Side","values":[{"id":"v","name":"Fries","count":1},{"id":"v","name":"Fries","count":1}]}`: 0,
	} {
		c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"order_id":"` + bowlOrderID + `","currency":"EUR","items":[{"id":"a","options":[` + options + `]}]}`))
		})
		dishes, err := c.OrderedDishes(context.Background(), "tok", Order{ID: bowlOrderID})
		if err != nil || len(dishes) != want {
			t.Errorf("%s: %+v, %v", options, dishes, err)
		}
		if len(dishes) == 1 && dishes[0].Groups[0].Options[0].Price != (Money{}) {
			t.Errorf("a price was made up: %+v", dishes[0])
		}
	}
}

func TestOrderedDishesOfAnotherOrderOrABadIDAreRefused(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, doneID) {
			t.Errorf("a request left for %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"order_id":"` + bowlOrderID + `","items":[]}`))
	})
	var shape *shapeError
	if _, err := c.OrderedDishes(context.Background(), "tok", Order{ID: doneID}); !errors.As(err, &shape) {
		t.Errorf("another order: err = %v", err)
	}
	if _, err := c.OrderedDishes(context.Background(), "tok", Order{ID: "../x"}); !errors.Is(err, ErrInvalidID) {
		t.Errorf("bad id: err = %v", err)
	}
}

func TestTrackOrderReadsNoOrderListWhenTheCallerGaveOne(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/orders") {
			t.Error("the order list was read again")
			return
		}
		_, _ = w.Write([]byte(`{"order_details":[{"order_id":"` + activeID + `","status":"mystery_code"}]}`))
	})
	known := []Order{{ID: activeID, Status: "Almost there"}}
	tr, err := c.TrackOrder(context.Background(), "tok", activeID, known)
	if err != nil || tr.Status != "Almost there" {
		t.Fatalf("tr=%+v err=%v", tr, err)
	}
}

func TestOnlyCalledRoutesAreAllowed(t *testing.T) {
	tr, err := newAllowTransport(http.DefaultTransport, defaultBases, false)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := http.NewRequest(http.MethodGet, "https://restaurant-api.wolt.com/v1/user/me", nil)
	if tr.allowed(r) {
		t.Fatal("a route no code calls is allowed")
	}
}

func TestOrdersPageAsksForTheOlderPageByTheNameWoltGave(t *testing.T) {
	var asked []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RawQuery)
		if r.URL.Query().Get("page_token") == "" {
			_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"` + activeID + `"}],"next_page_token":"p 2/=&x"}`))
			return
		}
		_, _ = w.Write([]byte(`{"orders":[{"purchase_id":"` + doneID + `"}],"next_page_token":null}`))
	})
	first, err := c.OrdersPage(context.Background(), "tok", "")
	if err != nil || !first.Listed || !first.Older || first.Next != "p 2/=&x" || first.Orders[0].ID != activeID {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := c.OrdersPage(context.Background(), "tok", first.Next)
	if err != nil || second.Older || second.Next != "" || second.Orders[0].ID != doneID {
		t.Fatalf("second = %+v, %v", second, err)
	}
	if len(asked) != 2 || asked[0] != "" || asked[1] != "page_token=p+2%2F%3D%26x" {
		t.Fatalf("asked %q", asked)
	}
}

func TestOrdersPageFollowsOnlyAPageNameItCanPassOn(t *testing.T) {
	for next, followed := range map[string]bool{`"abc"`: true, `7`: false, `{"page":2}`: false, `"a\u0000b"`: false,
		`"` + strings.Repeat("a", maxPageToken+1) + `"`: false} {
		c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"orders":[],"next_page_token":` + next + `}`))
		})
		p, err := c.OrdersPage(context.Background(), "tok", "")
		if err != nil || !p.Older || (p.Next != "") != followed {
			t.Errorf("%.20s: page = %+v, %v", next, p, err)
		}
	}
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("a request left") })
	for _, page := range []string{"a\nb", strings.Repeat("a", maxPageToken+1), "\xff"} {
		if _, err := c.OrdersPage(context.Background(), "tok", page); !errors.Is(err, ErrPageToken) {
			t.Errorf("%.10q: err = %v", page, err)
		}
	}
}
