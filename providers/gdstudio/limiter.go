package main

import (
	"context"
	"sync"
	"time"
)

type RateRule struct {
	Window time.Duration
	Limit  int
}

// RateLimiter is shared by every upstream API call made by this provider process.
type RateLimiter struct {
	mu           sync.Mutex
	rules        []RateRule
	events       []time.Time
	blockedUntil time.Time
}

func NewRateLimiter(rules []RateRule) *RateLimiter {
	return &RateLimiter{rules: append([]RateRule(nil), rules...)}
}

func DefaultRateRules() []RateRule {
	return []RateRule{
		{Window: 10 * time.Second, Limit: 5},
		{Window: 60 * time.Second, Limit: 10},
	}
}

func (l *RateLimiter) Wait(ctx context.Context) error {
	if l == nil {
		return nil
	}
	const margin = 250 * time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		now := time.Now()
		maxWindow := time.Duration(0)
		for _, rule := range l.rules {
			if w := rule.Window + margin; w > maxWindow {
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
			window := rule.Window + margin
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
				if d := l.events[idx].Add(window).Sub(now); d > wait {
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
