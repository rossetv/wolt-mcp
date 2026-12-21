package mcp

import (
	"context"
	"errors"
	"fmt"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rossetv/wolt-mcp/internal/images"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

const (
	maxStores        = 8  // stores a search answers with
	maxSearches      = 25 // searches in one search_items call
	defaultPerSearch = 8
	maxPerSearch     = 20
	maxImages        = 6       // items in one get_item_images call
	maxImageBytes    = 1 << 20 // all pictures of one answer together
)

// pictures downloads and shrinks item pictures; tests swap them.
var (
	pictures                                                         = images.New(images.Options{})
	fetchPicture func(context.Context, string) (images.Image, error) = pictures.Fetch
	validPicture                                                     = images.ValidateURL
)

type findStoresIn struct {
	Query string `json:"query" jsonschema:"what to look for: a kind of store such as supermarket or pharmacy, or a store's name"`
}

type storeOut struct {
	Slug            string    `json:"store"` // the id other tools take
	Link            string    `json:"app_link"`
	Open            *bool     `json:"open_now,omitempty"`
	ClosesAt        string    `json:"closes_at,omitempty"`
	EstimateMinutes int       `json:"delivery_minutes,omitempty"`
	DeliveryFee     *Money    `json:"delivery_fee,omitempty"`
	Rating          float64   `json:"rating,omitempty"`
	Untrusted       Untrusted `json:"untrusted"`
}

type findStoresOut struct {
	Address string     `json:"address"`
	Stores  []storeOut `json:"stores"`
}

type searchItemsIn struct {
	Store    string   `json:"store" jsonschema:"the store id from find_stores"`
	Searches []string `json:"searches" jsonschema:"up to 25 things to look for, one search each"`
	Limit    int      `json:"limit,omitempty" jsonschema:"most items per search, default 8, at most 20"`
}

type itemOut struct {
	ID            string    `json:"id"`
	Price         Money     `json:"price"`
	PreviousPrice *Money    `json:"previous_price,omitempty"`
	UnitPrice     string    `json:"unit_price,omitempty"`
	InStock       bool      `json:"in_stock"`
	MaxQuantity   int       `json:"max_quantity,omitempty"`
	ByWeight      bool      `json:"sold_by_weight"`
	GramsPerStep  int       `json:"grams_per_step,omitempty"`
	PricePerKg    *Money    `json:"price_per_kg,omitempty"`
	NeedsOptions  bool      `json:"needs_options"`
	Restricted    bool      `json:"age_restricted"`
	HasImage      bool      `json:"has_image"`
	Untrusted     Untrusted `json:"untrusted"`
}

type searchOut struct {
	Search string    `json:"search"`
	Items  []itemOut `json:"items"`
}

type searchItemsOut struct {
	Store   string      `json:"store"`
	Results []searchOut `json:"results"`
}

type itemImagesIn struct {
	Store   string   `json:"store" jsonschema:"the store id from find_stores"`
	ItemIDs []string `json:"item_ids" jsonschema:"up to 6 item ids from search_items"`
}

type pictureOut struct {
	ID        string    `json:"id"`
	Shown     bool      `json:"shown"`          // the picture is attached to this answer
	Link      string    `json:"link,omitempty"` // opens the picture, for when the app does not show it
	Untrusted Untrusted `json:"untrusted"`
}

type itemImagesOut struct {
	Pictures []pictureOut `json:"pictures"`
	NotFound []string     `json:"not_found,omitempty"`
}

func registerCatalog(r *registry) {
	readTool(r, "find_stores", "Find Wolt stores that deliver to the person's chosen address, by kind or name. "+
		"Gives each store's id, whether it is open, delivery time and fee, rating and a link that opens it in the Wolt app.",
		findStores)
	readTool(r, "search_items", "Search one store for several items at once (a whole shopping list, up to 25 searches). "+
		"Gives each item's id, price, previous price, price per kg or litre, stock, most you can buy, whether it is sold by weight and whether it needs options chosen.",
		searchItems)
	registerItemImages(r)
}

// address is where deliveries go: the chosen saved address, else the first saved one.
func address(ctx context.Context, c *Call) (wolt.Address, error) {
	ch, err := c.d.Accounts.Addresses(ctx, c.ID)
	if err != nil {
		return wolt.Address{}, err
	}
	for _, a := range ch.Addresses {
		if a.ID == ch.ChosenID {
			return a, nil
		}
	}
	if len(ch.Addresses) > 0 {
		return ch.Addresses[0], nil
	}
	return wolt.Address{}, refuse("No delivery address is saved on the Wolt account. Ask the person to add one in Wolt and choose it at %s.", c.d.Site)
}

func findStores(ctx context.Context, c *Call, in findStoresIn) (any, string, error) {
	addr, err := address(ctx, c)
	if err != nil {
		return nil, "", err
	}
	out := findStoresOut{Address: shortened(addr.Name), Stores: []storeOut{}}
	err = c.Session(ctx, func(ctx context.Context, tok string) error {
		found, err := c.d.Wolt.SearchStores(ctx, tok, shortened(in.Query), addr.Lat, addr.Lon)
		if err != nil {
			return err
		}
		for _, s := range found {
			if !s.Delivers || len(out.Stores) == maxStores {
				continue
			}
			o := storeOut{Slug: s.Slug, Link: storeLink(c.d.Language, s), EstimateMinutes: s.EstimateMinutes,
				Rating: s.Rating, Untrusted: Untrusted{Name: shortened(s.Name)}}
			// A store whose details cannot be read is still listed, without them.
			if v, err := c.d.Wolt.VenueDynamic(ctx, tok, s.Slug, addr.Lat, addr.Lon); err == nil {
				o.Open, o.ClosesAt = &v.Open, v.ClosesAt
				if v.EstimateMinutes > 0 {
					o.EstimateMinutes = v.EstimateMinutes
				}
				if fee, err := money(v.DeliveryFee); err == nil {
					o.DeliveryFee = &fee
				}
			} else if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return err
			}
			out.Stores = append(out.Stores, o)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(out.Stores) == 0 {
		return out, "No store that delivers to " + out.Address + " matched.", nil
	}
	return out, fmt.Sprintf("%d stores deliver to %s.", len(out.Stores), out.Address), nil
}

// currency reads the store's currency for the delivery address.
func currency(ctx context.Context, c *Call, tok, slug string, addr wolt.Address) (string, error) {
	v, err := c.d.Wolt.VenueDynamic(ctx, tok, slug, addr.Lat, addr.Lon)
	if err != nil {
		return "", err
	}
	return v.Currency, nil
}

func searchItems(ctx context.Context, c *Call, in searchItemsIn) (any, string, error) {
	if err := wolt.CheckSlug(in.Store); err != nil {
		return nil, "", err
	}
	if len(in.Searches) == 0 || len(in.Searches) > maxSearches {
		return nil, "", refuse("Give between 1 and %d searches.", maxSearches)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultPerSearch
	}
	limit = min(limit, maxPerSearch)
	addr, err := address(ctx, c)
	if err != nil {
		return nil, "", err
	}
	out := searchItemsOut{Store: in.Store, Results: []searchOut{}}
	err = c.Session(ctx, func(ctx context.Context, tok string) error {
		cur, err := currency(ctx, c, tok, in.Store, addr)
		if err != nil {
			return err
		}
		for _, q := range in.Searches {
			found, err := c.d.Wolt.SearchItems(ctx, tok, in.Store, cur, shortened(q))
			if err != nil {
				return err
			}
			res := searchOut{Search: shortened(q), Items: []itemOut{}}
			for _, it := range found[:min(len(found), limit)] {
				o, err := itemView(it)
				if err != nil {
					return err
				}
				res.Items = append(res.Items, o)
			}
			out.Results = append(out.Results, res)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	n := 0
	for _, r := range out.Results {
		n += len(r.Items)
	}
	return out, fmt.Sprintf("%d items found for %d searches.", n, len(out.Results)), nil
}

func itemView(it wolt.Item) (itemOut, error) {
	price, err := money(it.Price)
	if err != nil {
		return itemOut{}, err
	}
	o := itemOut{ID: it.ID, Price: price, UnitPrice: it.UnitPrice, InStock: it.InStock, MaxQuantity: it.MaxQuantity,
		ByWeight: it.ByWeight, GramsPerStep: it.GramsPerStep, NeedsOptions: it.NeedsOptions, Restricted: it.Restricted,
		HasImage: it.ImageURL != "", Untrusted: Untrusted{Name: shortened(it.Name)}}
	for _, p := range []struct {
		from *wolt.Money
		to   **Money
	}{{it.OriginalPrice, &o.PreviousPrice}, {it.PricePerKg, &o.PricePerKg}} {
		if p.from == nil {
			continue
		}
		m, err := money(*p.from)
		if err != nil {
			return itemOut{}, err
		}
		*p.to = &m
	}
	return o, nil
}

// registerItemImages adds get_item_images by hand: its answer carries pictures, which readTool's does not.
func registerItemImages(r *registry) {
	no := false
	d := r.d
	sdk.AddTool(r.s, &sdk.Tool{
		Name: "get_item_images",
		Description: "Show pictures of up to 6 items of one store, by item id. Each comes with a link to the picture, " +
			"for apps that do not show images in the answer.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &no, OpenWorldHint: &no},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in itemImagesIn) (*sdk.CallToolResult, any, error) {
		id, ok := ctx.Value(callerKey{}).(string)
		if !ok {
			return answer(problemText(errors.New("no caller"), d.Site), nil, true), nil, nil
		}
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		out, shots, err := itemImages(ctx, &Call{ID: id, d: d}, in)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				err = errTimeout
			}
			text := problemText(err, d.Site)
			return answer(text, map[string]string{"error": text}, true), nil, nil
		}
		said := fmt.Sprintf("%d of %d pictures are attached; every picture also has a link.", len(shots), len(out.Pictures))
		res := answer(said, out, false)
		for _, s := range shots {
			res.Content = append(res.Content, &sdk.ImageContent{Data: s.Data, MIMEType: s.MIMEType})
		}
		return res, out, nil
	})
}

func itemImages(ctx context.Context, c *Call, in itemImagesIn) (itemImagesOut, []images.Image, error) {
	if err := wolt.CheckSlug(in.Store); err != nil {
		return itemImagesOut{}, nil, err
	}
	if len(in.ItemIDs) == 0 || len(in.ItemIDs) > maxImages {
		return itemImagesOut{}, nil, refuse("Give between 1 and %d item ids.", maxImages)
	}
	for _, id := range in.ItemIDs {
		if err := wolt.CheckID(id); err != nil {
			return itemImagesOut{}, nil, err
		}
	}
	addr, err := address(ctx, c)
	if err != nil {
		return itemImagesOut{}, nil, err
	}
	out := itemImagesOut{Pictures: []pictureOut{}}
	var shots []images.Image
	err = c.Session(ctx, func(ctx context.Context, tok string) error {
		cur, err := currency(ctx, c, tok, in.Store, addr)
		if err != nil {
			return err
		}
		items, err := c.d.Wolt.ItemsByID(ctx, tok, in.Store, cur, in.ItemIDs)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		total := 0
		for _, it := range items {
			seen[it.ID] = true
			p := pictureOut{ID: it.ID, Untrusted: Untrusted{Name: shortened(it.Name)}}
			if validPicture(it.ImageURL) == nil {
				p.Link = it.ImageURL
				// One picture at a time, and none once the answer is full, so little is ever held in memory.
				if total < maxImageBytes {
					img, err := fetchPicture(ctx, it.ImageURL)
					if err != nil && ctx.Err() != nil {
						return ctx.Err()
					}
					if err == nil && total+len(img.Data) <= maxImageBytes {
						total += len(img.Data)
						shots = append(shots, img)
						p.Shown = true
					}
				}
			}
			out.Pictures = append(out.Pictures, p)
		}
		for _, id := range in.ItemIDs {
			if !seen[id] {
				out.NotFound = append(out.NotFound, id)
			}
		}
		return nil
	})
	return out, shots, err
}
