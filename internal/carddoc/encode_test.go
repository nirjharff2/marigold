package carddoc_test

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// mustEncode returns the canonical bytes of d.
func mustEncode(t *testing.T, d *carddoc.Doc) []byte {
	t.Helper()
	enc, err := d.Encode()
	if err != nil {
		t.Fatalf("Encode fails: %v", err)
	}
	return enc
}

// orderedDoc builds one fixed document, inserting the entries of its three
// maps in the order given. The content does not depend on the order.
func orderedDoc(order []int) *carddoc.Doc {
	names := []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel", "india", "juliet"}
	d := validDoc()
	d.Swatches = map[string]carddoc.Swatch{}
	d.Styles = map[string]carddoc.TextStyle{}
	d.Copy = map[string]carddoc.CopyBlock{}
	for _, i := range order {
		name := names[i]
		d.Swatches[name] = cmyk(float64(i), float64(10*i), 100-float64(i), 0.5)
		d.Styles[name] = carddoc.TextStyle{Font: "face-" + name, SizePt: 8 + float64(i)/2, Align: "center", Fill: name}
		d.Copy[name] = carddoc.CopyBlock{Text: "Line " + name, Lang: "en", Approved: i%2 == 0}
	}
	// The entries the nodes of validDoc reference, always inserted last or first
	// according to the direction of the order.
	fixed := func() {
		d.Swatches["ink"] = cmyk(22, 100, 88, 28)
		d.Swatches["paper"] = cmyk(0, 3, 10, 0)
		d.Swatches["foil"] = carddoc.Swatch{Spot: "GoldFoil", Preview: "#C9A227"}
		d.Styles["body"] = carddoc.TextStyle{SizePt: 9, Fill: "ink"}
		d.Styles["names"] = carddoc.TextStyle{SizePt: 28, Fill: "foil"}
		d.Copy["invocation"] = carddoc.CopyBlock{Text: invocationText, Lang: "en", Approved: true}
		d.Copy["invite_line"] = carddoc.CopyBlock{Text: inviteText, Lang: "en", Approved: true}
	}
	fixed()
	return d
}

// TestEncodeDeterministic proves AC-04-3: documents with the same content,
// built with different map insertion orders, encode to identical bytes, and
// two calls on one document agree (B10, B11).
func TestEncodeDeterministic(t *testing.T) {
	forward := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	backward := slices.Clone(forward)
	slices.Reverse(backward)

	want := mustEncode(t, orderedDoc(forward))
	if got := mustEncode(t, orderedDoc(backward)); !bytes.Equal(got, want) {
		t.Fatalf("the insertion order changes the encoding\nforward:  %s\nbackward: %s", want, got)
	}

	// The keys of each map appear in ascending order.
	text := string(want)
	last := -1
	for _, name := range []string{"alpha", "bravo", "charlie", "delta", "echo", "foil", "foxtrot", "golf", "hotel", "india", "ink", "juliet", "paper"} {
		at := strings.Index(text, `"`+name+`":{`)
		if at < 0 {
			t.Fatalf("the swatch %q is not in the encoding: %s", name, text)
		}
		if at < last {
			t.Errorf("the swatch %q is written before a smaller key", name)
		}
		last = at
	}

	rng := rand.New(rand.NewPCG(4, 2027))
	for i := range 50 {
		order := slices.Clone(forward)
		rng.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
		d := orderedDoc(order)
		first := mustEncode(t, d)
		second := mustEncode(t, d)
		if !bytes.Equal(first, second) {
			t.Fatalf("round %d: two calls on one document differ\n%s\n%s", i, first, second)
		}
		if !bytes.Equal(first, want) {
			t.Fatalf("round %d: the order %v changes the encoding\nwant: %s\ngot:  %s", i, order, want, first)
		}
		if !d.Equal(orderedDoc(backward)) {
			t.Fatalf("round %d: documents with the same content are not Equal", i)
		}
	}
	if err := carddoc.Validate(orderedDoc(forward)); err != nil {
		t.Errorf("the document of this test is not valid: %v", err)
	}
}

// TestEncode proves AC-04-15: the worked example encodes to the exact bytes of
// the contract, the canonical form follows B10 member by member, an invalid but
// representable document encodes, and a non-finite number, invalid UTF-8 and a
// nil receiver fail with ErrEncode and ErrNilDoc (B12).
func TestEncode(t *testing.T) {
	const emptySize = `"size":{"w_mm":0,"h_mm":0,"bleed_mm":0,"safe_mm":0}`
	const emptyLocale = `"locale":{"lang":"","script":"","dir":""}`
	exact := []struct {
		name string
		doc  *carddoc.Doc
		want string
	}{
		{"the worked example", workedExample(), workedExampleJSON},
		{"the zero document keeps swatches and layers",
			&carddoc.Doc{},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{},"layers":[]}`},
		{"empty collections are written, nil styles and copy are not",
			&carddoc.Doc{Swatches: map[string]carddoc.Swatch{}, Layers: []carddoc.Layer{}},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{},"layers":[]}`},
		{"empty non-nil styles and copy are written",
			&carddoc.Doc{Styles: map[string]carddoc.TextStyle{}, Copy: map[string]carddoc.CopyBlock{}},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{},"styles":{},"copy":{},"layers":[]}`},
		{"a layer always has nodes",
			&carddoc.Doc{Layers: []carddoc.Layer{{ID: "L1", Plate: carddoc.PlateFoil}, {ID: "L2", Nodes: []carddoc.Node{}}}},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{},"layers":[{"id":"L1","plate":"foil","name":"","nodes":[]},{"id":"L2","plate":"","name":"","nodes":[]}]}`},
		{"a node always has id and type",
			&carddoc.Doc{Layers: []carddoc.Layer{{Nodes: []carddoc.Node{{}}}}},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{},"layers":[{"id":"","plate":"","name":"","nodes":[{"id":"","type":""}]}]}`},
		{"a copy block always has text and approved",
			&carddoc.Doc{Copy: map[string]carddoc.CopyBlock{"b": {}, "a": {Text: "Line", Lang: "en", Approved: true}}},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{},"copy":{"a":{"text":"Line","lang":"en","approved":true},"b":{"text":"","approved":false}},"layers":[]}`},
		{"map keys ascend in byte order and the facts hash follows copy",
			&carddoc.Doc{
				ID: "c2", Version: 7,
				Swatches: map[string]carddoc.Swatch{
					"b":  {Spot: "GoldFoil", Preview: "#C9A227"},
					"a1": cmyk(0.5, 12.25, 100, 0),
					"a":  {},
					"C":  {Spot: "Blind"},
				},
				Styles:      map[string]carddoc.TextStyle{"z": {}, "y": {Font: "f", SizePt: 9.5, Align: "end", Leading: 1.2, TrackingEm: -0.01, Fill: "a"}},
				FactsSHA256: abFactsHash,
			},
			`{"id":"c2","version":7,` + emptySize + `,` + emptyLocale +
				`,"swatches":{"C":{"spot":"Blind"},"a":{},"a1":{"cmyk":[0.5,12.25,100,0]},"b":{"spot":"GoldFoil","preview":"#C9A227"}}` +
				`,"styles":{"y":{"font":"f","size_pt":9.5,"align":"end","leading":1.2,"tracking_em":-0.01,"fill":"a"},"z":{}}` +
				`,"facts_sha256":"` + abFactsHash + `","layers":[]}`},
		{"every member of a node, in declaration order",
			&carddoc.Doc{Layers: []carddoc.Layer{{ID: "L1", Plate: carddoc.PlateEmboss, Name: "all", Nodes: []carddoc.Node{{
				ID: "n1", Type: carddoc.NodeImage,
				Bind: "fact:venue", Copy: "copy.a", Ref: "asset:x", Style: "s",
				StyleOver: &carddoc.TextStyle{SizePt: 10},
				AtMM:      &[2]float64{63.5, 24}, BoxMM: &[4]float64{1, 2, 3, 4},
				Fill: "ink", Stroke: "foil", StrokeMM: 0.25, Path: "M0 0", RotateDeg: -90, Opacity: f64(0.5),
			}}}}},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{},"layers":[{"id":"L1","plate":"emboss","name":"all","nodes":[` +
				`{"id":"n1","type":"image","bind":"fact:venue","copy":"copy.a","ref":"asset:x","style":"s","style_over":{"size_pt":10},` +
				`"at_mm":[63.5,24],"box_mm":[1,2,3,4],"fill":"ink","stroke":"foil","stroke_mm":0.25,"path":"M0 0","rotate_deg":-90,"opacity":0.5}]}]}`},
		{"a non-nil pointer is written even when it points to a zero value",
			&carddoc.Doc{
				Swatches: map[string]carddoc.Swatch{"k": cmyk(0, 0, 0, 0)},
				Layers: []carddoc.Layer{{Nodes: []carddoc.Node{{
					ID: "n1", Type: carddoc.NodeShape,
					StyleOver: &carddoc.TextStyle{}, AtMM: &[2]float64{}, BoxMM: &[4]float64{}, Opacity: f64(0),
				}}}},
			},
			`{"id":"","version":0,` + emptySize + `,` + emptyLocale + `,"swatches":{"k":{"cmyk":[0,0,0,0]}},"layers":[{"id":"","plate":"","name":"","nodes":[` +
				`{"id":"n1","type":"shape","style_over":{},"at_mm":[0,0],"box_mm":[0,0,0,0],"opacity":0}]}]}`},
		{"numbers are the shortest text that reads back",
			&carddoc.Doc{Version: -3, Size: carddoc.Size{WMM: 127, HMM: 177.8, BleedMM: 0.1, SafeMM: 0.001}},
			`{"id":"","version":-3,"size":{"w_mm":127,"h_mm":177.8,"bleed_mm":0.1,"safe_mm":0.001},` + emptyLocale + `,"swatches":{},"layers":[]}`},
	}
	for _, tc := range exact {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.doc.Encode()
			if err != nil {
				t.Fatalf("Encode fails: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("Encode =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}

	t.Run("the encoding is compact", func(t *testing.T) {
		got := mustEncode(t, validDoc())
		if bytes.ContainsAny(got, "\n\r\t") {
			t.Errorf("the encoding contains a line break or a tab: %s", got)
		}
		if bytes.HasSuffix(got, []byte("\n")) {
			t.Errorf("the encoding ends with a newline")
		}
		if bytes.Contains(got, []byte(`": `)) || bytes.Contains(got, []byte(`, "`)) {
			t.Errorf("the encoding has whitespace outside strings: %s", got)
		}
	})

	t.Run("an invalid document that is representable encodes", func(t *testing.T) {
		d := validDoc()
		d.Version = 0
		d.Layers[0].Plate = "letterpress"
		nd(d, 2, 0).Copy = "copy.nosuch"
		if err := carddoc.Validate(d); err == nil {
			t.Fatalf("test error: the document is valid")
		}
		got := mustEncode(t, d)
		if !bytes.Contains(got, []byte(`"version":0,`)) || !bytes.Contains(got, []byte(`"plate":"letterpress"`)) {
			t.Errorf("the encoding does not carry the invalid members: %s", got)
		}
	})

	failures := []struct {
		name   string
		mutate func(d *carddoc.Doc)
	}{
		{"NaN in at_mm", func(d *carddoc.Doc) { nd(d, 1, 0).AtMM = &[2]float64{math.NaN(), 24} }},
		{"infinite width", func(d *carddoc.Doc) { d.Size.WMM = math.Inf(1) }},
		{"negative infinite bleed", func(d *carddoc.Doc) { d.Size.BleedMM = math.Inf(-1) }},
		{"NaN in a cmyk", func(d *carddoc.Doc) { d.Swatches["ink"] = cmyk(0, math.NaN(), 0, 0) }},
		{"NaN opacity", func(d *carddoc.Doc) { nd(d, 0, 0).Opacity = f64(math.NaN()) }},
		{"infinite size_pt in a style", func(d *carddoc.Doc) { d.Styles["body"] = carddoc.TextStyle{SizePt: math.Inf(1)} }},
		{"NaN in a style override", func(d *carddoc.Doc) { nd(d, 1, 0).StyleOver = &carddoc.TextStyle{Leading: math.NaN()} }},
		{"invalid UTF-8 in the id", func(d *carddoc.Doc) { d.ID = "card\xff" }},
		{"invalid UTF-8 in a copy text", func(d *carddoc.Doc) { d.Copy["invocation"] = carddoc.CopyBlock{Text: "With\xc3\x28", Approved: true} }},
		{"invalid UTF-8 in a map key", func(d *carddoc.Doc) { d.Swatches["in\xffk"] = cmyk(0, 0, 0, 100) }},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			d := validDoc()
			tc.mutate(d)
			got, err := d.Encode()
			if !errors.Is(err, carddoc.ErrEncode) {
				t.Fatalf("Encode = %q, %v; want ErrEncode", got, err)
			}
			if got != nil {
				t.Errorf("Encode returns %d bytes together with the error", len(got))
			}
			if errors.Is(err, carddoc.ErrNilDoc) {
				t.Errorf("the error is also ErrNilDoc: %v", err)
			}
		})
	}

	t.Run("nil receiver", func(t *testing.T) {
		var d *carddoc.Doc
		got, err := d.Encode()
		if !errors.Is(err, carddoc.ErrNilDoc) {
			t.Fatalf("Encode of a nil document = %q, %v; want ErrNilDoc", got, err)
		}
		if got != nil {
			t.Errorf("Encode of a nil document returns bytes")
		}
	})

	t.Run("wording in another script survives the round trip", func(t *testing.T) {
		d := validDoc()
		// Wording, not a fact: the blessing line of a Bangla and of an Urdu card.
		d.Copy["invocation"] = carddoc.CopyBlock{Text: "শুভ বিবাহ", Lang: "bn", Approved: true}
		d.Copy["dua"] = carddoc.CopyBlock{Text: "بسم اللہ <&> \"\\ ", Lang: "ur", Approved: true}
		d.Layers[0].Name = "आर्ट"
		checkRoundTrip(t, d)
		back, err := carddoc.Decode(mustEncode(t, d))
		if err != nil {
			t.Fatalf("Decode fails: %v", err)
		}
		if back.Copy["invocation"].Text != "শুভ বিবাহ" || back.Copy["dua"].Text != d.Copy["dua"].Text || back.Layers[0].Name != "आर्ट" {
			t.Errorf("the wording changed in the round trip: %+v", back.Copy)
		}
	})
}

// TestEqual proves AC-04-15: Equal is the equality of canonical encodings, for
// nil documents and for nil and empty collections, as B14 lists.
func TestEqual(t *testing.T) {
	var nilDoc *carddoc.Doc
	unencodable := func() *carddoc.Doc {
		d := validDoc()
		d.Size.WMM = math.NaN()
		return d
	}
	with := func(mutate func(d *carddoc.Doc)) *carddoc.Doc {
		d := validDoc()
		mutate(d)
		return d
	}
	bare := func(mutate func(d *carddoc.Doc)) *carddoc.Doc {
		d := workedExample()
		mutate(d)
		return d
	}
	self := unencodable()

	cases := []struct {
		name string
		a, b *carddoc.Doc
		want bool
	}{
		{"both nil", nilDoc, nil, true},
		{"nil and a document", nilDoc, validDoc(), false},
		{"a document and nil", validDoc(), nil, false},
		{"the same content built twice", validDoc(), validDoc(), true},
		{"the same content with another insertion order", orderedDoc([]int{0, 1, 2, 3}), orderedDoc([]int{3, 2, 1, 0}), true},
		{"another version", validDoc(), with(func(d *carddoc.Doc) { d.Version++ }), false},
		{"another node position", validDoc(), with(func(d *carddoc.Doc) { nd(d, 1, 0).AtMM[1] = 24.5 }), false},
		{"another swatch value", validDoc(), with(func(d *carddoc.Doc) { d.Swatches["ink"].CMYK[3] = 29 }), false},
		{"another copy approval", validDoc(), with(func(d *carddoc.Doc) {
			d.Copy["invocation"] = carddoc.CopyBlock{Text: invocationText, Lang: "en"}
		}), false},
		{"layers in another order", validDoc(), with(func(d *carddoc.Doc) { slices.Reverse(d.Layers) }), false},
		{"a nil pointer and a pointer to zero", validDoc(), with(func(d *carddoc.Doc) { nd(d, 0, 1).Opacity = f64(0) }), false},
		{"an unencodable document and itself", self, self, false},
		{"two unencodable documents", unencodable(), unencodable(), false},
		{"an unencodable document and a valid one", unencodable(), validDoc(), false},
		{"a valid document and an unencodable one", validDoc(), unencodable(), false},
		{"nil and empty styles differ",
			bare(func(d *carddoc.Doc) { d.Styles = nil }),
			bare(func(d *carddoc.Doc) { d.Styles = map[string]carddoc.TextStyle{} }), false},
		{"nil and empty copy differ",
			bare(func(d *carddoc.Doc) { d.Copy = nil }),
			bare(func(d *carddoc.Doc) { d.Copy = map[string]carddoc.CopyBlock{} }), false},
		{"nil and empty swatches are equal",
			bare(func(d *carddoc.Doc) { d.Swatches = nil }),
			bare(func(d *carddoc.Doc) { d.Swatches = map[string]carddoc.Swatch{} }), true},
		{"nil and empty layers are equal",
			bare(func(d *carddoc.Doc) { d.Layers = nil }),
			bare(func(d *carddoc.Doc) { d.Layers = []carddoc.Layer{} }), true},
		{"nil and empty nodes are equal",
			bare(func(d *carddoc.Doc) { d.Layers[0].Nodes = nil }),
			bare(func(d *carddoc.Doc) { d.Layers[0].Nodes = []carddoc.Node{} }), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.a.Equal(tc.b); got != tc.want {
				t.Errorf("a.Equal(b) = %t, want %t", got, tc.want)
			}
			if got := tc.b.Equal(tc.a); got != tc.want {
				t.Errorf("b.Equal(a) = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestNodeLookup proves AC-04-15: Node returns pointers into the document to
// the first node with the id, and nil, nil, false for an unknown id, a layer
// id, the empty id and a nil receiver (B16).
func TestNodeLookup(t *testing.T) {
	t.Run("pointers into the document", func(t *testing.T) {
		d := validDoc()
		layer, node, ok := d.Node("n4")
		if !ok || layer == nil || node == nil {
			t.Fatalf("Node(n4) = %v, %v, %t; want the node", layer, node, ok)
		}
		if layer != &d.Layers[1] || node != &d.Layers[1].Nodes[1] {
			t.Fatalf("Node(n4) does not return pointers into the document")
		}
		if layer.ID != "L2" || node.ID != "n4" || node.Copy != "copy.invite_line" {
			t.Errorf("Node(n4) returns the node %q of the layer %q", node.ID, layer.ID)
		}
		node.Style = "names"
		layer.Name = "renamed"
		if d.Layers[1].Nodes[1].Style != "names" || d.Layers[1].Name != "renamed" {
			t.Errorf("writing through the pointers does not change the document")
		}
		_, again, _ := d.Node("n4")
		if again == nil || again.Style != "names" {
			t.Errorf("a second lookup does not read back the change")
		}
	})
	t.Run("every node of the document is found on its layer", func(t *testing.T) {
		d := validDoc()
		for i := range d.Layers {
			for j := range d.Layers[i].Nodes {
				id := d.Layers[i].Nodes[j].ID
				layer, node, ok := d.Node(id)
				if !ok || layer != &d.Layers[i] || node != &d.Layers[i].Nodes[j] {
					t.Errorf("Node(%q) does not return the node %d of the layer %d", id, j, i)
				}
			}
		}
	})
	t.Run("the first match of a duplicated id", func(t *testing.T) {
		d := validDoc()
		nd(d, 1, 1).ID = "dup"
		nd(d, 2, 0).ID = "dup"
		layer, node, ok := d.Node("dup")
		if !ok || layer != &d.Layers[1] || node != &d.Layers[1].Nodes[1] {
			t.Errorf("Node(dup) does not return the first node in document order")
		}
	})
	t.Run("a node whose id equals an earlier layer id is still found", func(t *testing.T) {
		d := validDoc()
		nd(d, 2, 0).ID = "L1"
		layer, node, ok := d.Node("L1")
		if !ok || layer != &d.Layers[2] || node != &d.Layers[2].Nodes[0] {
			t.Errorf("Node(L1) does not return the node with that id")
		}
	})
	t.Run("not found", func(t *testing.T) {
		var nilDoc *carddoc.Doc
		sample, err := carddoc.Decode(readSample(t))
		if err != nil {
			t.Fatalf("Decode of the sample fails: %v", err)
		}
		withEmpty := validDoc()
		nd(withEmpty, 0, 0).ID = ""
		for name, tc := range map[string]struct {
			doc *carddoc.Doc
			id  string
		}{
			"unknown id":                          {validDoc(), "n99"},
			"layer id":                            {validDoc(), "L2"},
			"layer id of the sample":              {sample, "L2"},
			"document id":                         {validDoc(), "card_t1"},
			"id in another case":                  {validDoc(), "N1"},
			"empty id":                            {validDoc(), ""},
			"empty id when a node has no id":      {withEmpty, ""},
			"nil receiver":                        {nilDoc, "n1"},
			"nil receiver and empty id":           {nilDoc, ""},
			"document without layers":             {&carddoc.Doc{}, "n1"},
			"id with surrounding space":           {validDoc(), " n1 "},
			"a copy reference is not a node id":   {validDoc(), "copy.invocation"},
			"a style name is not a node id":       {validDoc(), "body"},
			"a swatch name is not a node id":      {validDoc(), "ink"},
			"an asset reference is not a node id": {validDoc(), "asset:alpona-frame-07"},
		} {
			layer, node, ok := tc.doc.Node(tc.id)
			if ok || layer != nil || node != nil {
				t.Errorf("%s: Node(%q) = %v, %v, %t; want nil, nil, false", name, tc.id, layer, node, ok)
			}
		}
	})
}

// richDoc is validDoc with every pointer member set on at least one node.
func richDoc() *carddoc.Doc {
	d := validDoc()
	n := nd(d, 1, 0)
	n.StyleOver = &carddoc.TextStyle{SizePt: 10, Fill: "foil"}
	n.BoxMM = &[4]float64{10, 20, 107, 12}
	n.Opacity = f64(0.8)
	n.RotateDeg = 2.5
	return d
}

// TestClone proves AC-04-10: a clone is Equal to the original and shares no
// mutable memory with it, so that no change to the clone reaches the original
// (B15).
func TestClone(t *testing.T) {
	mutations := []struct {
		name   string
		mutate func(c *carddoc.Doc)
	}{
		{"scalar members", func(c *carddoc.Doc) {
			c.ID, c.Version, c.FactsSHA256 = "other", 99, abFactsHash
			c.Size.WMM, c.Locale.Dir = 100, "rtl"
		}},
		{"a layer", func(c *carddoc.Doc) { c.Layers[0].Name = "changed"; c.Layers[2].Plate = carddoc.PlateEmboss }},
		{"a layer replaced", func(c *carddoc.Doc) { c.Layers[1] = carddoc.Layer{ID: "LX", Plate: carddoc.PlateFoil} }},
		{"a layer deleted", func(c *carddoc.Doc) { c.Layers = slices.Delete(c.Layers, 0, 1) }},
		{"a layer added", func(c *carddoc.Doc) {
			c.Layers = append(c.Layers[:2], carddoc.Layer{ID: "LX", Plate: carddoc.PlateFoil})
		}},
		{"layers reordered", func(c *carddoc.Doc) { slices.Reverse(c.Layers) }},
		{"a node", func(c *carddoc.Doc) {
			n := nd(c, 1, 0)
			n.ID, n.Type, n.Copy, n.Bind, n.Style, n.Fill = "nx", carddoc.NodeShape, "", "x", "names", "paper"
			n.StrokeMM, n.RotateDeg, n.Path = 3, 45, "M0 0"
		}},
		{"a node replaced", func(c *carddoc.Doc) { c.Layers[0].Nodes[1] = carddoc.Node{ID: "nx", Type: carddoc.NodeImage} }},
		{"a node deleted", func(c *carddoc.Doc) { c.Layers[1].Nodes = slices.Delete(c.Layers[1].Nodes, 0, 1) }},
		{"a node added", func(c *carddoc.Doc) {
			c.Layers[1].Nodes = append(c.Layers[1].Nodes[:1], carddoc.Node{ID: "nx", Type: carddoc.NodeShape})
		}},
		{"nodes reordered", func(c *carddoc.Doc) { slices.Reverse(c.Layers[1].Nodes) }},
		{"a swatch replaced", func(c *carddoc.Doc) { c.Swatches["ink"] = carddoc.Swatch{Spot: "Blind"} }},
		{"a swatch added", func(c *carddoc.Doc) { c.Swatches["new"] = cmyk(1, 2, 3, 4) }},
		{"a swatch deleted", func(c *carddoc.Doc) { delete(c.Swatches, "paper") }},
		{"the array behind a cmyk", func(c *carddoc.Doc) { c.Swatches["ink"].CMYK[0] = 99; c.Swatches["paper"].CMYK[3] = 50 }},
		{"a style replaced", func(c *carddoc.Doc) { c.Styles["body"] = carddoc.TextStyle{SizePt: 40} }},
		{"a style added", func(c *carddoc.Doc) { c.Styles["new"] = carddoc.TextStyle{SizePt: 40} }},
		{"a style deleted", func(c *carddoc.Doc) { delete(c.Styles, "names") }},
		{"a copy block replaced", func(c *carddoc.Doc) { c.Copy["invocation"] = carddoc.CopyBlock{Text: "Changed"} }},
		{"a copy block added", func(c *carddoc.Doc) { c.Copy["new"] = carddoc.CopyBlock{Text: "Added", Approved: true} }},
		{"a copy block deleted", func(c *carddoc.Doc) { delete(c.Copy, "invite_line") }},
		{"the array behind at_mm", func(c *carddoc.Doc) { nd(c, 1, 0).AtMM[0] = 1; nd(c, 2, 0).AtMM[1] = 2 }},
		{"the array behind box_mm", func(c *carddoc.Doc) { nd(c, 0, 0).BoxMM[2] = 1; nd(c, 1, 0).BoxMM[3] = 2 }},
		{"the struct behind style_over", func(c *carddoc.Doc) {
			nd(c, 1, 0).StyleOver.SizePt = 99
			nd(c, 1, 0).StyleOver.Fill = "paper"
		}},
		{"the number behind opacity", func(c *carddoc.Doc) { *nd(c, 1, 0).Opacity = 0.1 }},
		{"pointers set to nil", func(c *carddoc.Doc) {
			n := nd(c, 1, 0)
			n.StyleOver, n.AtMM, n.BoxMM, n.Opacity = nil, nil, nil, nil
		}},
		{"maps and layers cleared", func(c *carddoc.Doc) {
			clear(c.Swatches)
			clear(c.Styles)
			clear(c.Copy)
			clear(c.Layers)
		}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			orig := richDoc()
			before := mustEncode(t, orig)

			c := orig.Clone()
			if c == nil {
				t.Fatalf("Clone returns nil")
			}
			if c == orig {
				t.Fatalf("Clone returns the receiver")
			}
			if !c.Equal(orig) || !orig.Equal(c) {
				t.Fatalf("the clone is not Equal to the original")
			}
			if got := mustEncode(t, c); !bytes.Equal(got, before) {
				t.Fatalf("the clone encodes differently\noriginal: %s\nclone:    %s", before, got)
			}

			tc.mutate(c)

			if after := mustEncode(t, orig); !bytes.Equal(before, after) {
				t.Errorf("changing the clone changed the original\nbefore: %s\nafter:  %s", before, after)
			}
			if c.Equal(orig) {
				t.Errorf("test error: the mutation did not change the clone")
			}
		})
	}

	t.Run("changing the original leaves the clone unchanged", func(t *testing.T) {
		orig := richDoc()
		c := orig.Clone()
		before := mustEncode(t, c)
		orig.Swatches["ink"].CMYK[0] = 99
		orig.Layers[1].Nodes[0].AtMM[0] = 1
		orig.Layers[1].Nodes[0].StyleOver.SizePt = 99
		*orig.Layers[1].Nodes[0].Opacity = 0.1
		orig.Layers[0].Nodes[0].ID = "changed"
		delete(orig.Copy, "invocation")
		if after := mustEncode(t, c); !bytes.Equal(before, after) {
			t.Errorf("changing the original changed the clone\nbefore: %s\nafter:  %s", before, after)
		}
	})

	t.Run("a nil map stays nil and an empty map stays empty", func(t *testing.T) {
		d := workedExample()
		d.Swatches = nil
		d.Styles = nil
		d.Copy = map[string]carddoc.CopyBlock{}
		c := d.Clone()
		if c == nil {
			t.Fatalf("Clone returns nil")
		}
		if c.Swatches != nil || c.Styles != nil {
			t.Errorf("a nil map became %v, %v", c.Swatches, c.Styles)
		}
		if c.Copy == nil || len(c.Copy) != 0 {
			t.Errorf("an empty map became %v (nil: %t)", c.Copy, c.Copy == nil)
		}
		if !c.Equal(d) {
			t.Errorf("the clone is not Equal to the original")
		}

		d = workedExample()
		d.Styles = map[string]carddoc.TextStyle{}
		d.Copy = nil
		c = d.Clone()
		if c.Styles == nil || len(c.Styles) != 0 || c.Copy != nil {
			t.Errorf("styles and copy became %v (nil: %t) and %v", c.Styles, c.Styles == nil, c.Copy)
		}
		if !c.Equal(d) {
			t.Errorf("the clone is not Equal to the original")
		}
	})

	t.Run("nil pointers stay nil", func(t *testing.T) {
		c := workedExample().Clone()
		n := c.Layers[0].Nodes[0]
		if n.StyleOver != nil || n.AtMM != nil || n.BoxMM != nil || n.Opacity != nil {
			t.Errorf("a nil pointer of the node became non-nil: %+v", n)
		}
	})

	t.Run("an invalid document clones as it is", func(t *testing.T) {
		d := richDoc()
		d.Version = -1
		d.Layers[0].Plate = "letterpress"
		c := d.Clone()
		if !c.Equal(d) {
			t.Errorf("the clone of an invalid document is not Equal to it")
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		var d *carddoc.Doc
		if c := d.Clone(); c != nil {
			t.Errorf("Clone of a nil document = %v, want nil", c)
		}
	})

	t.Run("concurrent clones of one document", func(t *testing.T) {
		orig := richDoc()
		want := mustEncode(t, orig)
		results := make(chan string, 8)
		for range cap(results) {
			go func() {
				c := orig.Clone()
				c.Swatches["ink"].CMYK[0]++
				c.Layers[1].Nodes[0].AtMM[0]++
				enc, err := orig.Encode()
				results <- fmt.Sprint(string(enc), err)
			}()
		}
		for range cap(results) {
			if got := <-results; got != fmt.Sprint(string(want), nil) {
				t.Errorf("the original changed under concurrent clones: %s", got)
			}
		}
	})
}
