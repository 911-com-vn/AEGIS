package main

import (
	"errors"
	"log"
	"os"
	"strings"

	"github.com/aegis/aegis/internal/router"
	"github.com/redis/go-redis/v9"
)

// parseOAuthRedisOptions parses either a full Redis URL (redis://, rediss://,
// unix://) or a bare "host:port" address into go-redis Options.
func parseOAuthRedisOptions(raw string) (*redis.Options, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty redis address")
	}
	if strings.Contains(raw, "://") {
		return redis.ParseURL(raw)
	}
	return &redis.Options{Addr: raw}, nil
}

// initD1SecurityWiring configures Wave D1 opt-in adapters:
//   - DF-15: Redis-backed heartbeat RefreshLocker for OAuth proxy refreshes
//   - DF-18: HTTP malware file scanner (AEGIS_FILE_SCAN_URL)
func initD1SecurityWiring() router.RefreshLocker {
	if scanURL := strings.TrimSpace(os.Getenv("AEGIS_FILE_SCAN_URL")); scanURL != "" {
		router.SetFileScanner(router.NewHTTPFileScanner(scanURL, os.Getenv("AEGIS_FILE_SCAN_API_KEY")))
		log.Printf("gatewayd: DF-18 file scanner enabled (%s)", redactAddrURL(scanURL))
	}
	for _, envName := range []string{"AEGIS_REDIS_URL", "AEGIS_REDIS_ADDR"} {
		raw := strings.TrimSpace(os.Getenv(envName))
		if raw == "" {
			continue
		}
		opt, err := parseOAuthRedisOptions(raw)
		if err != nil {
			log.Printf("gatewayd: DF-15 invalid %s (%s), falling back to in-memory refresh locker", envName, redactAddrURL(raw))
			continue
		}
		client := redis.NewClient(opt)
		return &router.RedisRefreshLocker{Client: client}
	}
	return router.NewMemoryRefreshLocker()
}
