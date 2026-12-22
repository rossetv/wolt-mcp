package accounts

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// setAsideName matches exactly the names setAside gives; the first part is the account id.
var setAsideName = regexp.MustCompile(`^([0-9a-z]{1,64})\.json\.unreadable(\.([2-9]|[1-9][0-9]+))?$`)

// holdAfterSetAside is how long ordering stays off after the last save of a record that was set aside.
const holdAfterSetAside = 24 * time.Hour

// keepSetAside is how long after its last save a set-aside record is kept: well past the usual purge of 90 days,
// so there is time to put a lost key back.
const keepSetAside = 120 * 24 * time.Hour

// sweepSetAside removes the set-aside records kept long enough, and names those and the ones still here.
func (s *Store) sweepSetAside(now time.Time) {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("set-aside account records could not be listed", "error", err.Error())
		}
		return
	}
	var kept, removed []string
	for _, e := range ents {
		m := setAsideName.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		age := now.Sub(info.ModTime())
		said := fmt.Sprintf("%s (%d days old)", ShortID(m[1]), int(age/(24*time.Hour)))
		if age > keepSetAside && !s.replacedLately(m[1], now) && os.Remove(filepath.Join(s.dir, e.Name())) == nil {
			removed = append(removed, said)
		} else {
			kept = append(kept, said)
		}
	}
	if len(removed) > 0 {
		slog.Warn("removed set-aside account records last saved over 120 days ago", "accounts", removed)
	}
	if len(kept) > 0 {
		slog.Warn("account records that could not be opened are still set aside; they are removed 120 days after their last save, later if replaced since", "accounts", kept)
	}
}

// replacedLately is true while the record that took a set-aside one's place does not open or is still new:
// a record already old can have been set aside only just now, by a wrong key.
func (s *Store) replacedLately(id string, now time.Time) bool {
	rec, err := s.read(id)
	if errors.Is(err, ErrNotFound) {
		return false
	}
	return err != nil || now.Sub(rec.Created) <= keepSetAside
}

// HeldError refuses to turn ordering on: a record of this account that may remember an order was set aside.
type HeldError struct {
	// Until is when ordering can be turned on, or zero when that cannot be told.
	Until time.Time
}

func (e *HeldError) Error() string {
	when := "once its file can be checked"
	if !e.Until.IsZero() {
		when = "from " + e.UntilText()
	}
	return "ordering was not turned on: the earlier record of this account could not be read, so an order from it may have gone through; " +
		"check the Wolt order history first; ordering can be turned on " + when
}

// Cause is what a log line may say.
func (e *HeldError) Cause() string { return e.Error() }

// UntilText is Until for a person, rounded up to the minute so that it is never too early.
func (e *HeldError) UntilText() string {
	return e.Until.Add(time.Minute - time.Nanosecond).UTC().Truncate(time.Minute).Format("2 January 2006 at 15:04 UTC")
}

// OrderingHeld fails with a *HeldError while a set-aside record of id was last saved less than a day ago.
func (s *Store) OrderingHeld(id string) error {
	ents, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &HeldError{}
	}
	var until time.Time
	for _, e := range ents {
		if m := setAsideName.FindStringSubmatch(e.Name()); m == nil || m[1] != id {
			continue
		}
		// Setting a record aside renames it, so the file's time is still that of its last save.
		info, err := e.Info()
		if err != nil {
			return &HeldError{}
		}
		if t := info.ModTime().Add(holdAfterSetAside); t.After(until) {
			until = t
		}
	}
	if time.Now().Before(until) {
		return &HeldError{Until: until}
	}
	return nil
}
