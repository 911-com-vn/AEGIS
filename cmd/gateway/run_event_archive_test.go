package gateway

import (
	"slices"
	"testing"

	"github.com/aegis/aegis/internal/stream"
)

func TestRunEventsReachTheArchive(t *testing.T) {
	c := &NatsConsumer{hub: stream.NewHub()}
	var got []string
	SetRunEventArchive(func(runID, eventID, typ string, _ int64, _ []byte) { got = append(got, runID+" "+eventID+" "+typ) })
	defer SetRunEventArchive(nil)
	c.publishToHub([]byte(`{"event_id":"e1","run_id":"run_1","seq":1,"type":"stdout","line":"x"}`))
	c.publishToHub([]byte(`{"event_id":"e1","run_id":"run_1","seq":1,"type":"stdout","line":"x"}`))
	c.publishToHub([]byte(`{"run_id":"run_1","prompt":"a dispatch, with its credentials"}`))
	if want := []string{"run_1 e1 stdout"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}
