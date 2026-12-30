package download

import (
	"context"
	"sync"
	"time"
)

// RateLimiter enforces a provider's shared sliding-window limits.
// A call acquires a slot when it starts; failed upstream calls still count as requests.
type RateLimiter struct {
	mu           sync.Mutex
	rules        []RateRule
	events       []time.Time
	blockedUntil time.Time
	margin       time.Duration
}

func NewRateLimiter(rules []RateRule) *RateLimiter {
	cp := make([]RateRule, 0, len(rules))
	for _, r := range rules {
		if r.WindowSeconds > 0 && r.Limit > 0 {
			cp = append(cp, r)
		}
	}
	return &RateLimiter{rules: cp, margin: 250 * time.Millisecond}
}

// Wait blocks until every declared window allows one more request, then records the request start.
func (l *RateLimiter) Wait(ctx context.Context) error {
	if l == nil {
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		now := time.Now()
		maxWindow := time.Duration(0)
		for _, rule := range l.rules {
			w := time.Duration(rule.WindowSeconds)*time.Second + l.margin
			if w > maxWindow {
				maxWindow = w
			}
		}
		if maxWindow > 0 {
			cutoff := now.Add(-maxWindow)
			keep := 0
			for _, e := range l.events {
				if e.After(cutoff) {
					l.events[keep] = e
					keep++
				}
			}
			l.events = l.events[:keep]
		}

		wait := time.Duration(0)
		if now.Before(l.blockedUntil) {
			wait = l.blockedUntil.Sub(now)
		}
		for _, rule := range l.rules {
			window := time.Duration(rule.WindowSeconds)*time.Second + l.margin
			cutoff := now.Add(-window)
			count := 0
			for _, e := range l.events {
				if e.After(cutoff) {
					count++
				}
			}
			if count >= rule.Limit {
				idx := len(l.events) - rule.Limit
				if idx < 0 {
					idx = 0
				}
				next := l.events[idx].Add(window)
				if d := next.Sub(now); d > wait {
					wait = d
				}
			}
		}
		if wait <= 0 {
			l.events = append(l.events, now)
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()

		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Pause applies a shared cooldown after upstream rate-limit/busy/overload responses.
func (l *RateLimiter) Pause(d time.Duration) {
	if l == nil || d <= 0 {
		return
	}
	l.mu.Lock()
	until := time.Now().Add(d)
	if until.After(l.blockedUntil) {
		l.blockedUntil = until
	}
	l.mu.Unlock()
}
