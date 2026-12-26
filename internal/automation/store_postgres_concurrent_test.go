package automation

import (
	"os"
	"sync"
	"testing"
)

// The HTTP API, the scheduler and the outbox dispatcher share one store.
func TestPostgresStoreIsSafeForConcurrentUse(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	s, err := NewPostgresAutomationStore(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(t.Context())
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for range 20 {
		wg.Go(func() {
			for range 10 {
				if _, err := s.List(t.Context()); err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	if n := len(errs); n > 0 {
		t.Fatalf("%d of 200 calls failed, first: %v", n, <-errs)
	}
}
