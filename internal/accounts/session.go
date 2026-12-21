package accounts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

var (
	// ErrNotLinked means the person has no Wolt session: they should link their account on the site.
	ErrNotLinked = errors.New("accounts: no Wolt account is linked")
	// ErrExpired means Wolt refused the stored session: they should link again on the site.
	ErrExpired = errors.New("accounts: the Wolt sign-in has expired")
	// ErrLinkRefused means Wolt did not accept the pasted sign-in link or cookie, or refused the session it gave.
	ErrLinkRefused = errors.New("accounts: Wolt did not accept that sign-in link or cookie; it may be used up or out of date")
	// ErrBadLink and ErrBadCookie mean the pasted text is not shaped like a Wolt sign-in link or cookie value.
	ErrBadLink   = errors.New("accounts: that is not a Wolt sign-in link")
	ErrBadCookie = errors.New("accounts: that is not a Wolt cookie value")
	// ErrLinkUnchecked means the account is linked, but Wolt could not be reached to prove the session works.
	ErrLinkUnchecked = errors.New("accounts: linked, but Wolt could not be reached to check it")
)

const (
	// maxNearExpiry caps how long before it ends an access token counts as spent.
	maxNearExpiry = 2 * time.Minute
	// keepAliveEvery is how often a linked, active session is refreshed on its own.
	keepAliveEvery = 24 * time.Hour
	// sweepEvery is how often Run looks for work.
	sweepEvery = time.Hour
)

// Config is what Sessions needs besides the store and the Wolt client.
type Config struct {
	IdleAfter  time.Duration    // no keep-alive for accounts unused this long
	PurgeAfter time.Duration    // accounts unused this long are deleted
	Now        func() time.Time // the clock; time.Now when nil
	Log        *slog.Logger     // slog.Default() when nil
}

// Sessions keeps each linked person's Wolt session working.
type Sessions struct {
	store *Store
	wolt  *wolt.Client
	cfg   Config
	flows singleflight.Group
}

// NewSessions returns a Sessions over the store and the one shared Wolt client.
func NewSessions(store *Store, client *wolt.Client, cfg Config) *Sessions {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Sessions{store: store, wolt: client, cfg: cfg}
}

// Client returns the shared Wolt client.
func (s *Sessions) Client() *wolt.Client { return s.wolt }

func (s *Sessions) log(id string) *slog.Logger { return s.cfg.Log.With("account", ShortID(id)) }

// WithSession gives fn a valid access token. The token is refreshed first when it is missing or
// close to its end. If fn fails with wolt.ErrUnauthorized the token is refreshed once and fn runs
// once more. ErrNotLinked and ErrExpired say the person has to link on the site.
func (s *Sessions) WithSession(ctx context.Context, id string, fn func(ctx context.Context, token string) error) error {
	tok, err := s.token(ctx, id, "")
	if err != nil {
		return err
	}
	_ = s.store.TouchUsed(id, s.cfg.Now())
	err = fn(ctx, tok)
	if !errors.Is(err, wolt.ErrUnauthorized) {
		return err
	}
	tok, err = s.token(ctx, id, tok)
	if err != nil {
		return err
	}
	return fn(ctx, tok)
}

// FreshToken returns an access token that is not near its end, refreshing first if it is. Nothing
// is retried afterwards: it is for a call that must be sent only once.
func (s *Sessions) FreshToken(ctx context.Context, id string) (string, error) {
	tok, err := s.token(ctx, id, "")
	if err == nil {
		_ = s.store.TouchUsed(id, s.cfg.Now())
	}
	return tok, err
}

type refreshResult struct{ access string }

// token returns a usable access token. With stale set, that token was just refused, so a stored
// token equal to it is not used.
func (s *Sessions) token(ctx context.Context, id, stale string) (string, error) {
	rec, err := s.store.Get(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", ErrNotLinked
		}
		return "", err
	}
	if err := stateError(rec); err != nil {
		return "", err
	}
	if s.usable(rec.Session, stale) {
		return rec.Session.Access, nil
	}
	return s.refreshOnce(ctx, id, stale, false)
}

func stateError(rec Record) error {
	switch {
	case rec.State == Expired:
		return ErrExpired
	case rec.State != Linked || rec.Session == nil || rec.Session.Refresh == "":
		return ErrNotLinked
	}
	return nil
}

func (s *Sessions) usable(ses *Session, stale string) bool {
	return ses.Access != "" && ses.Access != stale && s.cfg.Now().Add(nearExpiry(ses)).Before(ses.ExpiresAt)
}

// nearExpiry is how long before its end a token counts as spent: never more than a quarter of its
// life, so a short-lived fresh token is not refreshed on every call.
func nearExpiry(ses *Session) time.Duration {
	if life := ses.ExpiresAt.Sub(ses.RefreshedAt); life > 0 {
		return min(maxNearExpiry, life/4)
	}
	return maxNearExpiry
}

// refreshOnce runs one refresh for the account, however many callers ask at once. The work is cut
// off from the first caller's context, so one caller giving up does not fail the others.
func (s *Sessions) refreshOnce(ctx context.Context, id, stale string, force bool) (string, error) {
	work := context.WithoutCancel(ctx)
	ch := s.flows.DoChan(id, func() (any, error) {
		a, err := s.refresh(work, id, stale, force)
		return refreshResult{a}, err
	})
	select {
	case r := <-ch:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(refreshResult).access, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// refresh trades the stored refresh token for new tokens and stores them before returning the access token.
func (s *Sessions) refresh(ctx context.Context, id, stale string, force bool) (string, error) {
	// Another process (local mode runs one per client) may refresh the same session: only one at a time
	// spends the refresh token, and the next finds the new tokens stored.
	unlock, err := s.store.LockRefresh(id)
	if err != nil {
		return "", err
	}
	defer unlock()
	// A second round happens only when the stored token changed while Wolt was refusing the old one.
	for range 2 {
		rec, err := s.store.Get(id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return "", ErrNotLinked
			}
			return "", err
		}
		if err := stateError(rec); err != nil {
			return "", err
		}
		// Someone else refreshed since the caller looked.
		if !force && s.usable(rec.Session, stale) {
			return rec.Session.Access, nil
		}
		used := rec.Session.Refresh
		t, err := s.wolt.Refresh(ctx, used)
		switch {
		case err == nil:
			return s.persist(id, used, t)
		case errors.Is(err, wolt.ErrSignedOut):
			changed, notLinked, err := s.expire(id, used)
			if err != nil {
				return "", err
			}
			if notLinked {
				return "", ErrNotLinked
			}
			if !changed {
				s.log(id).Warn("wolt session refused; marked expired")
				return "", ErrExpired
			}
			force = false
		default:
			s.log(id).Warn("wolt session refresh failed", "err", err)
			return "", err
		}
	}
	return "", errors.New("accounts: the stored session kept changing")
}

// persist stores the new tokens. When the stored refresh token is no longer the one that was used,
// someone else stored a session meanwhile (a new link): theirs is kept.
func (s *Sessions) persist(id, used string, t wolt.Tokens) (string, error) {
	now := s.cfg.Now()
	access := t.Access
	err := s.store.Update(id, func(r *Record) error {
		if r.Session != nil && r.Session.Refresh != used && r.State == Linked {
			access = r.Session.Access
			return errNoChange
		}
		if r.State != Linked {
			return ErrNotLinked
		}
		r.Session = &Session{Access: t.Access, Refresh: t.Refresh, ExpiresAt: t.ExpiresAt, RefreshedAt: now}
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		return "", err
	}
	return access, nil
}

var errNoChange = errors.New("no change")

// expire marks a linked account expired unless its stored refresh token is no longer the one Wolt
// refused. changed is true when the token had been replaced meanwhile; notLinked when the person
// unlinked meanwhile, which leaves the record as it is.
func (s *Sessions) expire(id, refused string) (changed, notLinked bool, err error) {
	err = s.store.Update(id, func(r *Record) error {
		if r.State != Linked || r.Session == nil {
			notLinked = true
			return errNoChange
		}
		if r.Session.Refresh != refused {
			changed = true
			return errNoChange
		}
		r.State = Expired
		r.Session = nil
		return nil
	})
	if errors.Is(err, errNoChange) {
		err = nil
	}
	return changed, notLinked, err
}

// LinkWithSignInLink links the account from a pasted sign-in link. The link is only parsed, never opened.
func (s *Sessions) LinkWithSignInLink(ctx context.Context, id, link string) error {
	token, err := wolt.ParseSignInLink(link)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadLink, err)
	}
	return s.link(ctx, id, func() (wolt.Tokens, error) { return s.wolt.ExchangeSignInToken(ctx, token) })
}

// LinkWithCookie links the account from a pasted __wrtoken cookie value.
func (s *Sessions) LinkWithCookie(ctx context.Context, id, cookie string) error {
	refresh, err := wolt.ParseRefreshCookie(cookie)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadCookie, err)
	}
	return s.link(ctx, id, func() (wolt.Tokens, error) { return s.wolt.Refresh(ctx, refresh) })
}

func (s *Sessions) link(ctx context.Context, id string, exchange func() (wolt.Tokens, error)) error {
	if _, err := s.store.Get(id); err != nil {
		return err
	}
	t, err := exchange()
	if errors.Is(err, wolt.ErrSignedOut) {
		return ErrLinkRefused
	}
	if err != nil {
		return fmt.Errorf("accounts: could not sign in at Wolt: %w", err)
	}
	// The one-time link or cookie is spent, and a cookie exchange rotates the token, so the new
	// session is kept unless Wolt plainly refuses it.
	unchecked := false
	if _, err := s.wolt.DeliveryInfo(ctx, t.Access); err != nil {
		if errors.Is(err, wolt.ErrUnauthorized) || errors.Is(err, wolt.ErrSignedOut) {
			return fmt.Errorf("%w: the new session did not work at Wolt: %w", ErrLinkRefused, err)
		}
		s.log(id).Warn("could not check the new wolt session; keeping it", "err", err)
		unchecked = true
	}
	// A refresh that began with the old refresh token must not store its result over this link.
	unlock, err := s.store.LockRefresh(id)
	if err != nil {
		return err
	}
	defer unlock()
	now := s.cfg.Now()
	err = s.store.Update(id, func(r *Record) error {
		r.Session = &Session{Access: t.Access, Refresh: t.Refresh, ExpiresAt: t.ExpiresAt, RefreshedAt: now}
		r.State = Linked
		r.LastUsed = now
		// It may be another Wolt account: its addresses and cards are not these, and ordering is a new choice.
		r.Settings.AddressID, r.Settings.AddressName = "", ""
		r.Settings.CardID, r.Settings.CardLabel = "", ""
		r.Settings.Ordering = false
		return nil
	})
	if err != nil {
		return err
	}
	s.log(id).Info("wolt account linked")
	if unchecked {
		return ErrLinkUnchecked
	}
	return nil
}

// Run keeps sessions alive until ctx ends: it sweeps at once and then every hour.
func (s *Sessions) Run(ctx context.Context) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		s.Sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sweep deletes accounts idle past PurgeAfter (and unreadable records not written for that long) and refreshes each linked, active account whose
// session has not been refreshed for a day. Accounts idle past IdleAfter, and expired ones, are left alone.
func (s *Sessions) Sweep(ctx context.Context) {
	now := s.cfg.Now()
	purge, err := s.store.PurgeDue(now, s.cfg.PurgeAfter)
	if err != nil {
		s.cfg.Log.Warn("listing accounts to purge failed", "err", err)
	}
	gone := map[string]bool{}
	for _, id := range purge {
		deleted, err := s.store.DeleteIfUnused(id, now, s.cfg.PurgeAfter)
		if err != nil {
			gone[id] = true
			s.log(id).Warn("purging account failed", "err", err)
			continue
		}
		if deleted {
			gone[id] = true
			s.log(id).Info("idle account deleted")
		}
	}
	if n, err := s.store.PurgeUnreadable(now, s.cfg.PurgeAfter); err != nil {
		s.cfg.Log.Warn("purging unreadable records failed", "err", err)
	} else if n > 0 {
		s.cfg.Log.Info("old unreadable account records deleted", "count", n)
	}
	idle, err := s.store.Idle(now, s.cfg.IdleAfter)
	if err != nil {
		s.cfg.Log.Warn("listing idle accounts failed", "err", err)
		return
	}
	for _, id := range idle {
		gone[id] = true
	}
	ids, err := s.store.List()
	if err != nil {
		s.cfg.Log.Warn("listing accounts failed", "err", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if gone[id] {
			continue
		}
		rec, err := s.store.Get(id)
		if err != nil || stateError(rec) != nil || now.Sub(rec.Session.RefreshedAt) < keepAliveEvery ||
			now.Sub(rec.Session.RefreshTried) < keepAliveEvery {
			continue
		}
		if _, err := s.refreshOnce(ctx, id, "", true); err != nil {
			s.log(id).Warn("keep-alive refresh failed", "err", err)
			_ = s.store.Update(id, func(r *Record) error {
				if r.State != Linked || r.Session == nil {
					return errNoChange
				}
				r.Session.RefreshTried = now
				return nil
			})
		}
	}
}
