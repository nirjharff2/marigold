package queue

import "time"

// Backoff returns the delay before the next attempt after the attempt-th failure:
// min(max, base·2^(attempt−1)) scaled by 0.5 + jitter/2, so between half the
// nominal delay and the nominal delay. An attempt below 1 counts as 1, a jitter
// below 0 as 0 and a jitter of 1 or more as 1. It is 0 when base or max is not
// positive.
func Backoff(attempt int, base, max time.Duration, jitter float64) time.Duration {
	if base <= 0 || max <= 0 {
		return 0
	}
	// Doubling stops at max, so nominal never overflows: it is doubled only
	// while it is at most max/2.
	nominal := min(base, max)
	for i := 1; i < attempt && nominal < max; i++ {
		if nominal > max/2 {
			nominal = max
			break
		}
		nominal *= 2
	}

	// A NaN fails both comparisons and counts as 0.
	j := 0.0
	switch {
	case jitter >= 1:
		j = 1
	case jitter > 0:
		j = jitter
	}
	delay := time.Duration(float64(nominal) * (0.5 + j/2))
	// The product is rounded in floating point: it stays within its range.
	if delay < nominal/2 {
		return nominal / 2
	}
	return min(delay, nominal)
}
