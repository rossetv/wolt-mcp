package order

import (
	"strings"

	"github.com/rossetv/wolt-mcp/internal/shop"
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
