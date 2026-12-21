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
	NeedsOptions  bool   `json:"needs_options,omitempty"`
	ImageURL      string `json:"image_url,omitempty"`
	Restricted    bool   `json:"restricted,omitempty"` // alcohol or an age restriction

	// What the checkout preview carries for the line, as Wolt gave it.
	CategoryIDs     []string        `json:"-"`
	AlcoholPermille int             `json:"-"`
	Restrictions    json.RawMessage `json:"-"`
}

// Substitution is a replacement Wolt offers for a line that is out of stock.
type Substitution struct {
	ItemID string `json:"item_id"`
	Name   string `json:"name"`
	Price  Money  `json:"price"`
}

// BasketLine is one line of a basket.
type BasketLine struct {
	ItemID        string         `json:"item_id"`
	Name          string         `json:"name"`
	Count         int            `json:"count"`
	Price         Money          `json:"price"`
	Available     bool           `json:"available"`
	ByWeight      bool           `json:"by_weight,omitempty"`
	GramsPerStep  int            `json:"grams_per_step,omitempty"`
	PricePerKg    *Money         `json:"price_per_kg,omitempty"`
	Substitutions []Substitution `json:"substitutions,omitempty"`
}
