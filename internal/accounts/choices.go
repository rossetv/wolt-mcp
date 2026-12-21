package accounts

import (
	"context"
	"errors"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

var (
	// ErrNoSuchChoice means the address or card is not in the person's current list at Wolt.
	ErrNoSuchChoice = errors.New("accounts: that choice is not in the person's list at Wolt")
	// ErrNeedBasket means cards cannot be listed until the person has a basket to name a store.
	ErrNeedBasket = errors.New("accounts: add a basket to change the card")
)

// AddressChoices are the saved addresses and which one is chosen (empty when none is).
type AddressChoices struct {
	Addresses []wolt.Address
	ChosenID  string
}

// CardChoices are the saved cards. Without a basket there is no store to ask about, so Cards is empty,
// NeedsBasket is set and only the chosen card is known.
type CardChoices struct {
	Cards       []wolt.Card
	ChosenID    string // empty when none is chosen
	ChosenLabel string
	// UsingDefault is set when no card is chosen: Wolt's default card is what is used.
	UsingDefault bool
	NeedsBasket  bool
}

// Addresses lists the person's saved addresses.
func (s *Sessions) Addresses(ctx context.Context, id string) (AddressChoices, error) {
	var out AddressChoices
	err := s.WithSession(ctx, id, func(ctx context.Context, tok string) error {
		a, err := s.wolt.DeliveryInfo(ctx, tok)
		out.Addresses = a
		return err
	})
	if err != nil {
		return AddressChoices{}, err
	}
	rec, err := s.store.Get(id)
	if err != nil {
		return AddressChoices{}, err
	}
	out.ChosenID = rec.Settings.AddressID
	return out, nil
}

// ChooseAddress saves one of the person's current addresses as the delivery address.
func (s *Sessions) ChooseAddress(ctx context.Context, id, addressID string) error {
	c, err := s.Addresses(ctx, id)
	if err != nil {
		return err
	}
	for _, a := range c.Addresses {
		if a.ID == addressID {
			return s.store.Update(id, func(r *Record) error {
				r.Settings.AddressID, r.Settings.AddressName = a.ID, a.Name
				return nil
			})
		}
	}
	return ErrNoSuchChoice
}

// Cards lists the person's saved cards, asking Wolt about the store of their newest basket.
func (s *Sessions) Cards(ctx context.Context, id string) (CardChoices, error) {
	var out CardChoices
	err := s.WithSession(ctx, id, func(ctx context.Context, tok string) error {
		out = CardChoices{}
		baskets, err := s.wolt.Baskets(ctx, tok)
		if err != nil {
			return err
		}
		b, ok := newest(baskets)
		if !ok {
			out.NeedsBasket = true
			return nil
		}
		out.Cards, err = s.wolt.PaymentMethods(ctx, tok, b.VenueID, b.Country)
		return err
	})
	if err != nil {
		return CardChoices{}, err
	}
	rec, err := s.store.Get(id)
	if err != nil {
		return CardChoices{}, err
	}
	out.ChosenID, out.ChosenLabel = rec.Settings.CardID, rec.Settings.CardLabel
	out.UsingDefault = out.ChosenID == ""
	return out, nil
}

// ChooseCard saves one of the person's enabled cards. An empty cardID goes back to Wolt's default card.
func (s *Sessions) ChooseCard(ctx context.Context, id, cardID string) error {
	if cardID == "" {
		return s.store.Update(id, func(r *Record) error {
			r.Settings.CardID, r.Settings.CardLabel = "", ""
			return nil
		})
	}
	c, err := s.Cards(ctx, id)
	if err != nil {
		return err
	}
	if c.NeedsBasket {
		return ErrNeedBasket
	}
	for _, card := range c.Cards {
		if card.ID == cardID && card.Enabled {
			return s.store.Update(id, func(r *Record) error {
				r.Settings.CardID, r.Settings.CardLabel = card.ID, card.Label()
				return nil
			})
		}
	}
	return ErrNoSuchChoice
}

func newest(bs []wolt.Basket) (wolt.Basket, bool) {
	var best wolt.Basket
	for i, b := range bs {
		if i == 0 || b.Updated > best.Updated {
			best = b
		}
	}
	return best, len(bs) > 0
}
