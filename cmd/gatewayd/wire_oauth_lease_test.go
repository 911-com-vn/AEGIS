package main

import (
	"testing"

	"github.com/aegis/aegis/internal/router"
	"github.com/redis/go-redis/v9"
)

func TestParseOAuthRedisOptions(t *testing.T) {
	opt, err := parseOAuthRedisOptions("redis://:super-secret-pw@127.0.0.1:6379/1")
	if err != nil {
		t.Fatalf("parse redis:// URL failed: %v", err)
	}
	if opt.Addr != "127.0.0.1:6379" || opt.Password != "super-secret-pw" || opt.DB != 1 {
		t.Fatalf("unexpected parsed options: addr=%q pw=%q db=%d", opt.Addr, opt.Password, opt.DB)
	}

	tlsOpt, err := parseOAuthRedisOptions("rediss://alice:topsecret@redis.internal:6380/2")
	if err != nil {
		t.Fatalf("parse rediss:// URL failed: %v", err)
	}
	if tlsOpt.Addr != "redis.internal:6380" || tlsOpt.Username != "alice" || tlsOpt.Password != "topsecret" || tlsOpt.DB != 2 || tlsOpt.TLSConfig == nil {
		t.Fatalf("unexpected TLS options: %+v", tlsOpt)
	}

	bare, err := parseOAuthRedisOptions("127.0.0.1:6379")
	if err != nil {
		t.Fatalf("parse bare host:port failed: %v", err)
	}
	if bare.Addr != "127.0.0.1:6379" || bare.DB != 0 {
		t.Fatalf("unexpected bare options: %+v", bare)
	}

	if _, err := parseOAuthRedisOptions("redis://[invalid"); err == nil {
		t.Fatal("expected error for malformed redis URL")
	}
}

func TestInitD1SecurityWiringParsesRedisURLInAEGISRedisAddr(t *testing.T) {
	t.Setenv("AEGIS_FILE_SCAN_URL", "")
	t.Setenv("AEGIS_REDIS_URL", "")
	t.Setenv("AEGIS_REDIS_ADDR", "redis://:super-secret-pw@127.0.0.1:6379/1")

	locker := initD1SecurityWiring()
	rl, ok := locker.(*router.RedisRefreshLocker)
	if !ok || rl == nil || rl.Client == nil {
		t.Fatalf("expected *router.RedisRefreshLocker, got %T", locker)
	}
	client, ok := rl.Client.(*redis.Client)
	if !ok {
		t.Fatalf("expected *redis.Client, got %T", rl.Client)
	}
	defer func() { _ = client.Close() }()
	opts := client.Options()
	if opts.Addr != "127.0.0.1:6379" || opts.Password != "super-secret-pw" || opts.DB != 1 {
		t.Fatalf("AEGIS_REDIS_ADDR URL was not parsed: addr=%q pw=%q db=%d", opts.Addr, opts.Password, opts.DB)
	}
}
