package queue

import "time"

// Backoff returns the delay before the next attempt after the attempt-th failure:
// min(max, base·2^(attempt−1)) scaled by 0.5 + jitter/2, so between half the
// nominal delay and the nominal delay. An attempt below 1 counts as 1, a jitter
// below 0 as 0 and a jitter of 1 or more as 1. It is 0 when base or max is not
// positive.
func Backoff(attempt int, base, max time.Duration, jitter float64) time.Duration {
	panic("harness:stub phase-02")
}
