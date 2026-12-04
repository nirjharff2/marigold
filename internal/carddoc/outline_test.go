package carddoc_test

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// sampleOutline is the outline of the sample of sheet 11: the nine lines of
// the contract.
const sampleOutline = `card card_0192f3a1 v14 size=127x178 bleed=3 safe=5 lang=bn script=Beng dir=ltr facts=locked
layer L2 process border
  n4 asset asset:alpona-frame-07 fill=ink box=8,8,111,162
layer L4 process text
  n9 text copy.invocation style=invocation at=63.5,24
  n11 text copy.invite_line style=body at=63.5,128
layer L5 foil foil
  n12 text fact:bride style=names at=63.5,104
  n13 text fact:groom style=names at=63.5,116`

// sampleInGo builds the sample of sheet 11 as a Go value, filling its maps in
// an order of its own.
func sampleInGo() *carddoc.Doc {
	d := &carddoc.Doc{
		ID: "card_0192f3a1", Version: 14,
		Size:        carddoc.Size{WMM: 127, HMM: 178, BleedMM: 3, SafeMM: 5},
		Locale:      carddoc.Locale{Lang: "bn", Script: "Beng", Dir: "ltr"},
		Swatches:    map[string]carddoc.Swatch{},
		Styles:      map[string]carddoc.TextStyle{},
		Copy:        map[string]carddoc.CopyBlock{},
		FactsSHA256: abFactsHash,
		Layers: []carddoc.Layer{
			{ID: "L2", Plate: carddoc.PlateProcess, Name: "border", Nodes: []carddoc.Node{
				{ID: "n4", Type: carddoc.NodeAsset, Ref: "asset:alpona-frame-07", BoxMM: &[4]float64{8, 8, 111, 162}, Fill: "ink"},
			}},
			{ID: "L4", Plate: carddoc.PlateProcess, Name: "text", Nodes: []carddoc.Node{
				{ID: "n9", Type: carddoc.NodeText, Copy: "copy.invocation", Style: "invocation", AtMM: &[2]float64{63.5, 24}},
				{ID: "n11", Type: carddoc.NodeText, Copy: "copy.invite_line", Style: "body", AtMM: &[2]float64{63.5, 128}},
			}},
			{ID: "L5", Plate: carddoc.PlateFoil, Name: "foil", Nodes: []carddoc.Node{
				{ID: "n12", Type: carddoc.NodeText, Bind: carddoc.FactKey("bride").Ref(), Style: "names", AtMM: &[2]float64{63.5, 104}},
				{ID: "n13", Type: carddoc.NodeText, Bind: carddoc.FactKey("groom").Ref(), Style: "names", AtMM: &[2]float64{63.5, 116}},
			}},
		},
	}
	d.Copy["invite_line"] = carddoc.CopyBlock{Text: inviteText, Lang: "en", Approved: true}
	d.Copy["invocation"] = carddoc.CopyBlock{Text: invocationText, Lang: "en", Approved: true}
	d.Styles["names"] = carddoc.TextStyle{Font: "noto-serif-bengali-bold", SizePt: 28, Align: "center", TrackingEm: 0.02, Fill: "foil"}
	d.Styles["body"] = carddoc.TextStyle{Font: "noto-serif-bengali-regular", SizePt: 9, Align: "center", Leading: 1.4, Fill: "ink"}
	d.Styles["invocation"] = carddoc.TextStyle{Font: "noto-serif-bengali-regular", SizePt: 11, Align: "center", Fill: "ink"}
	d.Swatches["foil"] = carddoc.Swatch{Spot: "GoldFoil", Preview: "#C9A227"}
	d.Swatches["paper"] = cmyk(0, 3, 10, 0)
	d.Swatches["ink"] = cmyk(22, 100, 88, 28)
	return d
}

// checkLineCount asserts B41: one line for the card, one per layer and one per
// node, and no trailing newline.
func checkLineCount(t *testing.T, d *carddoc.Doc, outline string) {
	t.Helper()
	want := 1 + len(d.Layers)
	for _, l := range d.Layers {
		want += len(l.Nodes)
	}
	if got := len(lines(outline)); got != want {
		t.Errorf("the outline has %d lines, want %d:\n%s", got, want, outline)
	}
	if strings.HasSuffix(outline, "\n") || strings.Contains(outline, "\r") {
		t.Errorf("the outline ends with a newline or holds a carriage return: %q", outline)
	}
}

// TestOutline proves AC-04-9: the outline of the sample is the nine lines of
// the contract, lists every layer and node id, holds no copy text, has at most
// forty lines and is identical for equal documents (B41–B46).
func TestOutline(t *testing.T) {
	t.Run("the sample", func(t *testing.T) {
		d, err := carddoc.Decode(readSample(t))
		if err != nil {
			t.Fatalf("Decode of the sample fails: %v", err)
		}
		got := d.Outline()
		if got != sampleOutline {
			t.Errorf("Outline() =\n%s\nwant\n%s", got, sampleOutline)
		}
		checkLineCount(t, d, got)
		if n := len(lines(got)); n != 9 || n > 40 {
			t.Errorf("the outline has %d lines, want 9 and at most 40", n)
		}
		for _, l := range d.Layers {
			if !strings.Contains(got, "layer "+l.ID+" ") {
				t.Errorf("the outline does not list the layer %q", l.ID)
			}
			for _, n := range l.Nodes {
				if !strings.Contains(got, "\n  "+n.ID+" ") {
					t.Errorf("the outline does not list the node %q", n.ID)
				}
			}
		}
		for _, hidden := range []string{
			invocationText, inviteText, "blessings", "request the pleasure", "{{", // copy text
			abFactsHash, abFactsHash[:12], // hash digits
			"GoldFoil", "#C9A227", "22,100", // swatch values
			"noto-serif", "center", "size_pt", // style content
		} {
			if strings.Contains(got, hidden) {
				t.Errorf("the outline contains %q, which it must not read", hidden)
			}
		}
	})

	t.Run("equal documents have identical outlines", func(t *testing.T) {
		decoded, err := carddoc.Decode(readSample(t))
		if err != nil {
			t.Fatalf("Decode of the sample fails: %v", err)
		}
		built := sampleInGo()
		if !built.Equal(decoded) {
			t.Fatalf("test error: the sample built in Go is not Equal to the decoded sample")
		}
		for name, d := range map[string]*carddoc.Doc{
			"built in Go with another insertion order": built,
			"a clone":                           decoded.Clone(),
			"a clone of a clone":                built.Clone().Clone(),
			"the decoded sample, a second time": decoded,
		} {
			if got := d.Outline(); got != sampleOutline {
				t.Errorf("%s: Outline() =\n%s\nwant\n%s", name, got, sampleOutline)
			}
		}
		round, err := carddoc.Decode(mustEncode(t, built))
		if err != nil {
			t.Fatalf("Decode of the encoding fails: %v", err)
		}
		if got := round.Outline(); got != sampleOutline {
			t.Errorf("after a round trip: Outline() =\n%s\nwant\n%s", got, sampleOutline)
		}
	})

	t.Run("the outline reads nothing but ids, references and positions", func(t *testing.T) {
		base := sampleInGo()
		changed := sampleInGo()
		changed.Copy["invocation"] = carddoc.CopyBlock{Text: "zzq7 other wording", Lang: "hi", Approved: false}
		changed.Copy["extra"] = carddoc.CopyBlock{Text: "zzq7 extra"}
		changed.Swatches["ink"] = carddoc.Swatch{Spot: "Zzq7Spot", Preview: "#123456"}
		changed.Styles["names"] = carddoc.TextStyle{Font: "zzq7-face", SizePt: 77, Align: "end"}
		changed.FactsSHA256 = strings.Repeat("ab", 32)
		n := nd(changed, 0, 0)
		n.StrokeMM = 0.75
		n.Opacity = f64(0.25)
		n.Path = "M7 7L77 77"
		*nd(changed, 1, 0).AtMM = [2]float64{63.5, 24}
		if got, want := changed.Outline(), base.Outline(); got != want {
			t.Errorf("a member the outline must not read changed it:\n%s\nwant\n%s", got, want)
		}
		if got := changed.Outline(); strings.Contains(got, "zzq7") || strings.Contains(got, "Zzq7") || strings.Contains(got, "abab") {
			t.Errorf("the outline shows a copy text, a swatch, a style or the hash:\n%s", got)
		}
	})

	t.Run("the outline does not validate", func(t *testing.T) {
		d := sampleInGo()
		d.Version = -2
		d.Layers[0].Plate = "letterpress"
		nd(d, 2, 0).Copy = "copy.nosuch"
		if carddoc.Validate(d) == nil {
			t.Fatalf("test error: the document is valid")
		}
		got := lines(d.Outline())
		checkLineCount(t, d, d.Outline())
		if got[0] != `card card_0192f3a1 v-2 size=127x178 bleed=3 safe=5 lang=bn script=Beng dir=ltr facts=locked` {
			t.Errorf("header = %q", got[0])
		}
		if got[1] != `layer L2 letterpress border` {
			t.Errorf("layer line = %q", got[1])
		}
		if got[7] != `  n12 text fact:bride copy.nosuch style=names at=63.5,104` {
			t.Errorf("node line = %q", got[7])
		}
	})

	nan := math.NaN()
	negZero := math.Copysign(0, -1)
	one := func(n carddoc.Node) *carddoc.Doc {
		d := workedExample()
		d.Layers[0].Nodes = []carddoc.Node{n}
		return d
	}
	header := func(mutate func(d *carddoc.Doc)) *carddoc.Doc {
		d := workedExample()
		mutate(d)
		return d
	}
	const workedHeader = `card c1 v1 size=127x178 bleed=3 safe=5 lang=en script=Latn dir=ltr facts=open`
	const workedLayer = `layer L1 process art`

	rows := []struct {
		name string
		doc  *carddoc.Doc
		want []string
	}{
		// B43 the header line.
		{"the worked example: facts open, a shape node without a reference",
			workedExample(),
			[]string{workedHeader, workedLayer, `  n1 shape fill=ink`}},
		{"facts locked",
			header(func(d *carddoc.Doc) { d.FactsSHA256 = abFactsHash }),
			[]string{`card c1 v1 size=127x178 bleed=3 safe=5 lang=en script=Latn dir=ltr facts=locked`, workedLayer, `  n1 shape fill=ink`}},
		{"facts locked whatever the hash holds",
			header(func(d *carddoc.Doc) { d.FactsSHA256 = "not a hash" }),
			[]string{`card c1 v1 size=127x178 bleed=3 safe=5 lang=en script=Latn dir=ltr facts=locked`, workedLayer, `  n1 shape fill=ink`}},
		{"sizes are written without an exponent and without trailing zeros",
			header(func(d *carddoc.Doc) { d.Size = carddoc.Size{WMM: 127.5, HMM: 1e21, BleedMM: 0.000001, SafeMM: 2.50} }),
			[]string{`card c1 v1 size=127.5x1000000000000000000000 bleed=0.000001 safe=2.5 lang=en script=Latn dir=ltr facts=open`, workedLayer, `  n1 shape fill=ink`}},
		{"negative zero is written 0",
			header(func(d *carddoc.Doc) {
				d.Size = carddoc.Size{WMM: negZero, HMM: negZero, BleedMM: negZero, SafeMM: negZero}
			}),
			[]string{`card c1 v1 size=0x0 bleed=0 safe=0 lang=en script=Latn dir=ltr facts=open`, workedLayer, `  n1 shape fill=ink`}},
		{"negative sizes keep their sign",
			header(func(d *carddoc.Doc) {
				d.Size = carddoc.Size{WMM: -1.5, HMM: 178, BleedMM: -3, SafeMM: 5}
				d.Version = -7
			}),
			[]string{`card c1 v-7 size=-1.5x178 bleed=-3 safe=5 lang=en script=Latn dir=ltr facts=open`, workedLayer, `  n1 shape fill=ink`}},
		{"the zero document",
			&carddoc.Doc{},
			[]string{`card "" v0 size=0x0 bleed=0 safe=0 lang="" script="" dir="" facts=open`}},
		{"header tokens are quoted when they need it",
			header(func(d *carddoc.Doc) {
				d.ID = "card 7"
				d.Locale = carddoc.Locale{Lang: "bn BD", Script: "Be\tng", Dir: "l/r"}
			}),
			[]string{`card "card 7" v1 size=127x178 bleed=3 safe=5 lang="bn BD" script="Be\tng" dir="l/r" facts=open`, workedLayer, `  n1 shape fill=ink`}},
		{"an id with a line break stays on its line",
			header(func(d *carddoc.Doc) { d.ID = "card\n  n99 text fact:bride" }),
			[]string{`card "card\n  n99 text fact:bride" v1 size=127x178 bleed=3 safe=5 lang=en script=Latn dir=ltr facts=open`, workedLayer, `  n1 shape fill=ink`}},

		// B44 the layer line.
		{"a layer with an empty name",
			header(func(d *carddoc.Doc) { d.Layers[0].Name = "" }),
			[]string{workedHeader, `layer L1 process ""`, `  n1 shape fill=ink`}},
		{"a layer with an empty id and an empty plate",
			header(func(d *carddoc.Doc) { d.Layers[0].ID = ""; d.Layers[0].Plate = "" }),
			[]string{workedHeader, `layer "" "" art`, `  n1 shape fill=ink`}},
		{"a layer name with a space",
			header(func(d *carddoc.Doc) { d.Layers[0].Name = "gold foil" }),
			[]string{workedHeader, `layer L1 process "gold foil"`, `  n1 shape fill=ink`}},
		{"a layer name with a line break",
			header(func(d *carddoc.Doc) { d.Layers[0].Name = "art\nlayer L9 foil fake" }),
			[]string{workedHeader, `layer L1 process "art\nlayer L9 foil fake"`, `  n1 shape fill=ink`}},
		{"a layer name with a quote and a backslash",
			header(func(d *carddoc.Doc) { d.Layers[0].Name = `a"b\c` }),
			[]string{workedHeader, `layer L1 process "a\"b\\c"`, `  n1 shape fill=ink`}},
		{"a layer name in Bangla is quoted as strconv.Quote writes it",
			header(func(d *carddoc.Doc) { d.Layers[0].Name = "সোনালি" }),
			[]string{workedHeader, `layer L1 process ` + strconv.Quote("সোনালি"), `  n1 shape fill=ink`}},
		{"every byte of the token alphabet is written verbatim",
			header(func(d *carddoc.Doc) { d.Layers[0].ID = "Az09_.:-"; d.Layers[0].Name = "a.b:c-d_e" }),
			[]string{workedHeader, `layer Az09_.:- process a.b:c-d_e`, `  n1 shape fill=ink`}},
		{"a layer without nodes",
			header(func(d *carddoc.Doc) {
				d.Layers = append(d.Layers, carddoc.Layer{ID: "L2", Plate: carddoc.PlateEmboss, Name: "blind"})
			}),
			[]string{workedHeader, workedLayer, `  n1 shape fill=ink`, `layer L2 emboss blind`}},
		{"a document without layers",
			header(func(d *carddoc.Doc) { d.Layers = nil }),
			[]string{workedHeader}},

		// B45 the node line.
		{"a node with nothing but an id and a type",
			one(carddoc.Node{ID: "n2", Type: carddoc.NodeShape}),
			[]string{workedHeader, workedLayer, `  n2 shape`}},
		{"a node with an empty id and an empty type",
			one(carddoc.Node{}),
			[]string{workedHeader, workedLayer, `  "" ""`}},
		{"every field of a node, in order",
			one(carddoc.Node{
				ID: "n1", Type: carddoc.NodeText,
				Bind: carddoc.FactKey("bride").Ref(), Copy: "copy.a", Ref: "asset:x", Style: "s",
				StyleOver: &carddoc.TextStyle{SizePt: 10, Fill: "foil"},
				AtMM:      &[2]float64{63.5, 24}, BoxMM: &[4]float64{1, 2, 3, 4},
				Fill: "ink", Stroke: "foil", StrokeMM: 0.25, Path: "M0 0", RotateDeg: -90, Opacity: f64(0.5),
			}),
			[]string{workedHeader, workedLayer, `  n1 text fact:bride copy.a asset:x style=s over fill=ink stroke=foil at=63.5,24 box=1,2,3,4 rot=-90`}},
		{"over for an empty style override",
			one(carddoc.Node{ID: "n1", Type: carddoc.NodeText, Copy: "copy.a", StyleOver: &carddoc.TextStyle{}}),
			[]string{workedHeader, workedLayer, `  n1 text copy.a over`}},
		{"stroke without fill",
			one(carddoc.Node{ID: "n1", Type: carddoc.NodeShape, Stroke: "ink", StrokeMM: 0.5, Path: "M0 0L1 1"}),
			[]string{workedHeader, workedLayer, `  n1 shape stroke=ink`}},
		{"box on an image node",
			one(carddoc.Node{ID: "n1", Type: carddoc.NodeImage, Ref: "asset:photo-1", BoxMM: &[4]float64{0.5, -3, 111.25, 162}}),
			[]string{workedHeader, workedLayer, `  n1 image asset:photo-1 box=0.5,-3,111.25,162`}},
		{"a fractional rotation",
			one(carddoc.Node{ID: "n1", Type: carddoc.NodeShape, RotateDeg: 12.5}),
			[]string{workedHeader, workedLayer, `  n1 shape rot=12.5`}},
		{"at and box at the origin are written",
			one(carddoc.Node{ID: "n1", Type: carddoc.NodeShape, AtMM: &[2]float64{}, BoxMM: &[4]float64{}}),
			[]string{workedHeader, workedLayer, `  n1 shape at=0,0 box=0,0,0,0`}},
		{"negative zero in a position is written 0",
			one(carddoc.Node{ID: "n1", Type: carddoc.NodeShape, AtMM: &[2]float64{negZero, 5}, BoxMM: &[4]float64{negZero, negZero, 1, 1}}),
			[]string{workedHeader, workedLayer, `  n1 shape at=0,5 box=0,0,1,1`}},
		{"node tokens are quoted when they need it",
			one(carddoc.Node{ID: "n 1", Type: "te xt", Bind: "not a ref", Copy: "copy missing", Ref: "a b", Style: "my style", Fill: "in k", Stroke: "fo=il"}),
			[]string{workedHeader, workedLayer, `  "n 1" "te xt" "not a ref" "copy missing" "a b" style="my style" fill="in k" stroke="fo=il"`}},
		{"a node id with a line break stays on its line",
			one(carddoc.Node{ID: "n1\nlayer L9 foil fake", Type: carddoc.NodeShape}),
			[]string{workedHeader, workedLayer, `  "n1\nlayer L9 foil fake" shape`}},
		{"a bind holding wording is quoted, never split over lines",
			one(carddoc.Node{ID: "n1", Type: carddoc.NodeText, Bind: "two\r\nlines"}),
			[]string{workedHeader, workedLayer, `  n1 text "two\r\nlines"`}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got := r.doc.Outline()
			if want := strings.Join(r.want, "\n"); got != want {
				t.Errorf("Outline() =\n%s\nwant\n%s", got, want)
			}
			checkLineCount(t, r.doc, got)
			if again := r.doc.Outline(); again != got {
				t.Errorf("two calls give different outlines")
			}
			if c := r.doc.Clone(); c.Outline() != got {
				t.Errorf("the clone has another outline:\n%s", c.Outline())
			}
		})
	}

	t.Run("non-finite numbers do not break the line structure", func(t *testing.T) {
		d := one(carddoc.Node{ID: "n1", Type: carddoc.NodeShape, AtMM: &[2]float64{nan, math.Inf(1)}, RotateDeg: math.Inf(-1)})
		d.Size.WMM = nan
		checkLineCount(t, d, d.Outline())
	})

	t.Run("a large document has one line per layer and node", func(t *testing.T) {
		d := workedExample()
		d.Layers = nil
		var ids []string
		for i := range 30 {
			l := carddoc.Layer{ID: "L" + strconv.Itoa(i), Plate: carddoc.PlateProcess, Name: "art"}
			for j := range i % 4 {
				id := "n" + strconv.Itoa(i) + "_" + strconv.Itoa(j)
				ids = append(ids, id)
				l.Nodes = append(l.Nodes, carddoc.Node{ID: id, Type: carddoc.NodeShape, Fill: "ink", Path: "M0 0L1 1"})
			}
			d.Layers = append(d.Layers, l)
		}
		got := d.Outline()
		checkLineCount(t, d, got)
		var listed []string
		for _, line := range lines(got) {
			if rest, ok := strings.CutPrefix(line, "  "); ok {
				listed = append(listed, strings.Fields(rest)[0])
			}
		}
		if !slices.Equal(listed, ids) {
			t.Errorf("the node lines list %v, want the nodes in document order %v", listed, ids)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		var d *carddoc.Doc
		if got := d.Outline(); got != "" {
			t.Errorf("Outline of a nil document = %q, want empty", got)
		}
	})
}
