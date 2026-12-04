package queue_test

import (
	"math"
	"testing"
	"time"

	"marigold/internal/queue"
)

// nominal returns min(max, base·2^(attempt−1)) without overflow, for a positive
// base and max: the delay that Backoff scales.
func nominal(attempt int, base, max time.Duration) time.Duration {
	n := min(base, max)
	for i := 1; i < attempt && n < max; i++ {
		if n > max/2 {
			return max
		}
		n *= 2
	}
	return min(n, max)
}

// AC-02-4: with base 2s and max 5m the nominal delay doubles per attempt from
// 2s and stops at 5m; with jitter 0 Backoff is exactly half of it, for every
// attempt up to math.MaxInt.
func TestBackoffDoublesPerAttemptAndStopsAtMax(t *testing.T) {
	const base, max = 2 * time.Second, 5 * time.Minute
	tests := []struct {
		attempt int
		nominal time.Duration
	}{
		{1, 2 * time.Second},
		{2, 4 * time.Second},
		{3, 8 * time.Second},
		{4, 16 * time.Second},
		{5, 32 * time.Second},
		{6, 64 * time.Second},
		{7, 128 * time.Second},
		{8, 256 * time.Second},
		{9, 300 * time.Second},
		{10, 300 * time.Second},
		{64, 300 * time.Second},
		{1000, 300 * time.Second},
		{math.MaxInt, 300 * time.Second},
	}
	for _, tc := range tests {
		if n := nominal(tc.attempt, base, max); n != tc.nominal {
			t.Fatalf("test error: nominal(%d) = %v, the table says %v", tc.attempt, n, tc.nominal)
		}
		if got, want := queue.Backoff(tc.attempt, base, max, 0), tc.nominal/2; got != want {
			t.Errorf("Backoff(%d, 2s, 5m, 0) = %v, want %v: half the nominal delay %v", tc.attempt, got, want, tc.nominal)
		}
		if got := queue.Backoff(tc.attempt, base, max, 1); got != tc.nominal {
			t.Errorf("Backoff(%d, 2s, 5m, 1) = %v, want the nominal delay %v", tc.attempt, got, tc.nominal)
		}
	}
}

// AC-02-4: for a jitter just under 1 the delay stays within half and the full
// nominal delay and within a microsecond of the full one; for jitter 0.5 it is
// three quarters of it; it never exceeds max.
func TestBackoffScalesTheNominalDelayByItsJitter(t *testing.T) {
	const base, max = 2 * time.Second, 5 * time.Minute
	almostOne := math.Nextafter(1, 0)
	for _, attempt := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 64, 1000, math.MaxInt} {
		n := nominal(attempt, base, max)

		d := queue.Backoff(attempt, base, max, almostOne)
		if d < n/2 || d > n {
			t.Errorf("Backoff(%d, 2s, 5m, just under 1) = %v, want it from %v to %v", attempt, d, n/2, n)
		}
		if d < n-time.Microsecond {
			t.Errorf("Backoff(%d, 2s, 5m, just under 1) = %v, want it within a microsecond of %v", attempt, d, n)
		}
		if d > max {
			t.Errorf("Backoff(%d, 2s, 5m, just under 1) = %v exceeds max", attempt, d)
		}

		half := queue.Backoff(attempt, base, max, 0.5)
		if diff := half - 3*n/4; diff < -time.Nanosecond || diff > time.Nanosecond {
			t.Errorf("Backoff(%d, 2s, 5m, 0.5) = %v, want %v within 1ns", attempt, half, 3*n/4)
		}

		for _, jitter := range []float64{0, 0.001, 0.25, 0.5, 0.75, 0.999, almostOne} {
			d := queue.Backoff(attempt, base, max, jitter)
			if d < n/2 || d > n || d > max {
				t.Errorf("Backoff(%d, 2s, 5m, %v) = %v, want it from %v to %v", attempt, jitter, d, n/2, n)
			}
		}
	}
}

// AC-02-4: an attempt below 1 counts as 1, a jitter below 0 as 0, a jitter of 1
// or more as 1 and NaN as 0; a base above max gives max scaled; a base or a max
// that is not positive gives 0.
func TestBackoffLimitsItsArguments(t *testing.T) {
	const base, max = 2 * time.Second, 5 * time.Minute
	tests := []struct {
		name    string
		attempt int
		base    time.Duration
		max     time.Duration
		jitter  float64
		want    time.Duration
	}{
		{"attempt 0 is attempt 1", 0, base, max, 0, time.Second},
		{"attempt -5 is attempt 1", -5, base, max, 0, time.Second},
		{"attempt 0 with full jitter", 0, base, max, 1, 2 * time.Second},
		{"the smallest attempt", math.MinInt, base, max, 0, time.Second},
		{"jitter -1 is jitter 0", 3, base, max, -1, 4 * time.Second},
		{"jitter -Inf is jitter 0", 3, base, max, math.Inf(-1), 4 * time.Second},
		{"jitter 1 gives the nominal delay", 3, base, max, 1, 8 * time.Second},
		{"jitter 2 gives the nominal delay", 3, base, max, 2, 8 * time.Second},
		{"jitter +Inf gives the nominal delay", 3, base, max, math.Inf(1), 8 * time.Second},
		{"jitter NaN is jitter 0", 3, base, max, math.NaN(), 4 * time.Second},
		{"base above max, no jitter", 1, 10 * time.Minute, max, 0, 150 * time.Second},
		{"base above max, full jitter", 1, 10 * time.Minute, max, 1, max},
		{"base above max, a late attempt", 7, 10 * time.Minute, max, 0, 150 * time.Second},
		{"base equal to max", 1, max, max, 0, 150 * time.Second},
		{"an odd number of nanoseconds halves by integer division", 1, 3 * time.Nanosecond, max, 0, time.Nanosecond},
		{"base 0", 1, 0, max, 0.5, 0},
		{"max 0", 1, base, 0, 0.5, 0},
		{"both 0", 4, 0, 0, 1, 0},
		{"a negative base", 2, -time.Second, max, 0.5, 0},
		{"a negative max", 2, base, -time.Minute, 0.5, 0},
		{"both negative", 2, -time.Second, -time.Minute, 1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := queue.Backoff(tc.attempt, tc.base, tc.max, tc.jitter)
			if got != tc.want {
				t.Errorf("Backoff(%d, %v, %v, %v) = %v, want %v", tc.attempt, tc.base, tc.max, tc.jitter, got, tc.want)
			}
			if tc.max > 0 && got > tc.max {
				t.Errorf("Backoff(%d, %v, %v, %v) = %v exceeds max", tc.attempt, tc.base, tc.max, tc.jitter, got)
			}
		})
	}
}

// AC-02-4: the doubling does not overflow: with the greatest base and max the
// delay is positive and within half and the full nominal delay for every
// attempt.
func TestBackoffDoesNotOverflow(t *testing.T) {
	const huge = time.Duration(math.MaxInt64)
	tests := []struct {
		name      string
		base, max time.Duration
	}{
		{"the greatest base and max", huge, huge},
		{"a base one doubling below the greatest max", huge/2 + 1, huge},
		{"a small base and the greatest max", time.Nanosecond, huge},
		{"a base of an hour and the greatest max", time.Hour, huge},
	}
	for _, tc := range tests {
		for _, attempt := range []int{1, 2, 3, 62, 63, 64, 65, 128, 1 << 20, math.MaxInt} {
			n := nominal(attempt, tc.base, tc.max)
			for _, jitter := range []float64{0, 0.5, math.Nextafter(1, 0), 1} {
				d := queue.Backoff(attempt, tc.base, tc.max, jitter)
				if d < n/2 || d > n {
					t.Errorf("%s: Backoff(%d, %v, %v, %v) = %v, want it from %v to %v", tc.name, attempt, tc.base, tc.max, jitter, d, n/2, n)
				}
			}
		}
	}
}

// AC-02-4: Backoff is a pure function of its arguments that never panics: for
// any input the delay is 0 when base or max is not positive, and otherwise
// within half and the full nominal delay, never above max, and the same on
// every call.
func FuzzBackoff(f *testing.F) {
	f.Add(1, int64(2*time.Second), int64(5*time.Minute), 0.0)
	f.Add(9, int64(2*time.Second), int64(5*time.Minute), 0.5)
	f.Add(math.MaxInt, int64(2*time.Second), int64(5*time.Minute), math.Nextafter(1, 0))
	f.Add(0, int64(10*time.Minute), int64(5*time.Minute), 1.0)
	f.Add(-5, int64(0), int64(5*time.Minute), -1.0)
	f.Add(64, int64(math.MaxInt64), int64(math.MaxInt64), math.NaN())
	f.Add(3, int64(-1), int64(-1), math.Inf(1))
	f.Add(2, int64(3), int64(7), math.Inf(-1))
	f.Fuzz(func(t *testing.T, attempt int, base, max int64, jitter float64) {
		b, m := time.Duration(base), time.Duration(max)
		d := queue.Backoff(attempt, b, m, jitter)
		if again := queue.Backoff(attempt, b, m, jitter); again != d {
			t.Fatalf("Backoff(%d, %v, %v, %v) returned %v and then %v", attempt, b, m, jitter, d, again)
		}
		if b <= 0 || m <= 0 {
			if d != 0 {
				t.Fatalf("Backoff(%d, %v, %v, %v) = %v, want 0", attempt, b, m, jitter, d)
			}
			return
		}
		n := nominal(attempt, b, m)
		if d < n/2 || d > n || d > m {
			t.Fatalf("Backoff(%d, %v, %v, %v) = %v, want it from %v to %v", attempt, b, m, jitter, d, n/2, n)
		}
	})
}
