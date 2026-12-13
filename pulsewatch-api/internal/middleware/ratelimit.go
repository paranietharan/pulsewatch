package middleware

import (
	"net/http"
	"sync"
	"time"
)

const defaultMaxRateLimitEntries = 10000

type clientRecord struct {
	tokens     float64
	lastUpdate time.Time
}

// RateLimiter implements a bounded, thread-safe token bucket rate limiter per client IP.
type RateLimiter struct {
	mu         sync.Mutex
	records    map[string]*clientRecord
	rate       float64
	capacity   float64
	maxEntries int
	cleanupInt time.Duration
	stopCh     chan struct{}
	stopOnce   sync.Once
}

// NewRateLimiter creates a rate limiter allowing capacity requests with a refill rate.
func NewRateLimiter(rate float64, capacity float64) *RateLimiter {
	rl := &RateLimiter{
		records:    make(map[string]*clientRecord),
		rate:       rate,
		capacity:   capacity,
		maxEntries: defaultMaxRateLimitEntries,
		cleanupInt: 5 * time.Minute,
		stopCh:     make(chan struct{}),
	}

	go rl.cleanupLoop()
	return rl
}

// Stop terminates the background cleanup goroutine cleanly.
func (rl *RateLimiter) Stop() {
	rl.stopOnce.Do(func() {
		close(rl.stopCh)
	})
}

func (rl *RateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	rec, exists := rl.records[ip]
	if !exists {
		if len(rl.records) >= rl.maxEntries {
			rl.evictOldestLocked(now)
		}
		rl.records[ip] = &clientRecord{
			tokens:     rl.capacity - 1,
			lastUpdate: now,
		}
		return true
	}

	elapsed := now.Sub(rec.lastUpdate).Seconds()
	rec.tokens += elapsed * rl.rate
	if rec.tokens > rl.capacity {
		rec.tokens = rl.capacity
	}
	rec.lastUpdate = now

	if rec.tokens >= 1.0 {
		rec.tokens -= 1.0
		return true
	}

	return false
}

func (rl *RateLimiter) evictOldestLocked(now time.Time) {
	var oldestKey string
	var oldestTime time.Time
	for ip, rec := range rl.records {
		if now.Sub(rec.lastUpdate) > 10*time.Minute {
			delete(rl.records, ip)
			continue
		}
		if oldestKey == "" || rec.lastUpdate.Before(oldestTime) {
			oldestKey = ip
			oldestTime = rec.lastUpdate
		}
	}
	if len(rl.records) >= rl.maxEntries && oldestKey != "" {
		delete(rl.records, oldestKey)
	}
}

func (rl *RateLimiter) cleanupLoop() {
	ticker := time.NewTicker(rl.cleanupInt)
	defer ticker.Stop()

	for {
		select {
		case <-rl.stopCh:
			return
		case <-ticker.C:
			rl.mu.Lock()
			now := time.Now()
			for ip, rec := range rl.records {
				if now.Sub(rec.lastUpdate) > 10*time.Minute {
					delete(rl.records, ip)
				}
			}
			rl.mu.Unlock()
		}
	}
}

// Middleware returns an HTTP middleware wrapping handlers with rate limiting.
func (rl *RateLimiter) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := GetClientIP(r)
			if !rl.allow(ip) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"too_many_requests","message":"Rate limit exceeded. Please try again later."}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
