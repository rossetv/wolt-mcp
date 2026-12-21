package wolt

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const (
	defaultHistory = 10
	maxHistory     = 50
	maxLookups     = 5 // orders of one store whose time is read when looking one up
)

// Order is one past or current order. It never holds the delivery address, payment details,
// phone numbers or anything about the courier.
type Order struct {
	ID         string
	StoreID    string
	StoreSlug  string
	StoreName  string
	Placed     string // when it was placed, as Wolt writes it in the list (local time, no zone)
	PlacedAt   time.Time
	Status     string // Wolt's words, such as "In progress"
	StatusCode string // Wolt's code for it, such as "IN_PROGRESS"
	Active     bool   // still on its way: Wolt offers tracking for it
	Items      []OrderItem
	Total      string // as Wolt formats it
	TotalMinor int64
	Currency   string // empty when Wolt's total does not start with the code
}

// OrderItem is one line of an order. Amount is the whole line's price in minor units.
type OrderItem struct {
	ID     string
	Name   string
	Count  int
	Amount int64
}

// Tracking is the live state of one order.
type Tracking struct {
	OrderID      string
	StoreID      string
	StoreName    string
	Status       string // Wolt's words when the order is in the list, else made from the code
	StatusCode   string // such as "received", "acknowledged", "delivered"
	Estimate     string // expected minutes until arrival, such as "30-40"; empty when Wolt gives none
	DeliveryCode string // what the courier asks for; empty when Wolt gives none
	PlacedAt     time.Time
	TotalMinor   int64
	Currency     string
	Items        []OrderItem
}

// OrderQuery says which order to look for.
type OrderQuery struct {
	StoreID    string
	Since      time.Time
	Until      time.Time
	TotalMinor int64  // a tiebreak among orders in the window; 0 prefers the newest
	OrderID    string // when set, the order with this id wherever it is in the history; the window and total are ignored
}

type wireOrder struct {
	ID     string `json:"purchase_id"`
	Time   string `json:"timestamp"`
	Total  string `json:"total"`
	Status struct {
		Value string `json:"value"`
	} `json:"status"`
	Telemetry struct {
		EndAmount int64  `json:"end_amount"`
		Type      string `json:"order_status_type"`
	} `json:"telemetry"`
	CTA *struct {
		Enabled bool   `json:"enabled"`
		Link    string `json:"link"`
	} `json:"call_to_action"`
	Items []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Count  int    `json:"count"`
		Amount int64  `json:"end_amount"`
	} `json:"items"`
	Venue struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"venue"`
}

// OrderHistory lists the person's latest orders, newest first, at most limit of them.
func (c *Client) OrderHistory(ctx context.Context, tok string, limit int) ([]Order, error) {
	if limit < 1 {
		limit = defaultHistory
	}
	limit = min(limit, maxHistory)
	var out struct {
		Orders []wireOrder `json:"orders"`
	}
	err := c.Do(ctx, Request{Method: http.MethodGet, Host: HostConsumer, Path: "/order-xp/web/v1/pages/orders", Token: tok}, &out)
	if err != nil {
		return nil, err
	}
	res := make([]Order, 0, min(limit, len(out.Orders)))
	for _, w := range out.Orders[:min(limit, len(out.Orders))] {
		o := Order{ID: w.ID, StoreID: w.Venue.ID, StoreSlug: w.Venue.Slug, StoreName: w.Venue.Name,
			Placed: w.Time, Status: w.Status.Value, StatusCode: w.Telemetry.Type,
			Active: w.CTA != nil && w.CTA.Enabled && w.CTA.Link == "ORDER_TRACKING",
			Total:  w.Total, TotalMinor: w.Telemetry.EndAmount, Currency: currencyOf(w.Total)}
		for _, i := range w.Items {
			o.Items = append(o.Items, OrderItem{ID: i.ID, Name: i.Name, Count: i.Count, Amount: i.Amount})
		}
		res = append(res, o)
	}
	return res, nil
}

// currencyOf reads the currency code a formatted total starts with, such as "EUR" in "EUR12.50".
func currencyOf(total string) string {
	if len(total) < 3 {
		return ""
	}
	for _, r := range total[:3] {
		if r > unicode.MaxASCII || !unicode.IsUpper(r) {
			return ""
		}
	}
	return total[:3]
}

type wireDetails struct {
	ID       string `json:"order_id"`
	Status   string `json:"status"`
	Currency string `json:"currency"`
	VenueID  string `json:"venue_id"`
	Venue    string `json:"venue_name"`
	Amount   int64  `json:"payment_amount"`
	Estimate string `json:"client_pre_estimate"`
	Code     string `json:"delivery_handshake_code"`
	Paid     struct {
		Date int64 `json:"$date"`
	} `json:"payment_time"`
	Items []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Count  int    `json:"count"`
		Amount int64  `json:"end_amount"`
	} `json:"items"`
}

func (c *Client) details(ctx context.Context, tok, id string) (*Tracking, error) {
	var out struct {
		Details []wireDetails `json:"order_details"`
	}
	err := c.Do(ctx, Request{Method: http.MethodGet, Host: HostRestaurant, Path: "/v2/order_details/by_ids",
		Query: url.Values{"purchases": {id}}, Token: tok}, &out)
	if err != nil {
		return nil, err
	}
	for _, d := range out.Details {
		if d.ID != id {
			continue
		}
		t := &Tracking{OrderID: d.ID, StoreID: d.VenueID, StoreName: d.Venue, StatusCode: d.Status,
			Status: humanise(d.Status), Estimate: d.Estimate, DeliveryCode: d.Code,
			TotalMinor: d.Amount, Currency: d.Currency}
		if d.Paid.Date > 0 {
			t.PlacedAt = time.UnixMilli(d.Paid.Date).UTC()
		}
		for _, i := range d.Items {
			t.Items = append(t.Items, OrderItem{ID: i.ID, Name: i.Name, Count: i.Count, Amount: i.Amount})
		}
		return t, nil
	}
	return nil, &StatusError{Status: http.StatusNotFound}
}

// humanise turns a status code such as "on_the_way" into words.
func humanise(code string) string {
	s := strings.ReplaceAll(code, "_", " ")
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// statusWords are the app's words for the codes of an order's details, as its tracking page shows
// them. Wolt's answers carry no such text, only the code, and the order list only says "In progress"
// while an order is on its way, so a known code wins over it.
var statusWords = map[string]string{
	"received":     "Order received",
	"acknowledged": "Being prepared",
	"production":   "Being prepared",
	"delivering":   "On the way",
	"picked_up":    "On the way",
	"on_the_way":   "On the way",
	"ready":        "Being delivered",
	"delivered":    "Order delivered",
	"rejected":     "Rejected by the store",
	"cancelled":    "Cancelled",
}

// TrackOrder reads the live state of one order. The status is in the app's words for a code Wolt is
// known to use, else in Wolt's words from the person's latest orders, else made from the code.
func (c *Client) TrackOrder(ctx context.Context, tok, id string) (*Tracking, error) {
	if err := CheckID(id); err != nil {
		return nil, err
	}
	t, err := c.details(ctx, tok, id)
	if err != nil {
		return nil, err
	}
	if w, ok := statusWords[t.StatusCode]; ok {
		t.Status = w
		return t, nil
	}
	if hist, err := c.OrderHistory(ctx, tok, maxHistory); err == nil {
		for _, o := range hist {
			if o.ID == id && o.Status != "" {
				t.Status = o.Status
			}
		}
	}
	return t, nil
}

// FindOrder looks in the latest orders for one at the store, placed within the window. The total
// is only a tiebreak: the history's total can differ from the checkout's (a bag fee, weighed items,
// rounding), so of several orders in the window the one whose total is closest wins, and with no
// total the newest does. With an order id it returns that order alone. It returns nil when there is none: Wolt may not show an order for a moment.
func (c *Client) FindOrder(ctx context.Context, tok string, q OrderQuery) (*Order, error) {
	if err := CheckID(q.StoreID); err != nil {
		return nil, err
	}
	hist, err := c.OrderHistory(ctx, tok, maxHistory)
	if err != nil {
		return nil, err
	}
	if q.OrderID != "" {
		for _, o := range hist {
			if o.ID != q.OrderID || o.StoreID != q.StoreID {
				continue
			}
			d, err := c.details(ctx, tok, o.ID)
			if err != nil {
				return nil, err
			}
			o.PlacedAt = d.PlacedAt
			return &o, nil
		}
		return nil, nil
	}
	var best *Order
	looked := 0
	for _, o := range hist {
		if o.StoreID != q.StoreID {
			continue
		}
		if looked == maxLookups {
			break
		}
		looked++
		// The list gives only a local time without a zone, so the exact time comes from the details.
		d, err := c.details(ctx, tok, o.ID)
		if err != nil {
			return nil, err
		}
		if d.PlacedAt.Before(q.Since) || d.PlacedAt.After(q.Until) {
			continue
		}
		o.PlacedAt = d.PlacedAt
		if best == nil || (q.TotalMinor != 0 && absDiff(o.TotalMinor, q.TotalMinor) < absDiff(best.TotalMinor, q.TotalMinor)) {
			best = &o
		}
	}
	return best, nil
}

func absDiff(a, b int64) int64 {
	if a < b {
		return b - a
	}
	return a - b
}

// OrderLink is the page that follows an order in Wolt, or "" when lang or id is not shaped like Wolt's.
func OrderLink(lang, id string) string {
	if !langRE.MatchString(lang) || CheckID(id) != nil {
		return ""
	}
	return "https://wolt.com/" + lang + "/me/order-tracking-v2/" + id
}
