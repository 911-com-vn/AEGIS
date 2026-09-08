package approval

import (
    "context"
    "testing"
    "time"
)

func TestIdempotencyStoreRoundTrip(t *testing.T) {
    s := NewInMemoryStore(1 * time.Hour)
    ctx := context.Background()
    if err := s.Put(ctx, "key1", []byte("response-body"), 200); err != nil {
        t.Fatalf("Put: %v", err)
    }
    body, status, ok := s.Get(ctx, "key1")
    if !ok {
        t.Fatal("Get: not found")
    }
    if string(body) != "response-body" {
        t.Errorf("body: got %q", body)
    }
    if status != 200 {
        t.Errorf("status: got %d", status)
    }
}

func TestIdempotencyStoreMiss(t *testing.T) {
    s := NewInMemoryStore(1 * time.Hour)
    _, _, ok := s.Get(context.Background(), "missing")
    if ok {
        t.Error("Get missing: expected !ok")
    }
}

func TestIdempotencyStoreTTLExpiry(t *testing.T) {
    s := NewInMemoryStore(50 * time.Millisecond)
    ctx := context.Background()
    _ = s.Put(ctx, "key1", []byte("body"), 200)
    time.Sleep(80 * time.Millisecond)
    _, _, ok := s.Get(ctx, "key1")
    if ok {
        t.Error("Get expired: expected !ok")
    }
}

func TestRedisStoreNoDSN(t *testing.T) {
    _, err := NewRedisStore("", 1*time.Hour)
    if err == nil {
        t.Error("expected error when no Redis DSN")
    }
}
