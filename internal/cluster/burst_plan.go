package cluster

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"
)

// BurstOpPlan describes the auto-calculated execution strategy for spawning,
// reaping, or draining N cloud burst machines (from 1 up to 1,000+).
type BurstOpPlan struct {
	Count        int           `json:"count"`
	Tier         string        `json:"tier"` // "single" | "small" | "medium" | "large"
	Workers      int           `json:"workers"`
	BatchSize    int           `json:"batch_size"`
	PaceInterval time.Duration `json:"pace_interval_ns"`
	PaceMS       int64         `json:"pace_ms"`
	MaxRetries   int           `json:"max_retries"`
}

// ComputeBurstOpPlan automatically selects optimal worker concurrency, wave
// batch size, pacing interval, and retry budget based on the target machine
// count N. This avoids sequential timeouts at N=10..1000 while preventing
// HTTP 429 rate-limit storms and socket exhaustion at N=100..1000+.
func ComputeBurstOpPlan(count int) BurstOpPlan {
	switch {
	case count <= 0:
		return BurstOpPlan{Count: 0, Tier: "none"}
	case count == 1:
		return BurstOpPlan{
			Count:      1,
			Tier:       "single",
			Workers:    1,
			BatchSize:  1,
			MaxRetries: 2,
		}
	case count <= 10:
		workers := count
		if workers > 8 {
			workers = 8
		}
		return BurstOpPlan{
			Count:      count,
			Tier:       "small",
			Workers:    workers,
			BatchSize:  count,
			MaxRetries: 2,
		}
	case count <= 100:
		return BurstOpPlan{
			Count:        count,
			Tier:         "medium",
			Workers:      16,
			BatchSize:    25,
			PaceInterval: 60 * time.Millisecond,
			PaceMS:       60,
			MaxRetries:   3,
		}
	default:
		// 101..1000+ machines: hard cap 24 concurrent in-flight API requests,
		// 50-machine waves, steady 80ms pacing + cooperative AIMD backoff on 429.
		return BurstOpPlan{
			Count:        count,
			Tier:         "large",
			Workers:      24,
			BatchSize:    50,
			PaceInterval: 80 * time.Millisecond,
			PaceMS:       80,
			MaxRetries:   4,
		}
	}
}

// ComputeScaleUpWave automatically computes how many cloud burst machines to
// spawn in a single evaluation tick given queue demand, per-machine slot
// capacity, current active burst count, and maxMachines ceiling.
//
// Progressive wave sizing scales smoothly from 1 to 1,000+ machines without
// either starving sudden bursts (old fixed cap=2) or over-provisioning on
// transient spikes:
//   - needed <= 4:   spawn all needed immediately (1 wave)
//   - 5..20:         up to 10 per tick
//   - 21..100:       up to 25 per tick
//   - > 100:         up to 50 per tick
func ComputeScaleUpWave(queueDepth, slotsPerMachine, activeCount, maxMachines int) int {
	if queueDepth <= 0 || maxMachines <= 0 {
		return 0
	}
	room := maxMachines - activeCount
	if room <= 0 {
		return 0
	}
	if slotsPerMachine <= 0 {
		slotsPerMachine = 4
	}
	needed := (queueDepth + slotsPerMachine - 1) / slotsPerMachine
	if needed > room {
		needed = room
	}
	switch {
	case needed <= 4:
		return needed
	case needed <= 20:
		if needed > 10 {
			return 10
		}
		return needed
	case needed <= 100:
		if needed > 25 {
			return 25
		}
		return needed
	default:
		if needed > 50 {
			return 50
		}
		return needed
	}
}

// BurstRateLimitError marks a retryable provider rate-limit (429) or transient
// overload (502/503/504) response so RunBurstPool can cooperatively pace and
// retry without hammering the cloud API.
type BurstRateLimitError struct {
	StatusCode int
	RetryAfter time.Duration
	Msg        string
}

func (e *BurstRateLimitError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("burst provider HTTP %d (retry_after=%s): %s", e.StatusCode, e.RetryAfter, e.Msg)
	}
	return fmt.Sprintf("burst provider HTTP %d: %s", e.StatusCode, e.Msg)
}

// IsBurstRateLimitError unwraps err to check if it is a retryable rate-limit or
// transient provider error.
func IsBurstRateLimitError(err error) (*BurstRateLimitError, bool) {
	var rl *BurstRateLimitError
	if errors.As(err, &rl) {
		return rl, true
	}
	return nil, false
}

// BurstPoolResult holds the outcome of one item executed by RunBurstPool.
type BurstPoolResult[T any, R any] struct {
	Item     T
	Value    R
	Err      error
	Attempts int
}

// RunBurstPool executes fn across items using the auto-calculated BurstOpPlan:
// bounded worker pool, chunked waves, pacing interval, and cooperative AIMD
// backoff whenever any worker receives a BurstRateLimitError (HTTP 429/503).
func RunBurstPool[T any, R any](
	ctx context.Context,
	items []T,
	plan BurstOpPlan,
	fn func(context.Context, T) (R, error),
) []BurstPoolResult[T, R] {
	n := len(items)
	if n == 0 {
		return nil
	}
	if plan.Workers <= 0 {
		plan = ComputeBurstOpPlan(n)
	}
	if plan.Workers > n {
		plan.Workers = n
	}
	if plan.BatchSize <= 0 {
		plan.BatchSize = n
	}

	results := make([]BurstPoolResult[T, R], n)

	// Shared cooperative AIMD pacing delay (nanoseconds) across all workers.
	basePaceNs := plan.PaceInterval.Nanoseconds()
	var currentPaceNs atomic.Int64
	currentPaceNs.Store(basePaceNs)
	var lastThrottleNs atomic.Int64
	var consecutiveOK atomic.Int64
	const maxPaceNs = int64(2 * time.Second)
	const throttleWindowNs = int64(500 * time.Millisecond)

	// Shared dispatch pacer mutex so workers space requests evenly when pacing > 0.
	var paceMu sync.Mutex
	var nextSlot time.Time

	waitPace := func(ctx context.Context) error {
		pace := time.Duration(currentPaceNs.Load())
		if pace <= 0 {
			return nil
		}
		paceMu.Lock()
		now := time.Now()
		waitUntil := nextSlot
		if waitUntil.Before(now) {
			waitUntil = now
		}
		nextSlot = waitUntil.Add(pace)
		paceMu.Unlock()

		delay := time.Until(waitUntil)
		if delay <= 0 {
			return nil
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}

	onRateLimit := func(retryAfter time.Duration) {
		consecutiveOK.Store(0)
		// Deduplicate simultaneous 429s within the same 500ms window so a burst
		// of N workers hitting one rate-limit does not compound 2^N times.
		nowNs := time.Now().UnixNano()
		prevThrottle := lastThrottleNs.Load()
		if nowNs-prevThrottle < throttleWindowNs || !lastThrottleNs.CompareAndSwap(prevThrottle, nowNs) {
			return
		}
		// Multiplicative increase of shared pacing delay.
		prev := currentPaceNs.Load()
		next := prev * 2
		if next < int64(150*time.Millisecond) {
			next = int64(150 * time.Millisecond)
		}
		if retryAfter > 0 && retryAfter.Nanoseconds() > next {
			next = retryAfter.Nanoseconds()
		}
		if next > maxPaceNs {
			next = maxPaceNs
		}
		currentPaceNs.Store(next)
	}

	onSuccess := func() {
		if consecutiveOK.Add(1)%8 == 0 {
			// Gentle additive recovery back toward basePaceNs.
			prev := currentPaceNs.Load()
			if prev > basePaceNs {
				next := prev / 2
				if next < basePaceNs {
					next = basePaceNs
				}
				currentPaceNs.Store(next)
			}
		}
	}

	// Execute in waves of plan.BatchSize so 100..1000+ operations make steady
	// progress and allow AIMD pacing to settle between waves.
	for start := 0; start < n; start += plan.BatchSize {
		if ctx.Err() != nil {
			for i := start; i < n; i++ {
				results[i] = BurstPoolResult[T, R]{Item: items[i], Err: ctx.Err()}
			}
			break
		}
		end := start + plan.BatchSize
		if end > n {
			end = n
		}
		waveSize := end - start
		workers := plan.Workers
		if workers > waveSize {
			workers = waveSize
		}

		jobs := make(chan int, waveSize)
		for i := start; i < end; i++ {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					item := items[idx]
					var val R
					var err error
					attempts := 0
					for attempt := 0; attempt <= plan.MaxRetries; attempt++ {
						attempts = attempt + 1
						if perr := waitPace(ctx); perr != nil {
							err = perr
							break
						}
						val, err = fn(ctx, item)
						if err == nil {
							onSuccess()
							break
						}
						rl, isRL := IsBurstRateLimitError(err)
						if !isRL || attempt == plan.MaxRetries {
							break
						}
						onRateLimit(rl.RetryAfter)
						backoff := rl.RetryAfter
						if backoff <= 0 {
							backoff = time.Duration(250<<attempt) * time.Millisecond
						}
						// Add 0..25% jitter to prevent thundering herd retries.
						jitter := time.Duration(rand.Int64N(int64(backoff/4) + 1))
						timer := time.NewTimer(backoff + jitter)
						select {
						case <-ctx.Done():
							timer.Stop()
							err = ctx.Err()
							attempt = plan.MaxRetries // break outer retry loop
						case <-timer.C:
						}
					}
					results[idx] = BurstPoolResult[T, R]{
						Item:     item,
						Value:    val,
						Err:      err,
						Attempts: attempts,
					}
				}
			}()
		}
		wg.Wait()
	}

	return results
}
