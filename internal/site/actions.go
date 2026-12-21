package site

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/rossetv/wolt-mcp/internal/accounts"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// maxForm bounds what a form may carry; a pasted link or cookie is far smaller.
const maxForm = 16 << 10

// Linker is what the forms need from the sessions: *accounts.Sessions fits.
type Linker interface {
	LinkWithSignInLink(ctx context.Context, id, link string) error
	LinkWithCookie(ctx context.Context, id, cookie string) error
	ChooseAddress(ctx context.Context, id, addressID string) error
	ChooseCard(ctx context.Context, id, cardID string) error
}

// Settings is what the forms need from the store: *accounts.Store fits.
type Settings interface {
	Unlink(id string) error
	Update(id string, fn func(*accounts.Record) error) error
}

// HandleActions adds the handlers of the page's forms.
func (s *Site) HandleActions(l Linker, st Settings) {
	s.Handle("POST /link", s.action("link", func(r *http.Request, id string) string {
		return linkNotice(l.LinkWithSignInLink(r.Context(), id, strings.TrimSpace(r.PostFormValue("link"))))
	}))
	s.Handle("POST /cookie", s.action("cookie", func(r *http.Request, id string) string {
		return linkNotice(l.LinkWithCookie(r.Context(), id, strings.TrimSpace(r.PostFormValue("cookie"))))
	}))
	s.Handle("POST /unlink", s.action("unlink", func(r *http.Request, id string) string {
		if err := st.Unlink(id); err != nil {
			return "wolt_failed"
		}
		return "unlinked"
	}))
	s.Handle("POST /address", s.action("address", func(r *http.Request, id string) string {
		addr := r.PostFormValue("address_id")
		if addr == "" {
			return "needs_choice"
		}
		return choiceNotice(l.ChooseAddress(r.Context(), id, addr))
	}))
	s.Handle("POST /card", s.action("card", func(r *http.Request, id string) string {
		if !s.cfg.Ordering {
			return ""
		}
		return choiceNotice(l.ChooseCard(r.Context(), id, r.PostFormValue("card_id")))
	}))
	s.Handle("POST /ordering", s.action("ordering", func(r *http.Request, id string) string {
		if !s.cfg.Ordering {
			return ""
		}
		on := r.PostFormValue("ordering")
		if on != "on" && on != "off" {
			return "needs_choice"
		}
		noLimit := false
		err := st.Update(id, func(rec *accounts.Record) error {
			rec.Settings.Ordering = on == "on"
			noLimit = rec.Settings.Limit == nil
			return nil
		})
		switch {
		case err != nil:
			return "wolt_failed"
		case on == "on" && noLimit:
			return "needs_limit"
		}
		return "saved"
	}))
	s.Handle("POST /limit", s.action("limit", func(r *http.Request, id string) string {
		cur := strings.ToUpper(strings.TrimSpace(r.PostFormValue("currency")))
		amount, ok := ParseAmount(r.PostFormValue("limit"), cur)
		if !ok {
			return "bad_limit"
		}
		m := wolt.Money{Amount: amount, Currency: cur}
		if accounts.ValidateLimit(m) != nil {
			return "bad_limit"
		}
		if err := st.Update(id, func(rec *accounts.Record) error {
			rec.Settings.Limit = &m
			return nil
		}); err != nil {
			return "wolt_failed"
		}
		return "saved"
	}))
}

// action wraps a form handler: it knows the person, reads a capped form and redirects with the notice the
// handler returns. An empty notice means the form does not exist on this server.
func (s *Site) action(name string, do func(r *http.Request, id string) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.Person(w, r)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "That form was not understood.", http.StatusBadRequest)
			return
		}
		notice := do(r, id)
		if notice == "" {
			http.NotFound(w, r)
			return
		}
		s.log.Info("site action", "account", accounts.ShortID(id), "action", name, "notice", notice)
		http.Redirect(w, r, "/?notice="+notice, http.StatusSeeOther)
	}
}

func linkNotice(err error) string {
	switch {
	case err == nil:
		return "linked"
	case errors.Is(err, accounts.ErrLinkUnchecked):
		return "link_unchecked"
	case errors.Is(err, accounts.ErrBadLink):
		return "bad_link"
	case errors.Is(err, accounts.ErrBadCookie):
		return "bad_cookie"
	case errors.Is(err, accounts.ErrLinkRefused):
		return "link_refused"
	}
	return "wolt_failed"
}

func choiceNotice(err error) string {
	switch {
	case err == nil:
		return "saved"
	case errors.Is(err, accounts.ErrNoSuchChoice), errors.Is(err, accounts.ErrNeedBasket):
		return "needs_choice"
	}
	return "wolt_failed"
}

// ParseAmount reads a decimal such as "25.50" as minor units, using the currency's own number of decimals.
// It refuses an unknown currency, a sign, more decimals than the currency has, and anything that is not digits.
func ParseAmount(s, currency string) (int64, bool) {
	exp, ok := wolt.CurrencyExponent(currency)
	if !ok {
		return 0, false
	}
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > exp || (strings.Contains(s, ".") && frac == "") {
		return 0, false
	}
	digits := whole + frac + strings.Repeat("0", exp-len(frac))
	for _, c := range digits {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	return n, err == nil
}
