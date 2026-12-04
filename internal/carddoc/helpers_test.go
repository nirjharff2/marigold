package carddoc_test

import (
	"bytes"
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// The two hashes the specification gives for HashFacts.
const (
	emptyFactsHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	abFactsHash    = "3367b0b4b3298c24ab01b9e04082a4b49f9e19fda633f0dadfba3dcfb83cc6ee"
)

// The worked example of the canonical encoding, as a Go value and as bytes.
const workedExampleJSON = `{"id":"c1","version":1,"size":{"w_mm":127,"h_mm":178,"bleed_mm":3,"safe_mm":5},"locale":{"lang":"en","script":"Latn","dir":"ltr"},"swatches":{"ink":{"cmyk":[0,0,0,100]}},"layers":[{"id":"L1","plate":"process","name":"art","nodes":[{"id":"n1","type":"shape","fill":"ink","path":"M0 0L10 0L10 10Z"}]}]}`

func workedExample() *carddoc.Doc {
	return &carddoc.Doc{
		ID: "c1", Version: 1,
		Size:     carddoc.Size{WMM: 127, HMM: 178, BleedMM: 3, SafeMM: 5},
		Locale:   carddoc.Locale{Lang: "en", Script: "Latn", Dir: "ltr"},
		Swatches: map[string]carddoc.Swatch{"ink": {CMYK: &[4]float64{0, 0, 0, 100}}},
		Layers: []carddoc.Layer{{ID: "L1", Plate: carddoc.PlateProcess, Name: "art", Nodes: []carddoc.Node{
			{ID: "n1", Type: carddoc.NodeShape, Fill: "ink", Path: "M0 0L10 0L10 10Z"},
		}}},
	}
}

// The copy texts of validDoc. No test expects them in an outline or an error.
const (
	invocationText = "With the blessings of our elders"
	inviteText     = "{{fact.bride}} and {{fact.groom}} request the pleasure of your company"
)

// Paths of the five nodes of validDoc.
const (
	pN1 = "/layers/0/nodes/0" // n1, asset
	pN2 = "/layers/0/nodes/1" // n2, shape
	pN3 = "/layers/1/nodes/0" // n3, text with copy.invocation
	pN4 = "/layers/1/nodes/1" // n4, text with copy.invite_line
	pN5 = "/layers/2/nodes/0" // n5, text bound to the bride
)

func cmyk(c, m, y, k float64) carddoc.Swatch {
	return carddoc.Swatch{CMYK: &[4]float64{c, m, y, k}}
}

func f64(v float64) *float64 { return &v }

// validDoc returns a fresh valid document: three layers, five nodes, one node
// of each of the types asset, shape and text.
func validDoc() *carddoc.Doc {
	return &carddoc.Doc{
		ID:      "card_t1",
		Version: 3,
		Size:    carddoc.Size{WMM: 127, HMM: 178, BleedMM: 3, SafeMM: 5},
		Locale:  carddoc.Locale{Lang: "bn", Script: "Beng", Dir: "ltr"},
		Swatches: map[string]carddoc.Swatch{
			"ink":   cmyk(22, 100, 88, 28),
			"paper": cmyk(0, 3, 10, 0),
			"foil":  {Spot: "GoldFoil", Preview: "#C9A227"},
		},
		Styles: map[string]carddoc.TextStyle{
			"body":  {Font: "noto-serif-bengali-regular", SizePt: 9, Align: "center", Leading: 1.4, Fill: "ink"},
			"names": {Font: "noto-serif-bengali-bold", SizePt: 28, Align: "center", TrackingEm: 0.02, Fill: "foil"},
		},
		Copy: map[string]carddoc.CopyBlock{
			"invocation":  {Text: invocationText, Lang: "en", Approved: true},
			"invite_line": {Text: inviteText, Lang: "en", Approved: true},
		},
		Layers: []carddoc.Layer{
			{ID: "L1", Plate: carddoc.PlateProcess, Name: "art", Nodes: []carddoc.Node{
				{ID: "n1", Type: carddoc.NodeAsset, Ref: "asset:alpona-frame-07", BoxMM: &[4]float64{8, 8, 111, 162}, Fill: "ink"},
				{ID: "n2", Type: carddoc.NodeShape, Fill: "paper", Path: "M0 0L10 0L10 10Z"},
			}},
			{ID: "L2", Plate: carddoc.PlateProcess, Name: "text", Nodes: []carddoc.Node{
				{ID: "n3", Type: carddoc.NodeText, Copy: "copy.invocation", Style: "body", AtMM: &[2]float64{63.5, 24}},
				{ID: "n4", Type: carddoc.NodeText, Copy: "copy.invite_line", Style: "body", AtMM: &[2]float64{63.5, 128}},
			}},
			{ID: "L3", Plate: carddoc.PlateFoil, Name: "foil", Nodes: []carddoc.Node{
				{ID: "n5", Type: carddoc.NodeText, Bind: carddoc.FactKey("bride").Ref(), Style: "names", AtMM: &[2]float64{63.5, 104}},
			}},
		},
	}
}

// nd returns the node j of layer i of d.
func nd(d *carddoc.Doc, i, j int) *carddoc.Node { return &d.Layers[i].Nodes[j] }

// readSample returns the bytes of the sample of sheet 11.
func readSample(tb testing.TB) []byte {
	tb.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "sheet11.json"))
	if err != nil {
		tb.Fatalf("test error: read the sample: %v", err)
	}
	return data
}

// pair is what a validation test asserts of an issue.
type pair struct{ Code, Path string }

func pairsOf(issues []carddoc.Issue) []pair {
	out := make([]pair, 0, len(issues))
	for _, is := range issues {
		out = append(out, pair{is.Code, is.Path})
	}
	return out
}

// allCodes is the closed set of issue codes.
var allCodes = []string{
	carddoc.CodeIDMissing, carddoc.CodeIDDuplicate, carddoc.CodeVersionInvalid,
	carddoc.CodeSizeInvalid, carddoc.CodeLocaleInvalid, carddoc.CodeSwatchInvalid,
	carddoc.CodeSwatchUnknown, carddoc.CodeLayerPlate, carddoc.CodeNodeType,
	carddoc.CodeTextBinding, carddoc.CodeTextBindRef, carddoc.CodeTextCopyRef,
	carddoc.CodeCopyUnapproved, carddoc.CodeCopySlot, carddoc.CodeAssetRef,
	carddoc.CodeShapePath, carddoc.CodeGeometryInvalid, carddoc.CodeStyleUnknown,
	carddoc.CodeStyleInvalid, carddoc.CodeFactsHash,
}

// asValidation returns the *ValidationError inside err, failing the test when
// err is not one.
func asValidation(t *testing.T, err error) *carddoc.ValidationError {
	t.Helper()
	var ve *carddoc.ValidationError
	if !errors.As(err, &ve) || ve == nil {
		t.Fatalf("the error is %T (%v), want a *carddoc.ValidationError", err, err)
	}
	return ve
}

// checkIssues asserts that err carries exactly the pairs of want, plus possibly
// those of maybe, and that the issues have the form of B20, B21 and B40. With
// nothing wanted, err must be nil. It returns the validation error, or nil.
func checkIssues(t *testing.T, err error, want, maybe []pair) *carddoc.ValidationError {
	t.Helper()
	if err == nil {
		if len(want) != 0 {
			t.Fatalf("Validate returns nil, want the issues %v", want)
		}
		return nil
	}
	ve := asValidation(t, err)
	got := pairsOf(ve.Issues)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("the issue %v is missing; got %v", w, got)
		}
	}
	for _, g := range got {
		if !slices.Contains(want, g) && !slices.Contains(maybe, g) {
			t.Errorf("the issue %v is not expected; want exactly %v", g, want)
		}
	}
	checkIssueForm(t, ve)
	return ve
}

// checkIssueForm asserts what holds for every validation error: at least one
// issue, sorted by path then code byte for byte, no repeated pair, a known
// code, a pointer path, a non-empty message, and an error text that starts
// with "carddoc:" and repeats no message.
func checkIssueForm(t *testing.T, ve *carddoc.ValidationError) {
	t.Helper()
	if len(ve.Issues) == 0 {
		t.Errorf("a *ValidationError has no issue")
	}
	byPathThenCode := func(a, b carddoc.Issue) int {
		return cmp.Or(
			bytes.Compare([]byte(a.Path), []byte(b.Path)),
			bytes.Compare([]byte(a.Code), []byte(b.Code)),
		)
	}
	if !slices.IsSortedFunc(ve.Issues, byPathThenCode) {
		t.Errorf("the issues are not sorted by path then code: %v", pairsOf(ve.Issues))
	}
	text := ve.Error()
	if !strings.HasPrefix(text, "carddoc:") {
		t.Errorf("Error() = %q, want a text that starts with %q", text, "carddoc:")
	}
	seen := map[pair]bool{}
	for _, is := range ve.Issues {
		p := pair{is.Code, is.Path}
		if seen[p] {
			t.Errorf("the issue %v is reported twice", p)
		}
		seen[p] = true
		if !slices.Contains(allCodes, is.Code) {
			t.Errorf("the code %q at %q is not one of the twenty codes", is.Code, is.Path)
		}
		if !strings.HasPrefix(is.Path, "/") {
			t.Errorf("the path %q of %q is not a JSON Pointer", is.Path, is.Code)
		}
		if is.Message == "" {
			t.Errorf("the issue %v has an empty message", p)
		} else if strings.Contains(text, is.Message) {
			t.Errorf("Error() = %q repeats the message of the issue %v", text, p)
		}
	}
}

// checkRoundTrip asserts B13 for a valid document: it encodes, the bytes
// decode, the result is Equal and encodes to the same bytes.
func checkRoundTrip(t *testing.T, d *carddoc.Doc) {
	t.Helper()
	enc, err := d.Encode()
	if err != nil {
		t.Fatalf("Encode of a valid document fails: %v", err)
	}
	back, err := carddoc.Decode(enc)
	if err != nil {
		t.Fatalf("Decode of the encoding of a valid document fails: %v\n%s", err, enc)
	}
	if back == nil {
		t.Fatalf("Decode returns a nil document and a nil error")
	}
	if !back.Equal(d) || !d.Equal(back) {
		t.Errorf("the decoded document is not Equal to the original\n%s", enc)
	}
	again, err := back.Encode()
	if err != nil {
		t.Fatalf("Encode of the decoded document fails: %v", err)
	}
	if !bytes.Equal(enc, again) {
		t.Errorf("the second encoding differs\nfirst:  %s\nsecond: %s", enc, again)
	}
}

// lines splits an outline into its lines.
func lines(outline string) []string { return strings.Split(outline, "\n") }
