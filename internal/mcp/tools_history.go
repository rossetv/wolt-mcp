package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	defaultOrders = 5
	maxOrders     = 20
	maxLive       = 10 // orders on their way whose live state is read in one answer
)

func registerHistory(r *registry) {
	readTool(r, "order_history",
		"List the person's recent Wolt orders, newest first: store, date (local time), status, items with quantities (grams for items sold by weight) and total. "+
			"For an order on its way it adds the live status, expected arrival and a tracking link. "+
			"The item ids can go to update_basket to order the same things again: pass grams, not quantity, for a line that shows grams.", orderHistory)
	readTool(r, "track_order",
		"Check an order's live status in Wolt's words, its expected arrival, the delivery code the courier asks for, "+
			"the store, the total and a link that opens it in the Wolt app. Give an order id, or leave it out "+
			"for every order still on its way.", trackOrder)
}

type historyIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many orders, newest first; default 5, at most 20"`
}

type orderItemView struct {
	ID        string    `json:"item_id"`
	Quantity  int       `json:"quantity,omitempty"` // absent for a line sold by weight
	Grams     int       `json:"grams,omitempty"`    // what was bought of a line sold by weight
	Untrusted Untrusted `json:"untrusted"`          // the item's name
}

type orderView struct {
	OrderID      string          `json:"order_id"`
	StoreID      string          `json:"store_id"`
	Placed       *Untrusted      `json:"placed,omitempty"` // date and time, in the store's local time
	Status       Untrusted       `json:"status"`           // in Wolt's words
	OnItsWay     bool            `json:"on_its_way"`
	ArrivesInMin *Untrusted      `json:"expected_arrival_minutes,omitempty"`
	DeliveryCode *Untrusted      `json:"delivery_code,omitempty"`
	Total        *Money          `json:"total,omitempty"`
	Items        []orderItemView `json:"items,omitempty"`
	Link         string          `json:"tracking_link,omitempty"`
	Untrusted    Untrusted       `json:"untrusted"` // the store's name
}

func isOnItsWay(t *wolt.Tracking) bool {
	return t.StatusCode != "delivered" && t.StatusCode != "rejected" && t.StatusCode != "cancelled"
}

// live adds what Wolt knows about an order on its way.
func (v *orderView) live(lang string, t *wolt.Tracking, withCode bool) {
	v.Status = Untrusted{Text: shortened(t.Status)}
	v.OnItsWay = isOnItsWay(t)
	if t.Estimate != "" && v.OnItsWay {
		v.ArrivesInMin = &Untrusted{Text: shortened(t.Estimate)}
	}
	if withCode && v.OnItsWay && t.DeliveryCode != "" {
		v.DeliveryCode = &Untrusted{Text: shortened(t.DeliveryCode)}
	}
	v.Link = wolt.OrderLink(lang, t.OrderID)
}

func totalOf(minor int64, currency string) (*Money, error) {
	if currency == "" {
		return nil, nil
	}
	m, err := money(wolt.Money{Amount: minor, Currency: currency})
	return &m, err
}

// placedText writes the list's day-first "14/03/2027, 19:05" as "14 Mar 2027, 19:05", which no
// reader takes for month-first; text in another shape is passed on as it is.
func placedText(s string) string {
	t, err := time.Parse("02/01/2006, 15:04", s)
	if err != nil {
		return s
	}
	return t.Format("2 Jan 2006, 15:04")
}

func historyView(lang string, o wolt.Order) (orderView, error) {
	v := orderView{OrderID: o.ID, StoreID: o.StoreID, Status: Untrusted{Text: shortened(o.Status)},
		OnItsWay: o.Active, Untrusted: Untrusted{Name: shortened(o.StoreName)}}
	if o.Placed != "" {
		v.Placed = &Untrusted{Text: shortened(placedText(o.Placed))}
	}
	var err error
	if v.Total, err = totalOf(o.TotalMinor, o.Currency); err != nil {
		return orderView{}, err
	}
	for _, i := range o.Items {
		iv := orderItemView{ID: i.ID, Quantity: i.Count, Grams: i.Grams, Untrusted: Untrusted{Name: shortened(i.Name)}}
		if i.Grams > 0 {
			iv.Quantity = 0
		}
		v.Items = append(v.Items, iv)
	}
	if o.Active {
		v.Link = wolt.OrderLink(lang, o.ID)
	}
	return v, nil
}

func isNotFound(err error) bool {
	var st *wolt.StatusError
	return errors.As(err, &st) && st.Status == http.StatusNotFound
}

type historyOut struct {
	Orders []orderView `json:"orders"`
}

func orderHistory(ctx context.Context, c *Call, in historyIn) (any, string, error) {
	limit := in.Limit
	if limit < 1 {
		limit = defaultOrders
	}
	limit = min(limit, maxOrders)
	d := c.Deps()
	out := historyOut{Orders: []orderView{}}
	err := c.Session(ctx, func(ctx context.Context, tok string) error {
		out.Orders = out.Orders[:0]
		all, err := d.Wolt.OrderHistory(ctx, tok, limit)
		if err != nil {
			return err
		}
		live := 0
		for _, o := range all {
			v, err := historyView(d.Language, o)
			if err != nil {
				return err
			}
			if o.Active && live < maxLive {
				live++
				t, err := d.Wolt.TrackOrder(ctx, tok, o.ID, all)
				if err != nil && !isNotFound(err) {
					return err
				}
				if err == nil {
					v.live(d.Language, t, false)
				}
			}
			out.Orders = append(out.Orders, v)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(out.Orders) == 0 {
		return out, "There are no orders yet.", nil
	}
	return out, fmt.Sprintf("%d order(s), newest first. To order the same again, pass the item ids and quantities (grams for items sold by weight) to update_basket.", len(out.Orders)), nil
}

type trackIn struct {
	OrderID string `json:"order_id,omitempty" jsonschema:"an order id from order_history; leave out for every order still on its way"`
}

type trackOut struct {
	Orders []orderView `json:"orders"`
}

func trackView(lang string, t *wolt.Tracking) (orderView, error) {
	v := orderView{OrderID: t.OrderID, StoreID: t.StoreID, Untrusted: Untrusted{Name: shortened(t.StoreName)}}
	v.live(lang, t, true)
	var err error
	if v.Total, err = totalOf(t.TotalMinor, t.Currency); err != nil {
		return orderView{}, err
	}
	return v, nil
}

func trackOrder(ctx context.Context, c *Call, in trackIn) (any, string, error) {
	d := c.Deps()
	out := trackOut{Orders: []orderView{}}
	err := c.Session(ctx, func(ctx context.Context, tok string) error {
		out.Orders = out.Orders[:0]
		ids := []string{in.OrderID}
		var all []wolt.Order
		if in.OrderID == "" {
			var err error
			all, err = d.Wolt.OrderHistory(ctx, tok, 50)
			if err != nil {
				return err
			}
			ids = ids[:0]
			for _, o := range all {
				if o.Active && len(ids) < maxLive {
					ids = append(ids, o.ID)
				}
			}
		}
		for _, id := range ids {
			t, err := d.Wolt.TrackOrder(ctx, tok, id, all)
			switch {
			case errors.Is(err, wolt.ErrInvalidID):
				return refuse("That is not an order id; order_history lists them.")
			case isNotFound(err):
				return refuse("Wolt has no order with that id.")
			case err != nil:
				return err
			}
			v, err := trackView(d.Language, t)
			if err != nil {
				return err
			}
			out.Orders = append(out.Orders, v)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(out.Orders) == 0 {
		return out, "No orders are on their way.", nil
	}
	return out, fmt.Sprintf("%d order(s). The status is in Wolt's words; give the delivery code to the courier if one is shown.", len(out.Orders)), nil
}
