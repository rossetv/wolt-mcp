package devwolt

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

type order struct {
	id, status string
	venue      *store
	lines      []line
	placed     time.Time
}

// Order statuses the server plays, as Wolt's order details give them.
const (
	StatusReceived     = "received"
	StatusAcknowledged = "acknowledged"
	StatusDelivered    = "delivered"
	StatusUnpaid       = "deferred_payment_failed" // only orderHistory lists it, as at Wolt
)

// words is what the order list says for a status.
func words(status string) (text, kind string) {
	switch status {
	case StatusDelivered:
		return "Delivered", "DELIVERED"
	}
	return "In progress", "IN_PROGRESS"
}

// AddOrder puts an order of the store's items (item id to count) into the person's history and
// returns its id. For an item sold by weight the number is grams, and the line carries them. A
// status of "" means received.
func (s *Server) AddOrder(storeID string, counts map[string]int, status string, placed time.Time) string {
	st := storeByID(storeID)
	if st == nil {
		return ""
	}
	var lines []line
	for _, it := range st.items {
		n := counts[it.id]
		if n <= 0 {
			continue
		}
		l := line{ID: it.id, Name: it.name, Count: n}
		p := it.price * int64(n)
		if it.perKg > 0 {
			p = (it.perKg*int64(n) + 500) / 1000
			l.Count = 1
			l.Weighted = json.RawMessage(fmt.Sprintf(`{"count":%d,"purchased_weight_in_grams":%d}`, it.pieces(n), n))
		}
		l.Price = &p
		lines = append(lines, l)
	}
	return s.addOrder(st, lines, status, placed)
}

// Dish is one line of an order that AddDishes puts in. Options are the ones chosen on each one of it, as the order
// list gives them: [{"id":"…","values":[{"id":"…","count":1}]}].
type Dish struct {
	ItemID  string
	Count   int
	Options string
}

// AddDishes is AddOrder for dishes with options, at the menu's prices. The same item can be there twice.
func (s *Server) AddDishes(storeID string, dishes []Dish, status string, placed time.Time) string {
	st := storeByID(storeID)
	if st == nil {
		return ""
	}
	var lines []line
	for _, d := range dishes {
		it := st.item(d.ItemID)
		if it == nil {
			return ""
		}
		l := line{ID: it.id, Name: it.name, Count: d.Count, Options: json.RawMessage(d.Options)}
		one := it.price
		for _, g := range st.chosen(l) {
			for _, v := range g.Values {
				one += *v.Price * int64(v.Count)
			}
		}
		p := one * int64(d.Count)
		l.Price = &p
		lines = append(lines, l)
	}
	return s.addOrder(st, lines, status, placed)
}

// chosenGroup is a group of a line's options as an order has them.
type chosenGroup struct {
	ID     string        `json:"id"`
	Name   string        `json:"name,omitempty"`
	Values []chosenValue `json:"values"`
}

type chosenValue struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Count int    `json:"count"`
	Price *int64 `json:"price,omitempty"`
}

// chosen gives the options of an ordered line with the menu's names, and its prices where the order named none.
func (s *store) chosen(l line) []chosenGroup {
	var sent []chosenGroup
	_ = json.Unmarshal(l.Options, &sent)
	for i := range sent {
		g := &sent[i]
		for _, mg := range s.item(l.ID).groups {
			if mg.id != g.ID {
				continue
			}
			g.Name = mg.name
			for j := range g.Values {
				for _, v := range mg.values {
					if v.id != g.Values[j].ID {
						continue
					}
					g.Values[j].Name = v.name
					if g.Values[j].Price == nil {
						g.Values[j].Price = &v.price
					}
				}
			}
		}
	}
	return append([]chosenGroup{}, sent...)
}

// listed gives the same options as the order list has them: ids and counts alone.
func (s *store) listed(l line) []chosenGroup {
	groups := s.chosen(l)
	for i := range groups {
		groups[i].Name = ""
		for j := range groups[i].Values {
			groups[i].Values[j].Name, groups[i].Values[j].Price = "", nil
		}
	}
	return groups
}

func (s *Server) addOrder(st *store, lines []line, status string, placed time.Time) string {
	if status == "" {
		status = StatusReceived
	}
	o := &order{status: status, venue: st, placed: placed, lines: lines}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orderSeq++
	o.id = fmt.Sprintf("%024x", 0xa0000+s.orderSeq)
	s.orders = append(s.orders, o)
	if len(s.orders) > maxKept {
		s.orders = append(s.orders[:0], s.orders[len(s.orders)-maxKept:]...)
	}
	return o.id
}

func (o *order) itemsTotal() (sum int64) {
	for _, l := range o.lines {
		sum += *l.Price
	}
	return sum
}

// total is what the checkout charges, without what it holds for items sold by weight: the items, the bag,
// a small order fee below the minimum, and the service and delivery fees.
func (o *order) total() int64 {
	sum := o.itemsTotal()
	t := sum + bagFee + serviceFee + deliveryFee
	if sum < orderMinimum {
		t += smallFee
	}
	return t
}

func (o *order) items(forList bool) []any {
	out := []any{}
	for _, l := range o.lines {
		m := map[string]any{"id": l.ID, "name": l.Name, "count": l.Count, "end_amount": *l.Price}
		if forList {
			m["is_available"] = true
			m["weighted_item_info"] = raw(l.Weighted)
			m["options"] = o.venue.listed(l)
		} else {
			m["price"] = *l.Price
		}
		out = append(out, m)
	}
	return out
}

// OrdersPerPage is how many orders one page of the order list holds.
const OrdersPerPage = 50

// ordersPage answers one page of the order list, newest first: the latest orders for token "", else
// the ones older than the order the token names. It gives false for a token it never gave.
func (s *Server) ordersPage(token string) (map[string]any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var listed []*order
	for i := len(s.orders) - 1; i >= 0; i-- {
		if s.orders[i].status != StatusUnpaid {
			listed = append(listed, s.orders[i])
		}
	}
	if token != "" {
		at := slices.IndexFunc(listed, func(o *order) bool { return "older-than-"+o.id == token })
		if at < 0 {
			return nil, false
		}
		listed = listed[at+1:]
	}
	var next any
	if len(listed) > OrdersPerPage {
		listed = listed[:OrdersPerPage]
		next = "older-than-" + listed[OrdersPerPage-1].id
	}
	out := []any{}
	for _, o := range listed {
		text, kind := words(o.status)
		cta := map[string]any{"enabled": true, "link": "REORDER", "value": "Order again"}
		if o.status != StatusDelivered {
			cta = map[string]any{"enabled": true, "link": "ORDER_TRACKING", "value": "Track order"}
		}
		out = append(out, map[string]any{
			"call_to_action": cta,
			"purchase_id":    o.id,
			"timestamp":      o.placed.Format("02/01/2006, 15:04"),
			"total":          fmt.Sprintf("EUR%d.%02d", o.total()/100, o.total()%100),
			"status":         map[string]any{"value": text, "style": "LIME"},
			"telemetry":      map[string]any{"end_amount": o.total(), "order_status_type": kind},
			"items":          o.items(true),
			"venue": map[string]any{"id": o.venue.id, "slug": o.venue.slug, "name": o.venue.name,
				"city": "Helsinki", "country": "FIN", "language": "en", "product_line": "grocery"},
		})
	}
	return map[string]any{"orders": out, "next_page_token": next}, true
}

// orderHistory answers the list that also has the orders whose payment failed, newest first.
func (s *Server) orderHistory() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []any{}
	for i := len(s.orders) - 1; i >= 0; i-- {
		o := s.orders[i]
		total := fmt.Sprintf("EUR%d.%02d", o.total()/100, o.total()%100)
		if o.status == StatusUnpaid {
			total = "--"
		}
		out = append(out, map[string]any{
			"purchase_id": o.id, "status": o.status, "received_at": o.placed.Format("02/01/2006, 15:04"), "venue_name": o.venue.name,
			"total_amount": total, "is_active": o.status != StatusDelivered && o.status != StatusUnpaid, "payment_time_ts": o.placed.UnixMilli(),
		})
	}
	return map[string]any{"orders": out}
}

// orderTracking answers the details of one order, with why its payment failed.
func (s *Server) orderTracking(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.orders {
		if o.id != id {
			continue
		}
		d := map[string]any{
			"order_id": o.id, "order_number": "512", "status": o.status, "currency": "EUR", "venue_id": o.venue.id, "venue_name": o.venue.name,
			"payment_amount": o.total(), "payment_time": map[string]any{"$date": o.placed.UnixMilli()},
			"payment_method": map[string]any{"id": cardID, "type": "card", "provider": "devpay"},
		}
		if o.status == StatusUnpaid {
			d["rejection_reason"] = map[string]any{"message": "Payment authorization failed", "rejection_key": 10, "rejection_type": "customer"}
		}
		writeJSON(w, 200, map[string]any{"order_details": d, "expires_in_seconds": 30})
		return
	}
	fail(w, http.StatusNotFound, "not_found")
}

// orderPurchase answers one order as Wolt's own order history shows it, with the names and prices of its options.
// As at Wolt, it can have a line that the order list does not: here the bag, which comes first.
func (s *Server) orderPurchase(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.orders {
		if o.id != id {
			continue
		}
		items := []any{map[string]any{"id": bagID, "name": "Bag", "count": 1, "price": bagFee, "end_amount": bagFee, "options": []any{}}}
		for _, l := range o.lines {
			items = append(items, map[string]any{"id": l.ID, "name": l.Name, "count": l.Count, "price": o.venue.item(l.ID).price,
				"end_amount": *l.Price, "options": o.venue.chosen(l)})
		}
		writeJSON(w, 200, map[string]any{
			"order_id": o.id, "status": o.status, "currency": "EUR", "venue_id": o.venue.id, "venue_name": o.venue.name,
			"total_price": o.total(), "items": items,
			"delivery_address": "Esimerkkikatu 12 A 7, 00100 Helsinki", "venue_phone": "+358400000000", "comment": "Ring the bell twice",
		})
		return
	}
	fail(w, http.StatusNotFound, "not_found")
}

// orderDetails answers the details of the orders named in ?purchases=a,b.
func (s *Server) orderDetails(w http.ResponseWriter, r *http.Request) {
	want := strings.Split(r.URL.Query().Get("purchases"), ",")
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []any{}
	for _, o := range s.orders {
		for _, id := range want {
			if o.id != id {
				continue
			}
			d := map[string]any{
				"order_id": o.id, "order_number": "512", "status": o.status, "currency": "EUR",
				"venue_id": o.venue.id, "venue_name": o.venue.name, "venue_country": "FIN",
				"venue_url":      "https://wolt.com/en/fin/helsinki/venue/" + o.venue.slug,
				"payment_amount": o.total(), "items_price": o.itemsTotal(), "delivery_price": deliveryFee, "service_fee": serviceFee,
				"payment_time": map[string]any{"$date": o.placed.UnixMilli()},
				"items":        o.items(false), "client_pre_estimate": "30-40", "eta_display_variant": "range_latest",
			}
			if o.status != StatusDelivered {
				d["delivery_handshake_code"] = "482"
			}
			out = append(out, d)
		}
	}
	writeJSON(w, 200, map[string]any{"order_details": out, "expires_in_seconds": 30})
}
