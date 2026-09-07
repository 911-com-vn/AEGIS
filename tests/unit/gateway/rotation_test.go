package gateway

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
)

type rotatingThing struct {
	counter int
}

func (r *rotatingThing) Refresh() error {
	r.counter++
	return nil
}

func TestPeriodicRefreshCalls(t *testing.T) {
	r := &rotatingThing{}
	auth.StartPeriodicRefresh(r.Refresh, 50*time.Millisecond, t.Context())
	time.Sleep(180 * time.Millisecond)
	auth.StopPeriodicRefresh()
	if r.counter < 2 {
		t.Errorf("expected at least 2 refreshes, got %d", r.counter)
	}
}
