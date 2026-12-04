package shape_test

import (
	"testing"

	"marigold/internal/render/shape"
)

// AC-06-5 and B30: the clusters of a run are byte offsets in the whole
// paragraph, not in the run: the second run of a mixed text counts from the
// start of the text.
func TestShapeClustersAreParagraphOffsets(t *testing.T) {
	s := shaper(t)
	text := "Hi " + ka + ka + aakar
	runs := mustShape(t, s, shape.Input{Text: text, FaceID: cormorant, Fallback: []string{tiro}, SizePt: 12, Dir: shape.LTR})
	if len(runs) != 2 {
		t.Fatalf("%d runs, want 2", len(runs))
	}
	checkRuns(t, text, runs)
	var got []int
	for i, g := range runs[1].Glyphs {
		if i == 0 || g.Cluster != runs[1].Glyphs[i-1].Cluster {
			got = append(got, g.Cluster)
		}
	}
	if len(got) != 2 || got[0] != 3 || got[1] != 6 {
		t.Errorf("clusters of the second run = %v, want [3 6]", got)
	}
}

// B19 and B30: a right-to-left run comes back in visual order: its glyphs run
// left to right and its cluster values decrease. A right-to-left override makes
// Latin letters such a run with the embedded faces.
func TestShapeRightToLeftRun(t *testing.T) {
	s := shaper(t)
	const text = "‮abc" // RIGHT-TO-LEFT OVERRIDE, then three letters
	runs := mustShape(t, s, shape.Input{Text: text, FaceID: cormorant, SizePt: 12, Dir: shape.LTR})
	checkRuns(t, text, runs)
	var letters []int
	for _, r := range runs {
		if r.Dir != shape.RTL {
			continue
		}
		for _, g := range r.Glyphs {
			if g.Cluster >= 3 {
				letters = append(letters, g.Cluster)
			}
		}
	}
	if len(letters) != 3 || letters[0] != 5 || letters[1] != 4 || letters[2] != 3 {
		t.Errorf("clusters of the overridden letters, left to right = %v, want [5 4 3]", letters)
	}
}
