package accounts

import (
	"regexp"
	"strings"
	"time"

	"github.com/rossetv/wolt-mcp/internal/wolt"
)

// Browser is what a person's own browser said of itself.
type Browser struct {
	UserAgent      string    `json:"user_agent"`
	Language       string    `json:"language,omitempty"`
	ScreenWidth    int       `json:"screen_width"`
	ScreenHeight   int       `json:"screen_height"`
	ColorDepth     int       `json:"color_depth"` //nolint:misspell // as the browser and Wolt spell it
	TimeZoneOffset int       `json:"time_zone_offset"`
	Brands         string    `json:"brands,omitempty"`
	Mobile         string    `json:"mobile,omitempty"`
	Platform       string    `json:"platform,omitempty"`
	RecordedAt     time.Time `json:"recorded_at"`
}

// PastedDevice is a device id the person took from their own browser.
type PastedDevice struct {
	ID      string    `json:"id"`
	SavedAt time.Time `json:"saved_at"`
}

var browserLanguage = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,2}$`)

// CleanBrowser is the check every recorded browser passes before it is saved: it drops what cannot be
// sent on. It is not ok when the user agent is not a browser's, and then nothing is to be recorded.
func CleanBrowser(b Browser) (Browser, bool) {
	if !strings.HasPrefix(b.UserAgent, "Mozilla/5.0 ") || !wolt.ValidHeaderText(b.UserAgent, 512) {
		return Browser{}, false
	}
	if !browserLanguage.MatchString(b.Language) {
		b.Language = ""
	}
	within := func(v, low, high int) bool { return low <= v && v <= high }
	// The four come from one script, so one that is off means none of them can be trusted.
	if !within(b.ScreenWidth, 1, 16384) || !within(b.ScreenHeight, 1, 16384) || !within(b.ColorDepth, 1, 64) ||
		!within(b.TimeZoneOffset, -840, 840) {
		std := wolt.Standard(time.Now()).Browser
		b.ScreenWidth, b.ScreenHeight = std.ScreenWidth, std.ScreenHeight
		b.ColorDepth, b.TimeZoneOffset = std.ColorDepth, std.TimeZoneOffset
	}
	if !wolt.ValidHeaderText(b.Brands, 256) || !wolt.ValidHeaderText(b.Mobile, 256) || !wolt.ValidHeaderText(b.Platform, 256) {
		b.Brands, b.Mobile, b.Platform = "", "", ""
	}
	return b, true
}
