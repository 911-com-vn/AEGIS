package automation

import "testing"

// AEGIS_REDIS_ADDR means "host:port" everywhere else in AEGIS (asynq's
// RedisClientOpt.Addr, the budget cycle detector's redis.Options.Addr, and
// the test constant "127.0.0.1:16379"). The occurrence locker used to
// require a redis:// URL instead, so it rejected the canonical form and the
// gateway silently ran automations without the cross-process lock.
func TestRedisOptionsAcceptsHostPort(t *testing.T) {
	opts, err := redisOptions("127.0.0.1:6379")
	if err != nil {
		t.Fatalf("host:port must be accepted: %v", err)
	}
	if opts.Addr != "127.0.0.1:6379" {
		t.Fatalf("Addr = %q, want 127.0.0.1:6379", opts.Addr)
	}
}

func TestRedisOptionsAcceptsHostPortWithDefaultPortForm(t *testing.T) {
	opts, err := redisOptions("localhost:6379")
	if err != nil {
		t.Fatalf("localhost:6379 must be accepted: %v", err)
	}
	if opts.Addr != "localhost:6379" {
		t.Fatalf("Addr = %q, want localhost:6379", opts.Addr)
	}
}

// A URL is still accepted, because it is the only form that can carry the
// password a deployment's Redis may require.
func TestRedisOptionsAcceptsURLWithCredentials(t *testing.T) {
	opts, err := redisOptions("redis://alice:s3cret@redis.internal:6380/2")
	if err != nil {
		t.Fatalf("redis:// URL must be accepted: %v", err)
	}
	if opts.Addr != "redis.internal:6380" {
		t.Fatalf("Addr = %q, want redis.internal:6380", opts.Addr)
	}
	if opts.Username != "alice" || opts.Password != "s3cret" {
		t.Fatalf("credentials not carried: user=%q pass=%q", opts.Username, opts.Password)
	}
	if opts.DB != 2 {
		t.Fatalf("DB = %d, want 2", opts.DB)
	}
}

// An empty address must be loud, not a silent localhost:6379 default that
// would quietly point the lock at the wrong Redis.
func TestRedisOptionsRejectsEmpty(t *testing.T) {
	if _, err := redisOptions(""); err == nil {
		t.Fatal("empty address must be an error")
	}
}
