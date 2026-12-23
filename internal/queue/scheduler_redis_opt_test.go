package queue

import (
	"testing"

	"github.com/hibiken/asynq"
)

func TestParseRedisConnOpt(t *testing.T) {
	t.Run("host_port", func(t *testing.T) {
		opt, err := ParseRedisConnOpt("127.0.0.1:6379")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		rc, ok := opt.(asynq.RedisClientOpt)
		if !ok || rc.Addr != "127.0.0.1:6379" {
			t.Fatalf("got %#v, want RedisClientOpt{Addr: 127.0.0.1:6379}", opt)
		}
	})

	t.Run("redis_uri_with_password", func(t *testing.T) {
		opt, err := ParseRedisConnOpt("redis://:s3cret@127.0.0.1:6379/2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		rc, ok := opt.(asynq.RedisClientOpt)
		if !ok {
			t.Fatalf("got %T, want asynq.RedisClientOpt", opt)
		}
		if rc.Addr != "127.0.0.1:6379" || rc.Password != "s3cret" || rc.DB != 2 {
			t.Fatalf("parsed mismatch: Addr=%q Password=%q DB=%d", rc.Addr, rc.Password, rc.DB)
		}
		sched, err := New("redis://:s3cret@127.0.0.1:6379/2")
		if err != nil {
			t.Fatalf("New with URI failed: %v", err)
		}
		_ = sched.client.Close()
	})

	t.Run("empty_or_invalid_uri", func(t *testing.T) {
		if _, err := ParseRedisConnOpt(""); err == nil {
			t.Fatal("expected error for empty address")
		}
		if _, err := ParseRedisConnOpt("http://127.0.0.1:6379"); err == nil {
			t.Fatal("expected error for unsupported scheme")
		}
	})
}
