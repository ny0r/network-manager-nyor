package main

import (
	"context"
	"sync"
	"time"
)

// Throttle is a shared token-bucket limiter used by every download.
// rate: 0 = unlimited, -1 = paused, >0 = bytes per second.
type Throttle struct {
	mu     sync.Mutex
	rate   int64
	tokens float64
	last   time.Time
}

func (t *Throttle) SetRate(r int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r == t.rate {
		return
	}
	t.rate = r
	t.tokens = 0
	t.last = time.Now()
}

func (t *Throttle) Rate() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rate
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tm.C:
		return nil
	}
}

// Wait blocks until n bytes may be read.
func (t *Throttle) Wait(ctx context.Context, n int) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t.mu.Lock()
		r := t.rate
		if r == 0 {
			t.mu.Unlock()
			return nil
		}
		if r < 0 {
			t.mu.Unlock()
			if err := sleepCtx(ctx, 300*time.Millisecond); err != nil {
				return err
			}
			continue
		}
		now := time.Now()
		t.tokens += float64(r) * now.Sub(t.last).Seconds()
		t.last = now
		capacity := float64(r)
		if float64(n) > capacity {
			capacity = float64(n)
		}
		if t.tokens > capacity {
			t.tokens = capacity
		}
		if t.tokens >= float64(n) {
			t.tokens -= float64(n)
			t.mu.Unlock()
			return nil
		}
		need := (float64(n) - t.tokens) / float64(r)
		t.mu.Unlock()
		if need > 0.25 {
			need = 0.25 // re-check often so rate changes apply quickly
		}
		if err := sleepCtx(ctx, time.Duration(need*float64(time.Second))+time.Millisecond); err != nil {
			return err
		}
	}
}
