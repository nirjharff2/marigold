package carddoc_test

import (
	"math"
	"testing"

	"marigold/internal/carddoc"
)

// TestUnits proves AC-04-17: MMToPt and PtToMM convert with 72 points per
// 25.4 mm, invert each other, and let NaN and the infinities through (B58).
func TestUnits(t *testing.T) {
	const tol = 1e-9

	conversions := []struct {
		name   string
		mm, pt float64
	}{
		{"zero", 0, 0},
		{"one inch", 25.4, 72},
		{"half an inch", 12.7, 36},
		{"ten inches", 254, 720},
		{"one point", 25.4 / 72, 1},
		{"one millimetre", 1, 72 / 25.4},
		{"the card width", 127, 360},
		{"the card height", 178, 178 * 72 / 25.4},
		{"the bleed", 3, 3 * 72 / 25.4},
		{"a hairline", 0.0762, 0.216},
		{"a negative length", -25.4, -72},
	}
	for _, tc := range conversions {
		t.Run(tc.name, func(t *testing.T) {
			if got := carddoc.MMToPt(tc.mm); math.Abs(got-tc.pt) > tol {
				t.Errorf("MMToPt(%v) = %v, want %v", tc.mm, got, tc.pt)
			}
			if got := carddoc.PtToMM(tc.pt); math.Abs(got-tc.mm) > tol {
				t.Errorf("PtToMM(%v) = %v, want %v", tc.pt, got, tc.mm)
			}
		})
	}

	t.Run("zero is exact", func(t *testing.T) {
		if got := carddoc.MMToPt(0); got != 0 {
			t.Errorf("MMToPt(0) = %v, want 0", got)
		}
		if got := carddoc.PtToMM(0); got != 0 {
			t.Errorf("PtToMM(0) = %v, want 0", got)
		}
	})

	t.Run("the documented order of evaluation", func(t *testing.T) {
		for _, x := range []float64{0.1, 1, 3, 8.5, 63.5, 127, 178, 1999.99, -42.42, 1e-9, 1e12} {
			if got, want := carddoc.MMToPt(x), x*72/25.4; got != want {
				t.Errorf("MMToPt(%v) = %v, want mm*72/25.4 = %v", x, got, want)
			}
			if got, want := carddoc.PtToMM(x), x*25.4/72; got != want {
				t.Errorf("PtToMM(%v) = %v, want pt*25.4/72 = %v", x, got, want)
			}
		}
	})

	t.Run("each inverts the other", func(t *testing.T) {
		for _, x := range []float64{1e-12, 0.001, 0.1, 1, 3, 5, 25.4, 63.5, 72, 127, 178, 2000, 123456.789, 1e15, -0.5, -297} {
			if got := carddoc.PtToMM(carddoc.MMToPt(x)); math.Abs(got-x) > 1e-12*math.Abs(x) {
				t.Errorf("PtToMM(MMToPt(%v)) = %v", x, got)
			}
			if got := carddoc.MMToPt(carddoc.PtToMM(x)); math.Abs(got-x) > 1e-12*math.Abs(x) {
				t.Errorf("MMToPt(PtToMM(%v)) = %v", x, got)
			}
		}
	})

	t.Run("NaN and the infinities propagate", func(t *testing.T) {
		for name, convert := range map[string]func(float64) float64{"MMToPt": carddoc.MMToPt, "PtToMM": carddoc.PtToMM} {
			if got := convert(math.NaN()); !math.IsNaN(got) {
				t.Errorf("%s(NaN) = %v, want NaN", name, got)
			}
			if got := convert(math.Inf(1)); !math.IsInf(got, 1) {
				t.Errorf("%s(+Inf) = %v, want +Inf", name, got)
			}
			if got := convert(math.Inf(-1)); !math.IsInf(got, -1) {
				t.Errorf("%s(-Inf) = %v, want -Inf", name, got)
			}
		}
	})
}
