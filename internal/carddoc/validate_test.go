package carddoc_test

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// leakMarker is placed in offending values: no Message may repeat it.
const leakMarker = "zzq7marker"

// validateCase is one row: a mutation of validDoc and the issues it must give.
type validateCase struct {
	name   string
	mutate func(d *carddoc.Doc)
	want   []pair
	maybe  []pair // issues the specification leaves open for this input
}

// runValidateCases applies each mutation to a fresh valid document and asserts
// the exact set of (code, path) pairs. It also asserts that Validate leaves the
// document unchanged, that no message repeats the marker, that the error text
// repeats no copy text, and that a valid document survives a round trip.
func runValidateCases(t *testing.T, cases []validateCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := validDoc()
			if tc.mutate != nil {
				tc.mutate(d)
			}
			before, encErr := d.Encode()

			err := carddoc.Validate(d)
			ve := checkIssues(t, err, tc.want, tc.maybe)

			if encErr == nil {
				after, err := d.Encode()
				if err != nil || !bytes.Equal(before, after) {
					t.Errorf("Validate changed the document\nbefore: %s\nafter:  %s (%v)", before, after, err)
				}
			}
			if ve != nil {
				text := ve.Error()
				for _, is := range ve.Issues {
					if strings.Contains(is.Message, leakMarker) {
						t.Errorf("the message of %s at %s repeats a value of the document: %q", is.Code, is.Path, is.Message)
					}
				}
				for key, block := range d.Copy {
					if block.Text != "" && strings.Contains(text, block.Text) {
						t.Errorf("Error() repeats the text of the copy block %q: %q", key, text)
					}
				}
			}
			if len(tc.want) == 0 && len(tc.maybe) == 0 {
				checkRoundTrip(t, d)
			}
		})
	}
}

// TestValidate proves AC-04-4: each rule of B22–B39, B60 and B61 reports its
// code at the path of the offending element, and nothing else.
func TestValidate(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	safe := pair{carddoc.CodeSizeInvalid, "/size/safe_mm"}

	cases := []validateCase{
		{name: "a valid document has no issue"},

		// B22 id.missing
		{name: "empty document id",
			mutate: func(d *carddoc.Doc) { d.ID = "" },
			want:   []pair{{carddoc.CodeIDMissing, "/id"}}},
		{name: "empty layer id",
			mutate: func(d *carddoc.Doc) { d.Layers[1].ID = "" },
			want:   []pair{{carddoc.CodeIDMissing, "/layers/1/id"}}},
		{name: "empty node id",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).ID = "" },
			want:   []pair{{carddoc.CodeIDMissing, pN2 + "/id"}}},
		{name: "two empty node ids are missing, not duplicates",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).ID = ""; nd(d, 1, 1).ID = "" },
			want:   []pair{{carddoc.CodeIDMissing, pN3 + "/id"}, {carddoc.CodeIDMissing, pN4 + "/id"}}},

		// B23 id.duplicate
		{name: "node id used by an earlier node",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 1).ID = "n3" },
			want:   []pair{{carddoc.CodeIDDuplicate, pN4 + "/id"}}},
		{name: "node id used by a node of an earlier layer",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).ID = "n1" },
			want:   []pair{{carddoc.CodeIDDuplicate, pN5 + "/id"}}},
		{name: "node id equal to an earlier layer id",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).ID = "L1" },
			want:   []pair{{carddoc.CodeIDDuplicate, pN5 + "/id"}}},
		{name: "node id equal to its own layer id",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).ID = "L1" },
			want:   []pair{{carddoc.CodeIDDuplicate, pN1 + "/id"}}},
		{name: "layer id equal to an earlier node id",
			mutate: func(d *carddoc.Doc) { d.Layers[2].ID = "n1" },
			want:   []pair{{carddoc.CodeIDDuplicate, "/layers/2/id"}}},
		{name: "layer id equal to an earlier layer id",
			mutate: func(d *carddoc.Doc) { d.Layers[2].ID = "L1" },
			want:   []pair{{carddoc.CodeIDDuplicate, "/layers/2/id"}}},
		{name: "node id equal to a later layer id reports the layer",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).ID = "L2" },
			want:   []pair{{carddoc.CodeIDDuplicate, "/layers/1/id"}}},
		{name: "every occurrence after the first is reported",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).ID = "n1"; nd(d, 1, 1).ID = "n1"; nd(d, 2, 0).ID = "n1" },
			want: []pair{
				{carddoc.CodeIDDuplicate, pN3 + "/id"},
				{carddoc.CodeIDDuplicate, pN4 + "/id"},
				{carddoc.CodeIDDuplicate, pN5 + "/id"},
			}},
		{name: "document id is outside the namespace",
			mutate: func(d *carddoc.Doc) { d.ID = "n1" }},

		// B24 version.invalid
		{name: "version zero",
			mutate: func(d *carddoc.Doc) { d.Version = 0 },
			want:   []pair{{carddoc.CodeVersionInvalid, "/version"}}},
		{name: "version negative",
			mutate: func(d *carddoc.Doc) { d.Version = -4 },
			want:   []pair{{carddoc.CodeVersionInvalid, "/version"}}},
		{name: "version one is valid",
			mutate: func(d *carddoc.Doc) { d.Version = 1 }},

		// B25 size.invalid
		{name: "width zero",
			mutate: func(d *carddoc.Doc) { d.Size.WMM = 0 },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/w_mm"}}, maybe: []pair{safe}},
		{name: "width negative",
			mutate: func(d *carddoc.Doc) { d.Size.WMM = -127 },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/w_mm"}}, maybe: []pair{safe}},
		{name: "width above 2000",
			mutate: func(d *carddoc.Doc) { d.Size.WMM = 2000.5 },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/w_mm"}}},
		{name: "width NaN",
			mutate: func(d *carddoc.Doc) { d.Size.WMM = nan },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/w_mm"}}, maybe: []pair{safe}},
		{name: "width infinite",
			mutate: func(d *carddoc.Doc) { d.Size.WMM = inf },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/w_mm"}}},
		{name: "width 2000 is valid",
			mutate: func(d *carddoc.Doc) { d.Size.WMM = 2000 }},
		{name: "height zero",
			mutate: func(d *carddoc.Doc) { d.Size.HMM = 0 },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/h_mm"}}, maybe: []pair{safe}},
		{name: "height above 2000",
			mutate: func(d *carddoc.Doc) { d.Size.HMM = 2001 },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/h_mm"}}},
		{name: "height NaN",
			mutate: func(d *carddoc.Doc) { d.Size.HMM = nan },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/h_mm"}}, maybe: []pair{safe}},
		{name: "height infinite",
			mutate: func(d *carddoc.Doc) { d.Size.HMM = inf },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/h_mm"}}},
		{name: "bleed negative",
			mutate: func(d *carddoc.Doc) { d.Size.BleedMM = -0.1 },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/bleed_mm"}}},
		{name: "bleed above 50",
			mutate: func(d *carddoc.Doc) { d.Size.BleedMM = 50.5 },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/bleed_mm"}}},
		{name: "bleed NaN",
			mutate: func(d *carddoc.Doc) { d.Size.BleedMM = nan },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/bleed_mm"}}},
		{name: "bleed infinite",
			mutate: func(d *carddoc.Doc) { d.Size.BleedMM = inf },
			want:   []pair{{carddoc.CodeSizeInvalid, "/size/bleed_mm"}}},
		{name: "bleed zero and bleed 50 are valid",
			mutate: func(d *carddoc.Doc) { d.Size.BleedMM = 50 }},
		{name: "bleed zero is valid",
			mutate: func(d *carddoc.Doc) { d.Size.BleedMM = 0 }},
		{name: "safe margin negative",
			mutate: func(d *carddoc.Doc) { d.Size.SafeMM = -1 },
			want:   []pair{safe}},
		{name: "safe margin NaN",
			mutate: func(d *carddoc.Doc) { d.Size.SafeMM = nan },
			want:   []pair{safe}},
		{name: "safe margin infinite",
			mutate: func(d *carddoc.Doc) { d.Size.SafeMM = inf },
			want:   []pair{safe}},
		{name: "twice the safe margin equals the shorter side",
			mutate: func(d *carddoc.Doc) { d.Size.SafeMM = 63.5 },
			want:   []pair{safe}},
		{name: "twice the safe margin exceeds the shorter side when the height is shorter",
			mutate: func(d *carddoc.Doc) { d.Size.WMM, d.Size.HMM, d.Size.SafeMM = 178, 100, 50 },
			want:   []pair{safe}},
		{name: "safe margin just under half the shorter side is valid",
			mutate: func(d *carddoc.Doc) { d.Size.SafeMM = 63 }},
		{name: "safe margin zero is valid",
			mutate: func(d *carddoc.Doc) { d.Size.SafeMM = 0 }},
		{name: "one issue per offending size member",
			mutate: func(d *carddoc.Doc) { d.Size = carddoc.Size{WMM: 2001, HMM: 2002, BleedMM: 51, SafeMM: -1} },
			want: []pair{
				{carddoc.CodeSizeInvalid, "/size/w_mm"},
				{carddoc.CodeSizeInvalid, "/size/h_mm"},
				{carddoc.CodeSizeInvalid, "/size/bleed_mm"},
				safe,
			}},

		// B26 locale.invalid
		{name: "lang empty",
			mutate: func(d *carddoc.Doc) { d.Locale.Lang = "" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/lang"}}},
		{name: "lang one letter",
			mutate: func(d *carddoc.Doc) { d.Locale.Lang = "b" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/lang"}}},
		{name: "lang four letters",
			mutate: func(d *carddoc.Doc) { d.Locale.Lang = "beng" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/lang"}}},
		{name: "lang upper case",
			mutate: func(d *carddoc.Doc) { d.Locale.Lang = "BN" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/lang"}}},
		{name: "lang with a region",
			mutate: func(d *carddoc.Doc) { d.Locale.Lang = "bn-BD" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/lang"}}},
		{name: "lang of three letters is valid",
			mutate: func(d *carddoc.Doc) { d.Locale.Lang = "ben" }},
		{name: "script lower case",
			mutate: func(d *carddoc.Doc) { d.Locale.Script = "beng" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/script"}}},
		{name: "script upper case",
			mutate: func(d *carddoc.Doc) { d.Locale.Script = "BENG" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/script"}}},
		{name: "script three letters",
			mutate: func(d *carddoc.Doc) { d.Locale.Script = "Ben" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/script"}}},
		{name: "script five letters",
			mutate: func(d *carddoc.Doc) { d.Locale.Script = "Benga" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/script"}}},
		{name: "script empty",
			mutate: func(d *carddoc.Doc) { d.Locale.Script = "" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/script"}}},
		{name: "dir empty",
			mutate: func(d *carddoc.Doc) { d.Locale.Dir = "" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/dir"}}},
		{name: "dir upper case",
			mutate: func(d *carddoc.Doc) { d.Locale.Dir = "LTR" },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/dir"}}},
		{name: "dir unknown",
			mutate: func(d *carddoc.Doc) { d.Locale.Dir = "ttb" + leakMarker },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/locale/dir"}}},
		{name: "rtl is valid and need not agree with the script",
			mutate: func(d *carddoc.Doc) { d.Locale.Dir = "rtl" }},
		{name: "an Arabic-script locale written left to right is not checked",
			mutate: func(d *carddoc.Doc) { d.Locale = carddoc.Locale{Lang: "ur", Script: "Arab", Dir: "ltr"} }},
		{name: "all three locale members",
			mutate: func(d *carddoc.Doc) { d.Locale = carddoc.Locale{} },
			want: []pair{
				{carddoc.CodeLocaleInvalid, "/locale/lang"},
				{carddoc.CodeLocaleInvalid, "/locale/script"},
				{carddoc.CodeLocaleInvalid, "/locale/dir"},
			}},
		{name: "copy block lang malformed",
			mutate: func(d *carddoc.Doc) {
				d.Copy["invocation"] = carddoc.CopyBlock{Text: invocationText, Lang: "EN", Approved: true}
			},
			want: []pair{{carddoc.CodeLocaleInvalid, "/copy/invocation/lang"}}},
		{name: "copy block lang malformed on a block no node references",
			mutate: func(d *carddoc.Doc) { d.Copy["spare"] = carddoc.CopyBlock{Text: "Spare line", Lang: "english"} },
			want:   []pair{{carddoc.CodeLocaleInvalid, "/copy/spare/lang"}}},
		{name: "copy block without lang is valid",
			mutate: func(d *carddoc.Doc) { d.Copy["invocation"] = carddoc.CopyBlock{Text: invocationText, Approved: true} }},

		// B27 swatch.invalid
		{name: "swatch with an empty key",
			mutate: func(d *carddoc.Doc) { d.Swatches[""] = cmyk(0, 0, 0, 100) },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/"}}},
		{name: "swatch with both cmyk and spot",
			mutate: func(d *carddoc.Doc) {
				d.Swatches["ink"] = carddoc.Swatch{CMYK: &[4]float64{0, 0, 0, 100}, Spot: "GoldFoil"}
			},
			want: []pair{{carddoc.CodeSwatchInvalid, "/swatches/ink"}}},
		{name: "swatch with neither cmyk nor spot",
			mutate: func(d *carddoc.Doc) { d.Swatches["ink"] = carddoc.Swatch{} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/ink"}}},
		{name: "swatch with a preview only",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Preview: "#C9A227"} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "cmyk component negative",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = cmyk(0, -0.5, 0, 0) },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "cmyk component above 100",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = cmyk(0, 0, 0, 100.5) },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "cmyk component NaN",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = cmyk(nan, 0, 0, 0) },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "cmyk component infinite",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = cmyk(0, 0, inf, 0) },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "cmyk at the bounds is valid",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = cmyk(0, 100, 0, 100) }},
		{name: "spot starting with a digit",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: "9Gold"} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "spot with a space",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: "Gold Foil" + leakMarker} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "spot of 33 characters",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: strings.Repeat("G", 33)} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "spot of 32 characters is valid",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: "G" + strings.Repeat("7", 31)} }},
		{name: "spot of one letter is valid",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: "g"} }},
		{name: "preview without the hash sign",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: "GoldFoil", Preview: "C9A227"} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "preview of five digits",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: "GoldFoil", Preview: "#C9A22"} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "preview of seven digits",
			mutate: func(d *carddoc.Doc) { d.Swatches["extra"] = carddoc.Swatch{Spot: "GoldFoil", Preview: "#C9A2277"} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "preview with a letter that is not hexadecimal",
			mutate: func(d *carddoc.Doc) {
				c := cmyk(0, 0, 0, 100)
				c.Preview = "#G9A227"
				d.Swatches["extra"] = c
			},
			want: []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "preview in lower case on a cmyk swatch is valid",
			mutate: func(d *carddoc.Doc) {
				c := cmyk(0, 0, 0, 100)
				c.Preview = "#c9a227"
				d.Swatches["extra"] = c
			}},
		{name: "a swatch with several faults gives one issue",
			mutate: func(d *carddoc.Doc) {
				d.Swatches["extra"] = carddoc.Swatch{CMYK: &[4]float64{-1, 200, nan, 0}, Spot: "9 bad", Preview: "red"}
			},
			want: []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}}},
		{name: "two invalid swatches give two issues",
			mutate: func(d *carddoc.Doc) {
				d.Swatches["extra"] = carddoc.Swatch{}
				d.Swatches["other"] = carddoc.Swatch{}
			},
			want: []pair{{carddoc.CodeSwatchInvalid, "/swatches/extra"}, {carddoc.CodeSwatchInvalid, "/swatches/other"}}},
		{name: "swatch key with a slash and a tilde is escaped",
			mutate: func(d *carddoc.Doc) { d.Swatches["a/b~c"] = carddoc.Swatch{} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/a~1b~0c"}}},
		{name: "swatch key that looks like an escape is escaped again",
			mutate: func(d *carddoc.Doc) { d.Swatches["~1"] = carddoc.Swatch{} },
			want:   []pair{{carddoc.CodeSwatchInvalid, "/swatches/~01"}}},
		{name: "no swatch at all is not an issue when nothing names one",
			mutate: func(d *carddoc.Doc) {
				d.Swatches = nil
				for i := range d.Layers {
					for j := range d.Layers[i].Nodes {
						d.Layers[i].Nodes[j].Fill = ""
					}
				}
				for key, st := range d.Styles {
					st.Fill = ""
					d.Styles[key] = st
				}
			}},
		{name: "an empty swatch map is not an issue when nothing names one",
			mutate: func(d *carddoc.Doc) {
				d.Swatches = map[string]carddoc.Swatch{}
				d.Styles = nil
				d.Layers = d.Layers[:1]
				d.Layers[0].Nodes[0].Fill = ""
				d.Layers[0].Nodes[1].Fill = ""
			}},

		// B28 swatch.unknown
		{name: "node fill names no swatch",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Fill = "nosuch" + leakMarker },
			want:   []pair{{carddoc.CodeSwatchUnknown, pN2 + "/fill"}}},
		{name: "node stroke names no swatch",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Stroke = "nosuch" },
			want:   []pair{{carddoc.CodeSwatchUnknown, pN2 + "/stroke"}}},
		{name: "node stroke names a swatch",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Stroke = "ink"; nd(d, 0, 1).StrokeMM = 0.25 }},
		{name: "style override fill names no swatch",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).StyleOver = &carddoc.TextStyle{Fill: "nosuch"} },
			want:   []pair{{carddoc.CodeSwatchUnknown, pN3 + "/style_over/fill"}}},
		{name: "style fill names no swatch",
			mutate: func(d *carddoc.Doc) {
				st := d.Styles["body"]
				st.Fill = "nosuch"
				d.Styles["body"] = st
			},
			want: []pair{{carddoc.CodeSwatchUnknown, "/styles/body/fill"}}},
		{name: "removing a swatch reports every reference to it",
			mutate: func(d *carddoc.Doc) { delete(d.Swatches, "ink") },
			want: []pair{
				{carddoc.CodeSwatchUnknown, pN1 + "/fill"},
				{carddoc.CodeSwatchUnknown, "/styles/body/fill"},
			}},
		{name: "swatch names are case-sensitive",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Fill = "Ink" },
			want:   []pair{{carddoc.CodeSwatchUnknown, pN1 + "/fill"}}},

		// B29 layer.plate
		{name: "plate empty",
			mutate: func(d *carddoc.Doc) { d.Layers[0].Plate = "" },
			want:   []pair{{carddoc.CodeLayerPlate, "/layers/0/plate"}}},
		{name: "plate unknown",
			mutate: func(d *carddoc.Doc) { d.Layers[2].Plate = carddoc.Plate("letterpress" + leakMarker) },
			want:   []pair{{carddoc.CodeLayerPlate, "/layers/2/plate"}}},
		{name: "plate in upper case",
			mutate: func(d *carddoc.Doc) { d.Layers[2].Plate = "Foil" },
			want:   []pair{{carddoc.CodeLayerPlate, "/layers/2/plate"}}},
		{name: "emboss is a plate, and layers may share one",
			mutate: func(d *carddoc.Doc) { d.Layers[0].Plate = carddoc.PlateEmboss; d.Layers[1].Plate = carddoc.PlateEmboss }},
		{name: "the layer name is not checked",
			mutate: func(d *carddoc.Doc) { d.Layers[0].Name = ""; d.Layers[1].Name = "text"; d.Layers[2].Name = "text" }},
		{name: "a layer without nodes is valid",
			mutate: func(d *carddoc.Doc) {
				d.Layers = append(d.Layers, carddoc.Layer{ID: "L9", Plate: carddoc.PlateEmboss, Name: "blind"})
			}},
		{name: "a document without layers is valid",
			mutate: func(d *carddoc.Doc) { d.Layers = nil }},

		// B30 node.type
		{name: "node type empty",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Type = "" },
			want:   []pair{{carddoc.CodeNodeType, pN2 + "/type"}}},
		{name: "node type unknown",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Type = carddoc.NodeType("group" + leakMarker) },
			want:   []pair{{carddoc.CodeNodeType, pN2 + "/type"}}},
		{name: "node type in upper case",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Type = "Text" },
			want:   []pair{{carddoc.CodeNodeType, pN3 + "/type"}}},
		{name: "a node of unknown type skips the binding, reference and path rules",
			mutate: func(d *carddoc.Doc) {
				n := nd(d, 1, 0)
				n.Type = "group"
				n.Bind = "bride"
				n.Copy = "copy.missing"
				n.Ref = "not a reference"
				n.Path = "not path data"
			},
			want: []pair{{carddoc.CodeNodeType, pN3 + "/type"}}},
		{name: "a node of unknown type is still checked by every other rule",
			mutate: func(d *carddoc.Doc) {
				n := nd(d, 0, 1)
				n.Type = "group"
				n.Fill = "nosuch"
				n.Style = "nosuch"
				n.AtMM = &[2]float64{nan, 0}
			},
			want: []pair{
				{carddoc.CodeNodeType, pN2 + "/type"},
				{carddoc.CodeSwatchUnknown, pN2 + "/fill"},
				{carddoc.CodeStyleUnknown, pN2 + "/style"},
				{carddoc.CodeGeometryInvalid, pN2 + "/at_mm"},
			}},

		// B31–B34, one row each; TestValidateTextBinding has the full table.
		{name: "text node with both bind and copy",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Bind = carddoc.FactKey("groom").Ref() },
			want:   []pair{{carddoc.CodeTextBinding, pN3}}},
		{name: "text node with a malformed bind",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = "bride" + leakMarker },
			want:   []pair{{carddoc.CodeTextBindRef, pN5 + "/bind"}}},
		{name: "text node whose copy names no block",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Copy = "copy.nosuch" + leakMarker },
			want:   []pair{{carddoc.CodeTextCopyRef, pN3 + "/copy"}}},
		{name: "text node whose copy block is not approved",
			mutate: func(d *carddoc.Doc) {
				d.Copy["invocation"] = carddoc.CopyBlock{Text: invocationText, Lang: "en"}
			},
			want: []pair{{carddoc.CodeCopyUnapproved, pN3 + "/copy"}}},

		// B35 asset.ref
		{name: "asset node without a ref",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "" },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "asset ref without the prefix",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "alpona-frame-07" },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "asset ref with the prefix only",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "asset:" },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "asset ref starting with a hyphen",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "asset:-frame" },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "asset ref with a space",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "asset:alpona frame" + leakMarker },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "asset ref with a slash",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "asset:frames/07" },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "asset ref with the prefix in upper case",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "Asset:alpona-frame-07" },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "asset ref with dots, underscores, hyphens and a leading digit is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "asset:7A_b.c-9" }},
		{name: "asset ref of one character is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Ref = "asset:a" }},
		{name: "image node with a well-formed ref is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Type = carddoc.NodeImage }},
		{name: "image node with a malformed ref",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Type = carddoc.NodeImage; nd(d, 0, 0).Ref = "photo.jpg" },
			want:   []pair{{carddoc.CodeAssetRef, pN1 + "/ref"}}},
		{name: "text node with a ref",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Ref = "asset:alpona-frame-07" },
			want:   []pair{{carddoc.CodeAssetRef, pN3 + "/ref"}}},
		{name: "shape node with a ref",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Ref = "asset:alpona-frame-07" },
			want:   []pair{{carddoc.CodeAssetRef, pN2 + "/ref"}}},

		// B36 shape.path; TestValidateShapePath has the grammar.
		{name: "shape node without a path",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Path = "" },
			want:   []pair{{carddoc.CodeShapePath, pN2 + "/path"}}},
		{name: "text node with a path",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Path = "M0 0L10 0" },
			want:   []pair{{carddoc.CodeShapePath, pN3 + "/path"}}},
		{name: "asset node with a path",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Path = "M0 0L10 0" },
			want:   []pair{{carddoc.CodeShapePath, pN1 + "/path"}}},
		{name: "image node with a path",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Type = carddoc.NodeImage; nd(d, 0, 0).Path = "M0 0L10 0" },
			want:   []pair{{carddoc.CodeShapePath, pN1 + "/path"}}},

		// B38 geometry.invalid
		{name: "at_mm with a NaN component",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).AtMM = &[2]float64{63.5, nan} },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN3 + "/at_mm"}}},
		{name: "at_mm with two non-finite components gives one issue",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).AtMM = &[2]float64{inf, math.Inf(-1)} },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN3 + "/at_mm"}}},
		{name: "box_mm with a NaN origin",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).BoxMM = &[4]float64{nan, 8, 111, 162} },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN1 + "/box_mm"}}},
		{name: "box_mm with a zero width",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).BoxMM = &[4]float64{8, 8, 0, 162} },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN1 + "/box_mm"}}},
		{name: "box_mm with a negative height",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).BoxMM = &[4]float64{8, 8, 111, -162} },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN1 + "/box_mm"}}},
		{name: "box_mm with an infinite width",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).BoxMM = &[4]float64{8, 8, inf, 162} },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN1 + "/box_mm"}}},
		{name: "stroke_mm negative",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).StrokeMM = -0.1 },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN2 + "/stroke_mm"}}},
		{name: "stroke_mm NaN",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).StrokeMM = nan },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN2 + "/stroke_mm"}}},
		{name: "rotate_deg infinite",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).RotateDeg = inf },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN2 + "/rotate_deg"}}},
		{name: "rotate_deg NaN",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).RotateDeg = nan },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN2 + "/rotate_deg"}}},
		{name: "any finite rotation is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).RotateDeg = -725.5 }},
		{name: "opacity negative",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Opacity = f64(-0.1) },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN2 + "/opacity"}}},
		{name: "opacity above one",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Opacity = f64(1.1) },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN2 + "/opacity"}}},
		{name: "opacity NaN",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Opacity = f64(nan) },
			want:   []pair{{carddoc.CodeGeometryInvalid, pN2 + "/opacity"}}},
		{name: "opacity zero is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Opacity = f64(0) }},
		{name: "opacity one is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Opacity = f64(1) }},
		{name: "one issue per offending geometry member",
			mutate: func(d *carddoc.Doc) {
				n := nd(d, 1, 1)
				n.AtMM = &[2]float64{nan, nan}
				n.BoxMM = &[4]float64{0, 0, -1, -1}
				n.StrokeMM = -2
				n.RotateDeg = inf
				n.Opacity = f64(2)
			},
			want: []pair{
				{carddoc.CodeGeometryInvalid, pN4 + "/at_mm"},
				{carddoc.CodeGeometryInvalid, pN4 + "/box_mm"},
				{carddoc.CodeGeometryInvalid, pN4 + "/stroke_mm"},
				{carddoc.CodeGeometryInvalid, pN4 + "/rotate_deg"},
				{carddoc.CodeGeometryInvalid, pN4 + "/opacity"},
			}},
		{name: "a node without at_mm and box_mm is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).AtMM = nil; nd(d, 0, 0).BoxMM = nil }},
		{name: "coordinates outside the card are valid",
			mutate: func(d *carddoc.Doc) {
				nd(d, 1, 0).AtMM = &[2]float64{-500, 9000}
				nd(d, 0, 0).BoxMM = &[4]float64{-40, -40, 5000, 5000}
			}},

		// B39 style.unknown and style.invalid
		{name: "text node style names no style",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Style = "nosuch" + leakMarker },
			want:   []pair{{carddoc.CodeStyleUnknown, pN3 + "/style"}}},
		{name: "shape node style names no style",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Style = "nosuch" },
			want:   []pair{{carddoc.CodeStyleUnknown, pN2 + "/style"}}},
		{name: "a node of any type may name an existing style",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Style = "body" }},
		{name: "a text node without a style is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Style = "" }},
		{name: "style with an empty key",
			mutate: func(d *carddoc.Doc) { d.Styles[""] = carddoc.TextStyle{SizePt: 9} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/"}}},
		{name: "style size negative",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{SizePt: -1} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style size above 2000",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{SizePt: 2000.5} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style size NaN",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{SizePt: nan} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style align unknown",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{Align: "left" + leakMarker} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style align in upper case",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{Align: "Center"} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style leading negative",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{Leading: -1} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style leading infinite",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{Leading: inf} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style tracking NaN",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{TrackingEm: nan} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "style tracking infinite",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{TrackingEm: math.Inf(-1)} },
			want:   []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "a style with several faults gives one issue",
			mutate: func(d *carddoc.Doc) {
				d.Styles["extra"] = carddoc.TextStyle{SizePt: -1, Align: "left", Leading: -1, TrackingEm: nan}
			},
			want: []pair{{carddoc.CodeStyleInvalid, "/styles/extra"}}},
		{name: "an invalid style with an unknown fill gives both issues",
			mutate: func(d *carddoc.Doc) { d.Styles["extra"] = carddoc.TextStyle{Align: "left", Fill: "nosuch"} },
			want: []pair{
				{carddoc.CodeStyleInvalid, "/styles/extra"},
				{carddoc.CodeSwatchUnknown, "/styles/extra/fill"},
			}},
		{name: "style key with a slash and a tilde is escaped",
			mutate: func(d *carddoc.Doc) { d.Styles["h/1~x"] = carddoc.TextStyle{Align: "left", Fill: "nosuch"} },
			want: []pair{
				{carddoc.CodeStyleInvalid, "/styles/h~11~0x"},
				{carddoc.CodeSwatchUnknown, "/styles/h~11~0x/fill"},
			}},
		{name: "the zero style, the three alignments, negative tracking and an unknown font are valid",
			mutate: func(d *carddoc.Doc) {
				d.Styles["zero"] = carddoc.TextStyle{}
				d.Styles["s"] = carddoc.TextStyle{Font: "no-such-face", SizePt: 2000, Align: "start", TrackingEm: -0.05}
				d.Styles["e"] = carddoc.TextStyle{Align: "end", Leading: 0}
				d.Styles["c"] = carddoc.TextStyle{Align: "center"}
			}},
		{name: "style override with an unknown alignment",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).StyleOver = &carddoc.TextStyle{Align: "justify"} },
			want:   []pair{{carddoc.CodeStyleInvalid, pN3 + "/style_over"}}},
		{name: "style override with a negative size on a shape node",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).StyleOver = &carddoc.TextStyle{SizePt: -3} },
			want:   []pair{{carddoc.CodeStyleInvalid, pN2 + "/style_over"}}},
		{name: "an invalid style override with an unknown fill gives both issues",
			mutate: func(d *carddoc.Doc) {
				nd(d, 1, 0).StyleOver = &carddoc.TextStyle{Leading: nan, TrackingEm: inf, Fill: "nosuch"}
			},
			want: []pair{
				{carddoc.CodeStyleInvalid, pN3 + "/style_over"},
				{carddoc.CodeSwatchUnknown, pN3 + "/style_over/fill"},
			}},
		{name: "a partial style override is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).StyleOver = &carddoc.TextStyle{SizePt: 10.5, Fill: "foil"} }},
		{name: "an empty style override is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).StyleOver = &carddoc.TextStyle{} }},

		// B60 copy.slot; TestCopySlots has the table of malformed slots.
		{name: "malformed slot in a referenced copy block",
			mutate: func(d *carddoc.Doc) {
				d.Copy["invite_line"] = carddoc.CopyBlock{Text: "{{fact.Bride}} " + leakMarker, Lang: "en", Approved: true}
			},
			want: []pair{{carddoc.CodeCopySlot, "/copy/invite_line/text"}}},
		{name: "malformed slot in a copy block no node references",
			mutate: func(d *carddoc.Doc) { d.Copy["spare"] = carddoc.CopyBlock{Text: "{{ fact.bride }}"} },
			want:   []pair{{carddoc.CodeCopySlot, "/copy/spare/text"}}},
		{name: "several malformed slots in one block give one issue",
			mutate: func(d *carddoc.Doc) { d.Copy["spare"] = carddoc.CopyBlock{Text: "{{bride}} {{groom}} {{fact.}}"} },
			want:   []pair{{carddoc.CodeCopySlot, "/copy/spare/text"}}},
		{name: "copy key with a slash and a tilde is escaped",
			mutate: func(d *carddoc.Doc) { d.Copy["x/y~z"] = carddoc.CopyBlock{Text: "{{fact.bride", Lang: "EN"} },
			want: []pair{
				{carddoc.CodeCopySlot, "/copy/x~1y~0z/text"},
				{carddoc.CodeLocaleInvalid, "/copy/x~1y~0z/lang"},
			}},
		{name: "a slot for a key that is not required is well-formed",
			mutate: func(d *carddoc.Doc) { d.Copy["spare"] = carddoc.CopyBlock{Text: "{{fact.rsvp_phone_2}}"} }},
		{name: "an empty copy text is valid",
			mutate: func(d *carddoc.Doc) { d.Copy["spare"] = carddoc.CopyBlock{} }},

		// B61 facts.hash
		{name: "facts hash too short",
			mutate: func(d *carddoc.Doc) { d.FactsSHA256 = abFactsHash[:63] },
			want:   []pair{{carddoc.CodeFactsHash, "/facts_sha256"}}},
		{name: "facts hash too long",
			mutate: func(d *carddoc.Doc) { d.FactsSHA256 = abFactsHash + "0" },
			want:   []pair{{carddoc.CodeFactsHash, "/facts_sha256"}}},
		{name: "facts hash in upper case",
			mutate: func(d *carddoc.Doc) { d.FactsSHA256 = strings.ToUpper(abFactsHash) },
			want:   []pair{{carddoc.CodeFactsHash, "/facts_sha256"}}},
		{name: "facts hash with a letter that is not hexadecimal",
			mutate: func(d *carddoc.Doc) { d.FactsSHA256 = "g" + abFactsHash[1:] },
			want:   []pair{{carddoc.CodeFactsHash, "/facts_sha256"}}},
		{name: "facts hash that is not a hash",
			mutate: func(d *carddoc.Doc) { d.FactsSHA256 = "locked" + leakMarker },
			want:   []pair{{carddoc.CodeFactsHash, "/facts_sha256"}}},
		{name: "a 64-digit lower-case hash is valid",
			mutate: func(d *carddoc.Doc) { d.FactsSHA256 = abFactsHash }},
		{name: "an empty hash means the facts are open and is valid",
			mutate: func(d *carddoc.Doc) { d.FactsSHA256 = "" }},
	}
	runValidateCases(t, cases)
}

// TestValidateReportsAllSorted proves AC-04-4: a document with many problems
// reports every one of them (B19), sorted by path byte for byte and then by
// code, so that /layers/10 comes before /layers/2 (B20), without a repeat.
func TestValidateReportsAllSorted(t *testing.T) {
	d := validDoc()
	d.Layers = nil
	for i := range 12 {
		d.Layers = append(d.Layers, carddoc.Layer{
			ID: fmt.Sprintf("K%d", i), Plate: carddoc.PlateProcess, Name: "art",
			Nodes: []carddoc.Node{{ID: fmt.Sprintf("k%d", i), Type: carddoc.NodeShape, Fill: "ink", Path: "M0 0L10 0L10 10Z"}},
		})
	}
	d.ID = ""
	d.Version = 0
	d.Size.BleedMM = -1
	d.Locale.Dir = "up"
	d.Swatches["bad"] = carddoc.Swatch{}
	d.Copy["broken"] = carddoc.CopyBlock{Text: "{{fact.}}"}
	d.FactsSHA256 = "xyz"
	d.Layers[1].ID = ""
	d.Layers[2].Plate = ""
	d.Layers[2].Nodes[0] = carddoc.Node{ID: "k2", Type: carddoc.NodeText, Style: "nosuch"}
	d.Layers[10].Plate = "letterpress"
	d.Layers[10].Nodes[0].Fill = "nosuch"
	d.Layers[11].Nodes[0].ID = "K0"

	want := []pair{
		{carddoc.CodeIDMissing, "/id"},
		{carddoc.CodeVersionInvalid, "/version"},
		{carddoc.CodeSizeInvalid, "/size/bleed_mm"},
		{carddoc.CodeLocaleInvalid, "/locale/dir"},
		{carddoc.CodeSwatchInvalid, "/swatches/bad"},
		{carddoc.CodeCopySlot, "/copy/broken/text"},
		{carddoc.CodeFactsHash, "/facts_sha256"},
		{carddoc.CodeIDMissing, "/layers/1/id"},
		{carddoc.CodeLayerPlate, "/layers/2/plate"},
		{carddoc.CodeTextBinding, "/layers/2/nodes/0"},
		{carddoc.CodeStyleUnknown, "/layers/2/nodes/0/style"},
		{carddoc.CodeLayerPlate, "/layers/10/plate"},
		{carddoc.CodeSwatchUnknown, "/layers/10/nodes/0/fill"},
		{carddoc.CodeIDDuplicate, "/layers/11/nodes/0/id"},
	}

	err := carddoc.Validate(d)
	ve := checkIssues(t, err, want, nil)
	if ve == nil {
		t.Fatalf("Validate returns nil for a document with %d problems", len(want))
	}

	// The exact order: the expected pairs sorted by path, then by code.
	ordered := slices.Clone(want)
	slices.SortFunc(ordered, func(a, b pair) int {
		return cmp.Or(
			bytes.Compare([]byte(a.Path), []byte(b.Path)),
			bytes.Compare([]byte(a.Code), []byte(b.Code)),
		)
	})
	got := pairsOf(ve.Issues)
	if !slices.Equal(got, ordered) {
		t.Errorf("the issues are\n%v\nwant, in this order,\n%v", got, ordered)
	}
	ten := slices.Index(got, pair{carddoc.CodeLayerPlate, "/layers/10/plate"})
	two := slices.Index(got, pair{carddoc.CodeLayerPlate, "/layers/2/plate"})
	if ten < 0 || two < 0 || ten > two {
		t.Errorf("/layers/10/plate is at %d and /layers/2/plate at %d: byte order puts 10 before 2", ten, two)
	}
}

// TestValidateNil proves AC-04-15 (B19): Validate of a nil document is
// ErrNilDoc and not a validation error.
func TestValidateNil(t *testing.T) {
	err := carddoc.Validate(nil)
	if !errors.Is(err, carddoc.ErrNilDoc) {
		t.Fatalf("Validate(nil) = %v, want ErrNilDoc", err)
	}
	var ve *carddoc.ValidationError
	if errors.As(err, &ve) {
		t.Errorf("Validate(nil) is a *ValidationError, want ErrNilDoc only")
	}
}

// TestValidateTextBinding proves AC-04-5: a text node has exactly one of bind
// and copy, bind is a well-formed fact reference, and copy names an existing,
// approved copy block (B31–B34).
func TestValidateTextBinding(t *testing.T) {
	bride := carddoc.FactKey("bride").Ref()
	cases := []validateCase{
		// The valid forms.
		{name: "bind alone is valid"},
		{name: "copy alone is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = ""; nd(d, 2, 0).Copy = "copy.invocation" }},
		{name: "bind to a key that is not required is valid",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = carddoc.FactKey("rsvp_phone_2").Ref() }},
		{name: "two nodes may show the same copy block and the same fact",
			mutate: func(d *carddoc.Doc) {
				nd(d, 1, 1).Copy = "copy.invocation"
				nd(d, 1, 0).Copy = ""
				nd(d, 1, 0).Bind = bride
			}},
		{name: "an unapproved copy block no text node references is valid",
			mutate: func(d *carddoc.Doc) { d.Copy["draft"] = carddoc.CopyBlock{Text: "A draft line", Lang: "en"} }},

		// B31 text.binding
		{name: "text node with both bind and copy",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Copy = "copy.invocation" },
			want:   []pair{{carddoc.CodeTextBinding, pN5}}},
		{name: "text node with neither bind nor copy",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = "" },
			want:   []pair{{carddoc.CodeTextBinding, pN5}}},
		{name: "asset node with a bind",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Bind = bride },
			want:   []pair{{carddoc.CodeTextBinding, pN1}}},
		{name: "asset node with a malformed bind is not a bind_ref issue",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Bind = "bride" },
			want:   []pair{{carddoc.CodeTextBinding, pN1}}},
		{name: "shape node with a copy",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Copy = "copy.invocation" },
			want:   []pair{{carddoc.CodeTextBinding, pN2}}},
		{name: "shape node with a copy that names no block is not a copy_ref issue",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 1).Copy = "copy.nosuch" },
			want:   []pair{{carddoc.CodeTextBinding, pN2}}},
		{name: "image node with a bind",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Type = carddoc.NodeImage; nd(d, 0, 0).Bind = bride },
			want:   []pair{{carddoc.CodeTextBinding, pN1}}},
		{name: "asset node with both bind and copy gives one issue",
			mutate: func(d *carddoc.Doc) { nd(d, 0, 0).Bind = bride; nd(d, 0, 0).Copy = "copy.invocation" },
			want:   []pair{{carddoc.CodeTextBinding, pN1}}},

		// B32 text.bind_ref
		{name: "bind without the prefix",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = "bride" },
			want:   []pair{{carddoc.CodeTextBindRef, pN5 + "/bind"}}},
		{name: "bind with an empty key",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = carddoc.FactPrefix },
			want:   []pair{{carddoc.CodeTextBindRef, pN5 + "/bind"}}},
		{name: "bind with an upper-case key",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = carddoc.FactKey("Bride").Ref() },
			want:   []pair{{carddoc.CodeTextBindRef, pN5 + "/bind"}}},
		{name: "bind with a trailing space",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = bride + " " },
			want:   []pair{{carddoc.CodeTextBindRef, pN5 + "/bind"}}},
		{name: "bind that is a copy reference",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = "copy.invocation" },
			want:   []pair{{carddoc.CodeTextBindRef, pN5 + "/bind"}}},
		{name: "bind that is literal wording",
			mutate: func(d *carddoc.Doc) { nd(d, 2, 0).Bind = "Request the pleasure " + leakMarker },
			want:   []pair{{carddoc.CodeTextBindRef, pN5 + "/bind"}}},

		// B33 text.copy_ref
		{name: "copy without the prefix",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Copy = "invocation" },
			want:   []pair{{carddoc.CodeTextCopyRef, pN3 + "/copy"}}},
		{name: "copy with the prefix only",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Copy = carddoc.CopyPrefix },
			want:   []pair{{carddoc.CodeTextCopyRef, pN3 + "/copy"}}},
		{name: "copy naming a missing block",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Copy = "copy.nosuch" },
			want:   []pair{{carddoc.CodeTextCopyRef, pN3 + "/copy"}}},
		{name: "copy naming a block in another case",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Copy = "copy.Invocation" },
			want:   []pair{{carddoc.CodeTextCopyRef, pN3 + "/copy"}}},
		{name: "copy with a colon instead of the dot",
			mutate: func(d *carddoc.Doc) { nd(d, 1, 0).Copy = "copy:invocation" },
			want:   []pair{{carddoc.CodeTextCopyRef, pN3 + "/copy"}}},
		{name: "copy when the document has no copy block",
			mutate: func(d *carddoc.Doc) {
				d.Copy = nil
				nd(d, 1, 1).Copy = ""
				nd(d, 1, 1).Bind = carddoc.FactKey("groom").Ref()
			},
			want: []pair{{carddoc.CodeTextCopyRef, pN3 + "/copy"}}},

		// B34 copy.unapproved
		{name: "copy naming an unapproved block",
			mutate: func(d *carddoc.Doc) {
				d.Copy["invite_line"] = carddoc.CopyBlock{Text: inviteText, Lang: "en", Approved: false}
			},
			want: []pair{{carddoc.CodeCopyUnapproved, pN4 + "/copy"}}},
		{name: "two nodes naming one unapproved block are both reported",
			mutate: func(d *carddoc.Doc) {
				d.Copy["invocation"] = carddoc.CopyBlock{Text: invocationText}
				nd(d, 1, 1).Copy = "copy.invocation"
			},
			want: []pair{
				{carddoc.CodeCopyUnapproved, pN3 + "/copy"},
				{carddoc.CodeCopyUnapproved, pN4 + "/copy"},
			}},

		// B32–B34 apply whether or not B31 also reports the node.
		{name: "both set, bind malformed and copy missing",
			mutate: func(d *carddoc.Doc) {
				nd(d, 2, 0).Bind = carddoc.FactKey("Bride").Ref()
				nd(d, 2, 0).Copy = "copy.nosuch"
			},
			want: []pair{
				{carddoc.CodeTextBinding, pN5},
				{carddoc.CodeTextBindRef, pN5 + "/bind"},
				{carddoc.CodeTextCopyRef, pN5 + "/copy"},
			}},
		{name: "both set and the copy block unapproved",
			mutate: func(d *carddoc.Doc) {
				d.Copy["draft"] = carddoc.CopyBlock{Text: "A draft line"}
				nd(d, 2, 0).Copy = "copy.draft"
			},
			want: []pair{
				{carddoc.CodeTextBinding, pN5},
				{carddoc.CodeCopyUnapproved, pN5 + "/copy"},
			}},
	}
	runValidateCases(t, cases)
}

// TestValidateShapePath proves AC-04-16: every well-formed example of B37 is
// accepted on a shape node and every malformed one reports shape.path (B36).
func TestValidateShapePath(t *testing.T) {
	type row struct {
		name, path string
		ok         bool
	}
	rows := []row{
		// The well-formed examples of the specification.
		{"closed triangle", "M0 0L10 0L10 10Z", true},
		{"relative commands with commas", "m 1,2 l 3,4 5,6 z", true},
		{"every curve command", "M0,0 C1 2 3 4 5 6 S7 8 9 10 Q1 2 3 4 T5 6 H7 V8", true},
		{"numbers separated by a sign and a dot", "M.5-.5", true},
		{"exponents", "M1e1 2E-1", true},
		// Consequences of the grammar.
		{"whitespace around the data", " \t\nM0 0L1 1\r\f ", true},
		{"every whitespace byte between tokens", "M0\t0\nL1\f1\rZ", true},
		{"a moveto alone", "M0 0", true},
		{"a relative moveto alone", "m0 0", true},
		{"a moveto with two pairs", "M0 0 1 1", true},
		{"a second number starting with a sign", "M10-5", true},
		{"a second number starting with a dot", "M.5.5", true},
		{"explicit plus signs", "M+1+2", true},
		{"a comma with whitespace on both sides", "M 0 , 0 L 1 , 1", true},
		{"a number ending with a dot", "M1. 2.", true},
		{"lower-case curve commands", "m0 0c1 2 3 4 5 6s7 8 9 10q1 2 3 4t5 6h7v8z", true},
		{"repeated horizontal arguments", "M0 0H1 2 3V4 5", true},
		{"two cubic curves in one command", "M0 0C1 2 3 4 5 6 7 8 9 10 11 12", true},
		{"a command after a closepath", "M0 0L1 1ZM2 2L3 3Z", true},

		// The malformed examples of the specification.
		{"empty", "", false},
		{"whitespace only", "   ", false},
		{"lineto first", "L0 0", false},
		{"moveto with one number", "M0", false},
		{"moveto with three numbers", "M0 0 0", false},
		{"lineto without arguments", "M0 0 L", false},
		{"a number after a closepath", "M0 0 Z 1", false},
		{"two commas", "M0,,0", false},
		{"a comma before the first number", "M,0 0", false},
		{"a trailing comma", "M0 0,", false},
		{"an arc", "M0 0 A1 1 0 0 0 2 2", false},
		{"an unknown letter", "M0 0 X", false},
		{"a number that is not finite", "M1e999 0", false},
		// Consequences of the grammar.
		{"a relative arc", "M0 0 a1 1 0 0 0 2 2", false},
		{"closepath first", "Z", false},
		{"a number first", "0 0", false},
		{"horizontal without arguments", "M0 0 H", false},
		{"cubic with five numbers", "M0 0 C1 2 3 4 5", false},
		{"quadratic with six numbers", "M0 0 Q1 2 3 4 5 6", false},
		{"a comma after a command letter", "M0 0 L,1 1", false},
		{"a comma before a command letter", "M0 0,L1 1", false},
		{"a double sign", "M--1 0", false},
		{"a lone dot", "M. 0", false},
		{"an exponent without digits", "M1e 0", false},
		{"a hexadecimal number", "M0x10 0", false},
		{"a unit suffix", "M0mm 0mm", false},
		{"a vertical tab is not whitespace", "M0\v0", false},
		{"wording instead of path data", "a line under the names", false},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			d := validDoc()
			nd(d, 0, 1).Path = r.path
			var want []pair
			if !r.ok {
				want = []pair{{carddoc.CodeShapePath, pN2 + "/path"}}
			}
			checkIssues(t, carddoc.Validate(d), want, nil)
			if r.ok {
				checkRoundTrip(t, d)
			}
		})
	}
}
