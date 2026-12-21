package site

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// notices are the only messages the page shows after an action; the query holds a code, never text.
var notices = map[string]string{
	"link_failed":  "Linking did not work. Check what you pasted and try again.",
	"linked":       "Your Wolt account is linked.",
	"unlinked":     "Your Wolt account is unlinked.",
	"saved":        "Saved.",
	"bad_limit":    "That limit is not an amount above zero.",
	"wolt_failed":  "Wolt did not answer. Try again in a moment.",
	"wolt_slow":    "Wolt is slow right now. Reload in a moment to see the rest.",
	"needs_limit":  "Set a limit first: ordering stays refused until you do.",
	"needs_choice": "Pick one of the saved options.",
}

type option struct {
	ID       string
	Name     string
	Selected bool
}

type view struct {
	State  string // unlinked, linked, expired, full or error
	Email  string
	Notice string

	LastUsed string
	URL      string

	Addresses    []option
	AddressName  string // the saved choice, shown when the list is not
	AddressError bool
	AddressUnset bool
	Cards        []option
	CardLabel    string
	CardsNeedBasket,
	CardsError bool

	Ordering     bool
	OrderingOn   bool
	Limit        string
	LimitCurrent string
}

func (s *Site) page(w http.ResponseWriter, r *http.Request) {
	id, email, ok := s.who(w, r)
	if !ok {
		return
	}
	rec, err := s.accounts.Get(id)
	if err != nil {
		s.log.Error("account not read", "account", short(id), "error", err.Error())
		s.render(w, http.StatusInternalServerError, view{State: "error"})
		return
	}
	v := view{State: string(rec.State), Email: email, Notice: notices[r.URL.Query().Get("notice")], URL: s.cfg.URL + "/mcp"}
	switch rec.State {
	case accounts.Linked:
		ctx, cancel := context.WithTimeout(r.Context(), s.budget)
		defer cancel()
		s.linked(ctx, &v, id, rec)
		if ctx.Err() != nil {
			v.Notice = notices["wolt_slow"]
		}
	case accounts.Expired:
	default:
		v.State = "unlinked"
	}
	s.render(w, http.StatusOK, v)
}

func (s *Site) linked(ctx context.Context, v *view, id string, rec accounts.Record) {
	v.LastUsed = ago(s.now().Sub(rec.LastUsed))
	set := rec.Settings
	v.Ordering = s.cfg.Ordering
	v.OrderingOn = set.Ordering
	if set.Limit != nil {
		v.Limit = money(set.Limit.Amount, set.Limit.Currency)
		v.LimitCurrent = set.Limit.Currency
	}

	v.AddressName = set.AddressName
	if addrs, err := s.choices.Addresses(ctx, id); err != nil {
		v.AddressError = true
	} else if len(addrs) > 1 {
		v.AddressUnset = true
		for _, a := range addrs {
			chosen := a.ID == set.AddressID
			v.AddressUnset = v.AddressUnset && !chosen
			v.Addresses = append(v.Addresses, option{ID: a.ID, Name: a.Name, Selected: chosen})
		}
	} else if len(addrs) == 1 && v.AddressName == "" {
		v.AddressName = addrs[0].Name
	}

	v.CardLabel = set.CardLabel
	if !s.cfg.Ordering {
		return
	}
	cards, err := s.choices.Cards(ctx, id)
	switch {
	case errors.Is(err, ErrNoBasket):
		v.CardsNeedBasket = true
	case err != nil:
		v.CardsError = true
	default:
		for _, c := range usable(cards) {
			v.Cards = append(v.Cards, option{ID: c.ID, Name: c.Label(), Selected: c.ID == set.CardID})
		}
	}
}

func usable(cards []wolt.Card) []wolt.Card {
	var out []wolt.Card
	for _, c := range cards {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out
}

func (s *Site) render(w http.ResponseWriter, status int, v view) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, "page.html", v); err != nil {
		s.log.Error("page not drawn", "error", err.Error())
	}
}

// money writes an amount in minor units as a decimal with the currency's own number of decimals.
func money(minor int64, currency string) string {
	exp, ok := wolt.CurrencyExponent(currency)
	if !ok {
		exp = 2
	}
	if exp == 0 {
		return strconv.FormatInt(minor, 10)
	}
	sign := ""
	u := uint64(minor)
	if minor < 0 {
		sign, u = "-", -u
	}
	div := uint64(1)
	for range exp {
		div *= 10
	}
	return fmt.Sprintf("%s%d.%0*d", sign, u/div, exp, u%div)
}

func ago(d time.Duration) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return fmt.Sprintf("1 %s ago", unit)
		}
		return fmt.Sprintf("%d %ss ago", n, unit)
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute")
	case d < 24*time.Hour:
		return plural(int(d/time.Hour), "hour")
	default:
		return plural(int(d/(24*time.Hour)), "day")
	}
}
