package accounts

import (
	"errors"
	"os"
	"regexp"
	"time"
)

// setAsideName matches exactly the names setAside gives; the first part is the account id.
var setAsideName = regexp.MustCompile(`^([0-9a-z]{1,64})\.json\.unreadable(\.([2-9]|[1-9][0-9]+))?$`)

// holdAfterSetAside is how long ordering stays off after the last save of a record that was set aside.
const holdAfterSetAside = 24 * time.Hour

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
