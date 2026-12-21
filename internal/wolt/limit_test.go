package wolt

import (
	"context"
	"testing"
	"time"
)

func TestLimiterBurstThenPaces(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	l := NewLimiter(2, 2, func() time.Time { return now })
	if l.reserve() != 0 || l.reserve() != 0 {
		t.Fatal("the burst should pass at once")
	}
	if d := l.reserve(); d != 500*time.Millisecond {
		t.Fatalf("third call waits %v, want 500ms", d)
	}
	now = now.Add(10 * time.Second)
	if l.reserve() != 0 {
		t.Fatal("tokens should refill with time")
	}
}

func TestLimiterWaitHonoursContext(t *testing.T) {
	l := NewLimiter(0.001, 1, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	if err := l.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := l.Wait(ctx); err == nil {
		t.Fatal("a cancelled wait should fail")
	}
}
