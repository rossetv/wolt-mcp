package mcp

import (
	"context"
	"errors"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// ErrNotLinked is what Accounts gives for a person with no record, a record that is not linked, a sign-in
// that expired, or a person the server has no room for. The four are told apart to nobody.
var ErrNotLinked = errors.New("mcp: the person has no usable Wolt link")

// Settings are one person's saved choices.
type Settings struct {
	AddressID   string
	AddressName string
	CardID      string
	CardLabel   string
	Ordering    bool
	Limit       *wolt.Money
}

// Accounts is what the tools need of the account store. It never creates a record.
type Accounts interface {
	// WithSession runs fn with a working Wolt access token for the account, refreshing it when needed.
	// It gives ErrNotLinked when there is none.
	WithSession(ctx context.Context, id string, fn func(ctx context.Context, token string) error) error
	// Settings gives the account's choices, or ErrNotLinked when there is no record.
	Settings(ctx context.Context, id string) (Settings, error)
	// SetLimit saves the account's per-order spending limit.
	SetLimit(ctx context.Context, id string, limit wolt.Money) error
}

// Line is one basket line as the person sees it.
type Line struct {
	ItemID string
	Name   string
	Count  int
	Price  wolt.Money
}

// Bill is a basket priced by Wolt: lines, each fee, and the total.
type Bill struct {
	StoreID string
	Lines   []Line
	Fees    []Line
	Total   wolt.Money
}

// Change sets how many of an item the basket holds; zero removes it.
type Change struct {
	ItemID string
	Count  int
}

// Shop prices and changes baskets.
type Shop interface {
	Bill(ctx context.Context, id, token, storeID string) (Bill, error)
	Update(ctx context.Context, id, token, storeID string, changes []Change) (Bill, error)
}

// Prepared is what a person must agree to before an order is placed.
type Prepared struct {
	Bill            Bill
	Code            string
	CardLabel       string
	AddressName     string
	Expected        string
	Acknowledgments []string // in Wolt's words
}

// Placed is a placed order.
type Placed struct {
	OrderID  string
	Charged  wolt.Money
	Expected string
	Tracking string
}

// Orders prepares and places orders. It is used only when ordering is on.
type Orders interface {
	Prepare(ctx context.Context, id, token, storeID string) (Prepared, error)
	Place(ctx context.Context, id, token, code, storeID string, total wolt.Money) (Placed, error)
}

// AccountIDs derives an account id from an email, the way the account store does (vault.Vault does).
type AccountIDs interface{ AccountID(email string) string }
