package accounts

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// AttemptState is how far an order attempt got.
type AttemptState string

const (
	AttemptSending AttemptState = "sending"
	AttemptPlaced  AttemptState = "placed"
	AttemptFailed  AttemptState = "failed"
	AttemptUnknown AttemptState = "unknown"
)

// Attempt is one try at placing an order. It lives in the account record so a
// restart cannot forget a purchase that may have gone through.
type Attempt struct {
	Key   string     `json:"key"` // AttemptKey of the order code
	Store string     `json:"store"`
	Total wolt.Money `json:"total"`
	// Fingerprint is that of the quote that was sent, to tell later whether a basket is the same order.
	Fingerprint string       `json:"fingerprint,omitempty"`
	State       AttemptState `json:"state"`
	StartedAt   time.Time    `json:"started_at"`
	FinishedAt  time.Time    `json:"finished_at,omitzero"`
	OrderID     string       `json:"order_id,omitempty"`
	Outcome     string       `json:"outcome,omitempty"`
}

// AttemptKey is the hex SHA-256 of an order code; the code itself is never stored.
func AttemptKey(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// FindAttempt returns the attempt with this key, or nil. The pointer aims into rec.
func FindAttempt(rec *Record, key string) *Attempt {
	for i := range rec.Attempts {
		if rec.Attempts[i].Key == key {
			return &rec.Attempts[i]
		}
	}
	return nil
}

// StoreLocked reports whether an attempt for the store is still Sending or
// Unknown and started less than lockFor ago. A Sending attempt locks like an
// Unknown one.
func StoreLocked(rec *Record, slug string, now time.Time, lockFor time.Duration) bool {
	for _, a := range rec.Attempts {
		if a.Store != slug || (a.State != AttemptSending && a.State != AttemptUnknown) {
			continue
		}
		if now.Sub(a.StartedAt) < lockFor {
			return true
		}
	}
	return false
}

// MarkStaleSending turns every Sending attempt into Unknown, since whoever was
// sending it is gone. It reports whether anything changed.
func MarkStaleSending(rec *Record, now time.Time) bool {
	changed := false
	for i := range rec.Attempts {
		a := &rec.Attempts[i]
		if a.State == AttemptSending {
			a.State = AttemptUnknown
			a.FinishedAt = now
			changed = true
		}
	}
	return changed
}

// unknownKeepFor is how long an Unknown attempt is kept, far past any store lock.
const unknownKeepFor = 90 * 24 * time.Hour

// PruneAttempts drops Placed and Failed attempts finished more than keepFor
// ago, and Unknown ones started more than 90 days ago. Sending ones stay.
func PruneAttempts(rec *Record, now time.Time, keepFor time.Duration) {
	kept := rec.Attempts[:0]
	for _, a := range rec.Attempts {
		resolved := a.State == AttemptPlaced || a.State == AttemptFailed
		if resolved && now.Sub(a.FinishedAt) > keepFor {
			continue
		}
		if a.State == AttemptUnknown && now.Sub(a.StartedAt) > unknownKeepFor {
			continue
		}
		kept = append(kept, a)
	}
	rec.Attempts = kept
}
