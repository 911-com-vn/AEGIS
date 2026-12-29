package main

import (
	"log"
	"os"
	"strings"

	"github.com/aegis/aegis/internal/router"
	"github.com/redis/go-redis/v9"
)

// initD1SecurityWiring configures Wave D1 opt-in adapters:
//   - DF-15: Redis-backed heartbeat RefreshLocker for OAuth proxy refreshes
//   - DF-18: HTTP malware file scanner (AEGIS_FILE_SCAN_URL)
func initD1SecurityWiring() router.RefreshLocker {
	if scanURL := strings.TrimSpace(os.Getenv("AEGIS_FILE_SCAN_URL")); scanURL != "" {
		router.SetFileScanner(router.NewHTTPFileScanner(scanURL, os.Getenv("AEGIS_FILE_SCAN_API_KEY")))
		log.Printf("gatewayd: DF-18 file scanner enabled (%s)", scanURL)
	}
	if redisURL := strings.TrimSpace(os.Getenv("AEGIS_REDIS_URL")); redisURL != "" {
		if opt, err := redis.ParseURL(redisURL); err == nil {
			client := redis.NewClient(opt)
			return &router.RedisRefreshLocker{Client: client}
		} else {
			log.Printf("gatewayd: DF-15 invalid AEGIS_REDIS_URL, falling back to in-memory refresh locker: %v", err)
		}
	}
	if redisAddr := strings.TrimSpace(os.Getenv("AEGIS_REDIS_ADDR")); redisAddr != "" {
		client := redis.NewClient(&redis.Options{Addr: redisAddr})
		return &router.RedisRefreshLocker{Client: client}
	}
	return router.NewMemoryRefreshLocker()
}
