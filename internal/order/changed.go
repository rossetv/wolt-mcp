package order

import (
	"encoding/json"
	"strings"

	"github.com/rossetv/wolt-mcp/internal/shop"
	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// ChangedLine is a basket line whose options or price no longer hold against today's item. Name and the
// names in Check are Wolt's text.
type ChangedLine struct {
	LineID, Name string
	Check        shop.LineCheck
}

// LinesChanged refuses an order until the lines it names are put right in the basket.
type LinesChanged struct{ Lines []ChangedLine }

func (e *LinesChanged) Error() string {
	lines := make([]string, len(e.Lines))
	for i, l := range e.Lines {
		lines[i] = l.LineID + " (" + string(l.Check.State) + ")"
	}
	return "order: dishes in the basket have changed since they were added: " + strings.Join(lines, ", ")
}

// changedLines is the *LinesChanged for the lines that today's items no longer bear out, or nil. A line whose
// item the store no longer lists is left to the refusal for that.
func changedLines(lines []wolt.BasketItem, items []wolt.Item) error {
	byID := make(map[string]wolt.Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	var changed []ChangedLine
	for _, l := range lines {
		it, listed := byID[l.ID]
		chosen, err := wolt.ParseChoices(l.Options)
		// Goods by weight with nothing chosen are priced by the weight, not by their options.
		if !listed || l.Weighted != nil && err == nil && len(chosen) == 0 {
			continue
		}
		if check := shop.CheckLine(l, it); check.State != shop.LineFine {
			changed = append(changed, ChangedLine{shop.LineID(l.ID, l.Options), l.Name, check})
		}
	}
	if changed == nil {
		return nil
	}
	return &LinesChanged{changed}
}

// comparableOptions is the same for the same choices however Wolt writes them; options that cannot be read
// are only the same when written alike.
func comparableOptions(raw json.RawMessage) string {
	chosen, err := wolt.ParseChoices(raw)
	if err != nil {
		return "unread:" + string(raw)
	}
	return chosen.Key()
}
