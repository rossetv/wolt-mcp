package wolt

import "encoding/json"

// Money is an amount in minor units (cents) with its ISO currency code.
type Money struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// Address is a saved delivery address.
type Address struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`  // the label the person gave it
	Label string  `json:"label"` // its kind, such as home or work
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	// UserID is Wolt's id of the login that saved it; empty when Wolt does not say. It is never shown.
	UserID string `json:"-"`
}

// Store is a venue that can deliver.
type Store struct {
	ID       string `json:"id"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Online   bool   `json:"online"`
	Delivers bool   `json:"delivers"`
	Country  string `json:"country,omitempty"`
	City     string `json:"city,omitempty"` // the city slug, as used in app links
	Currency string `json:"currency,omitempty"`
	// EstimateMinutes is the mean delivery estimate; 0 when unknown.
	EstimateMinutes int     `json:"estimate_minutes,omitempty"`
	Rating          float64 `json:"rating,omitempty"`
	ProductLine     string  `json:"product_line,omitempty"`
}

// Item is a product in a store's catalogue.
type Item struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Price         Money  `json:"price"`
	OriginalPrice *Money `json:"original_price,omitempty"` // set when the item is on offer
	UnitPrice     string `json:"unit_price,omitempty"`
	InStock       bool   `json:"in_stock"`
	MaxQuantity   int    `json:"max_quantity,omitempty"`
	ByWeight      bool   `json:"by_weight,omitempty"`
	GramsPerStep  int    `json:"grams_per_step,omitempty"`
	PricePerKg    *Money `json:"price_per_kg,omitempty"`
	NeedsOptions  bool   `json:"needs_options,omitempty"` // the item has option groups
	ImageURL      string `json:"image_url,omitempty"`
	Restricted    bool   `json:"restricted,omitempty"` // alcohol or an age restriction

	Groups []OptionGroup `json:"groups,omitempty"` // in the menu's order
	// OptionsUnreadable says the item has groups that could not all be read; Groups is then empty.
	OptionsUnreadable bool `json:"options_unreadable,omitempty"`

	// What the checkout preview carries for the line, as Wolt gave it.
	CategoryIDs     []string        `json:"-"`
	AlcoholPermille int             `json:"-"`
	Restrictions    json.RawMessage `json:"-"`
	WeightInput     string          `json:"-"` // how the weight of a by-weight item is chosen: ByGrams or ByPiece
	// What the order carries for the line, as the item answer gives it.
	ProductTags          []string `json:"-"`
	Checksum             string   `json:"-"`
	VATCategoryCode      string   `json:"-"`
	VATPercentage        int      `json:"-"`
	VATPercentageDecimal string   `json:"-"`
}

// OptionGroup is one set of choices on a dish.
type OptionGroup struct {
	ID      string `json:"id"` // what a basket line carries
	Name    string `json:"name"`
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	MaxEach int    `json:"max_each"` // how often one option may be taken
	Free    int    `json:"free"`     // how many picks cost nothing
	// Requires holds option ids of other groups; when not empty, the group applies only if one of them is chosen.
	Requires []string     `json:"requires,omitempty"`
	Standard string       `json:"standard,omitempty"` // the option Wolt preselects, or ""
	Options  []DishOption `json:"options"`
}

// DishOption is one thing that can be picked in a group. Price is for one of it.
type DishOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Price Money  `json:"price"`
	// Deposit is the part of Price that is a deposit, in minor units.
	Deposit int64 `json:"deposit,omitempty"`
}

// Substitution is a replacement Wolt offers for a line that is out of stock.
type Substitution struct {
	ItemID string `json:"item_id"`
	Name   string `json:"name"`
	Price  Money  `json:"price"`
}
