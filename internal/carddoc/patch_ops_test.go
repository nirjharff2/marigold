package carddoc_test

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// The closed vocabulary of update, in the order of B17.
var wantUpdatePaths = []string{
	"at_mm", "box_mm", "fill", "stroke", "stroke_mm", "path", "rotate_deg", "opacity",
	"style", "bind", "copy", "ref",
	"style.font", "style.size_pt", "style.align", "style.leading", "style.tracking_em", "style.fill",
}

// TestUpdatePaths proves AC-05-16: UpdatePaths returns the eighteen paths of
// B17 in order, in a new slice on every call.
func TestUpdatePaths(t *testing.T) {
	got := carddoc.UpdatePaths()
	if !slices.Equal(got, wantUpdatePaths) {
		t.Fatalf("UpdatePaths() = %q\nwant %q", got, wantUpdatePaths)
	}
	if len(got) != 18 {
		t.Fatalf("UpdatePaths() has %d entries, want 18", len(got))
	}
	for i := range got {
		got[i] = "changed"
	}
	got = append(got[:0], "facts_sha256", "text")
	if again := carddoc.UpdatePaths(); !slices.Equal(again, wantUpdatePaths) {
		t.Errorf("after the caller modified the slice, UpdatePaths() = %q", again)
	}

	// A path that the caller wrote into the slice did not join the vocabulary.
	d := sampleDoc(t)
	err := applyErr(t, d, samplePatch(t, `{"op":"update","node":"n4","set":{"changed":1}}`))
	wantPatchError(t, err, 0, carddoc.OpUpdate, carddoc.ErrUnknownPath)
}

func updateOp(node, set string) string {
	return `{"op":"update","node":"` + node + `","set":{` + set + `}}`
}

// TestApplyUpdatePaths proves AC-05-8: every path of the update vocabulary
// can be set and read back, null clears each member, a style.* path writes
// the override and leaves Style alone, an override whose members are all zero
// disappears, and opacity 0 is a pointer to 0 (B17-B19).
func TestApplyUpdatePaths(t *testing.T) {
	type pathCase struct {
		node  string                     // n1 asset, n2 shape, n3 text with copy, n5 text with bind
		value string                     // the JSON value to set
		with  string                     // further entries of the set step, so that the result validates
		back  string                     // further entries of the clear step
		prep  func(n *carddoc.Node)      // makes the member optional on the node before it is cleared
		isSet func(n *carddoc.Node) bool // the member holds the value
		zero  func(n *carddoc.Node) bool // the member is cleared
	}
	over := func(want carddoc.TextStyle) func(*carddoc.Node) bool {
		return func(n *carddoc.Node) bool {
			return n.StyleOver != nil && *n.StyleOver == want && n.Style == "body"
		}
	}
	noOver := func(n *carddoc.Node) bool { return n.StyleOver == nil && n.Style == "body" }

	cases := map[string]pathCase{
		"at_mm": {node: "n1", value: `[10.5,20]`,
			isSet: func(n *carddoc.Node) bool { return n.AtMM != nil && *n.AtMM == [2]float64{10.5, 20} },
			zero:  func(n *carddoc.Node) bool { return n.AtMM == nil }},
		"box_mm": {node: "n1", value: `[1,2,30,40.5]`,
			isSet: func(n *carddoc.Node) bool { return n.BoxMM != nil && *n.BoxMM == [4]float64{1, 2, 30, 40.5} },
			zero:  func(n *carddoc.Node) bool { return n.BoxMM == nil }},
		"fill": {node: "n2", value: `"ink"`,
			isSet: func(n *carddoc.Node) bool { return n.Fill == "ink" },
			zero:  func(n *carddoc.Node) bool { return n.Fill == "" }},
		"stroke": {node: "n2", value: `"ink"`,
			isSet: func(n *carddoc.Node) bool { return n.Stroke == "ink" },
			zero:  func(n *carddoc.Node) bool { return n.Stroke == "" }},
		"stroke_mm": {node: "n2", value: `0.25`,
			isSet: func(n *carddoc.Node) bool { return n.StrokeMM == 0.25 },
			zero:  func(n *carddoc.Node) bool { return n.StrokeMM == 0 }},
		// A shape needs its path: before it is cleared the node becomes an
		// image, on which a path is not allowed (B40: the input may be invalid).
		"path": {node: "n2", value: `"M1 1L2 2L3 1Z"`,
			prep:  func(n *carddoc.Node) { n.Type = carddoc.NodeImage; n.Ref = "asset:photo-1" },
			isSet: func(n *carddoc.Node) bool { return n.Path == "M1 1L2 2L3 1Z" },
			zero:  func(n *carddoc.Node) bool { return n.Path == "" }},
		"rotate_deg": {node: "n1", value: `12.5`,
			isSet: func(n *carddoc.Node) bool { return n.RotateDeg == 12.5 },
			zero:  func(n *carddoc.Node) bool { return n.RotateDeg == 0 }},
		"opacity": {node: "n1", value: `0.5`,
			isSet: func(n *carddoc.Node) bool { return n.Opacity != nil && *n.Opacity == 0.5 },
			zero:  func(n *carddoc.Node) bool { return n.Opacity == nil }},
		"style": {node: "n3", value: `"names"`,
			isSet: func(n *carddoc.Node) bool { return n.Style == "names" && n.StyleOver == nil },
			zero:  func(n *carddoc.Node) bool { return n.Style == "" && n.StyleOver == nil }},
		// bind and copy are swapped in one operation, so that the text node
		// always has exactly one of them.
		"bind": {node: "n3", value: `"fact:groom"`, with: `,"copy":null`, back: `,"copy":"copy.invocation"`,
			isSet: func(n *carddoc.Node) bool { return n.Bind == "fact:groom" && n.Copy == "" },
			zero:  func(n *carddoc.Node) bool { return n.Bind == "" && n.Copy == "copy.invocation" }},
		"copy": {node: "n5", value: `"copy.invite_line"`, with: `,"bind":null`, back: `,"bind":"fact:bride"`,
			isSet: func(n *carddoc.Node) bool { return n.Copy == "copy.invite_line" && n.Bind == "" },
			zero:  func(n *carddoc.Node) bool { return n.Copy == "" && n.Bind == "fact:bride" }},
		// An asset needs its ref: before it is cleared the node becomes a shape.
		"ref": {node: "n1", value: `"asset:lotus-02"`,
			prep:  func(n *carddoc.Node) { n.Type = carddoc.NodeShape; n.Path = "M0 0L10 0L10 10Z" },
			isSet: func(n *carddoc.Node) bool { return n.Ref == "asset:lotus-02" },
			zero:  func(n *carddoc.Node) bool { return n.Ref == "" }},
		"style.font": {node: "n3", value: `"noto-serif-bengali-bold"`,
			isSet: over(carddoc.TextStyle{Font: "noto-serif-bengali-bold"}), zero: noOver},
		"style.size_pt": {node: "n3", value: `30`,
			isSet: over(carddoc.TextStyle{SizePt: 30}), zero: noOver},
		"style.align": {node: "n3", value: `"end"`,
			isSet: over(carddoc.TextStyle{Align: "end"}), zero: noOver},
		"style.leading": {node: "n3", value: `1.6`,
			isSet: over(carddoc.TextStyle{Leading: 1.6}), zero: noOver},
		"style.tracking_em": {node: "n3", value: `0.05`,
			isSet: over(carddoc.TextStyle{TrackingEm: 0.05}), zero: noOver},
		"style.fill": {node: "n3", value: `"paper"`,
			isSet: over(carddoc.TextStyle{Fill: "paper"}), zero: noOver},
	}

	paths := carddoc.UpdatePaths()
	if len(paths) != len(cases) {
		t.Errorf("UpdatePaths() has %d paths, the test has %d cases", len(paths), len(cases))
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			c, ok := cases[path]
			if !ok {
				t.Fatalf("the path %q of UpdatePaths() is not one of the eighteen of the specification", path)
			}
			d := validDoc()
			_, orig := nodeByID(t, d, c.node)
			if c.isSet(orig) {
				t.Fatalf("test error: the member already holds the value")
			}
			res := applyOK(t, d, patchFor(t, d, updateOp(c.node, `"`+path+`":`+c.value+c.with)))
			wantChanged(t, res, c.node)
			_, n := nodeByID(t, res.Doc, c.node)
			if !c.isSet(n) {
				t.Fatalf("after setting %s to %s the node is %+v (override %+v)", path, c.value, *n, n.StyleOver)
			}
			if n.ID != orig.ID || n.Type != orig.Type {
				t.Errorf("the update changed the id or the type of the node")
			}
			if c.isSet(orig) {
				t.Errorf("the update wrote into the input document")
			}

			next := res.Doc
			if c.prep != nil {
				c.prep(n)
			}
			cleared := applyOK(t, next, patchFor(t, next, updateOp(c.node, `"`+path+`":null`+c.back)))
			wantChanged(t, cleared, c.node)
			_, n = nodeByID(t, cleared.Doc, c.node)
			if !c.zero(n) {
				t.Errorf("after setting %s to null the node is %+v (override %+v)", path, *n, n.StyleOver)
			}
			if cleared.Version != d.Version+2 {
				t.Errorf("two patches give version %d, want %d", cleared.Version, d.Version+2)
			}
		})
	}

	t.Run("override keeps its other members", func(t *testing.T) {
		d := validDoc()
		nd(d, 1, 0).StyleOver = &carddoc.TextStyle{SizePt: 10, Align: "end"}
		res := applyOK(t, d, patchFor(t, d, updateOp("n3", `"style.size_pt":null`)))
		_, n := nodeByID(t, res.Doc, "n3")
		if n.StyleOver == nil || *n.StyleOver != (carddoc.TextStyle{Align: "end"}) {
			t.Errorf("the override is %+v, want only align end", n.StyleOver)
		}
		if got := nd(d, 1, 0).StyleOver; got == nil || *got != (carddoc.TextStyle{SizePt: 10, Align: "end"}) {
			t.Errorf("the override of the input changed: %+v", got)
		}
	})

	t.Run("all six override members in one operation", func(t *testing.T) {
		d := validDoc()
		res := applyOK(t, d, patchFor(t, d, updateOp("n3",
			`"style.fill":"paper","style.font":"f2","style.tracking_em":0.1,"style.size_pt":12,"style.leading":1.5,"style.align":"start"`)))
		_, n := nodeByID(t, res.Doc, "n3")
		want := carddoc.TextStyle{Font: "f2", SizePt: 12, Align: "start", Leading: 1.5, TrackingEm: 0.1, Fill: "paper"}
		if n.StyleOver == nil || *n.StyleOver != want {
			t.Fatalf("the override is %+v, want %+v", n.StyleOver, want)
		}
		if n.Style != "body" {
			t.Errorf("Style = %q, want it left alone: body", n.Style)
		}
		res = applyOK(t, res.Doc, patchFor(t, res.Doc, updateOp("n3",
			`"style.font":null,"style.size_pt":0,"style.align":"","style.leading":null,"style.tracking_em":0,"style.fill":null`)))
		_, n = nodeByID(t, res.Doc, "n3")
		if n.StyleOver != nil {
			t.Errorf("an override whose six members are zero stays: %+v", *n.StyleOver)
		}
		if enc := mustEncode(t, res.Doc); bytes.Contains(enc, []byte(`"style_over"`)) {
			t.Errorf("style_over is still in the encoding: %s", enc)
		}
	})

	t.Run("style and style.* are different members", func(t *testing.T) {
		d := validDoc()
		res := applyOK(t, d, patchFor(t, d, updateOp("n3", `"style":"names","style.size_pt":30`)))
		_, n := nodeByID(t, res.Doc, "n3")
		if n.Style != "names" || n.StyleOver == nil || *n.StyleOver != (carddoc.TextStyle{SizePt: 30}) {
			t.Errorf("Style = %q, override = %+v, want names and size_pt 30", n.Style, n.StyleOver)
		}
	})

	t.Run("the zero value clears like null", func(t *testing.T) {
		d := validDoc()
		nd(d, 1, 0).StyleOver = &carddoc.TextStyle{SizePt: 10}
		nd(d, 0, 1).Stroke = "ink"
		nd(d, 0, 1).StrokeMM = 0.5
		nd(d, 0, 0).RotateDeg = 30
		res := applyOK(t, d, patchFor(t, d,
			updateOp("n3", `"style.size_pt":0`),
			updateOp("n2", `"stroke":"","stroke_mm":0`),
			updateOp("n1", `"rotate_deg":0`),
		))
		wantChanged(t, res, "n3", "n2", "n1")
		if _, n := nodeByID(t, res.Doc, "n3"); n.StyleOver != nil {
			t.Errorf("writing 0 to the only override member leaves %+v, want no override", *n.StyleOver)
		}
		if _, n := nodeByID(t, res.Doc, "n2"); n.Stroke != "" || n.StrokeMM != 0 {
			t.Errorf("stroke = %q, stroke_mm = %v, want both zero", n.Stroke, n.StrokeMM)
		}
		if _, n := nodeByID(t, res.Doc, "n1"); n.RotateDeg != 0 {
			t.Errorf("rotate_deg = %v, want 0", n.RotateDeg)
		}

		viaNull := applyOK(t, d, patchFor(t, d,
			updateOp("n3", `"style.size_pt":null`),
			updateOp("n2", `"stroke":null,"stroke_mm":null`),
			updateOp("n1", `"rotate_deg":null`),
		))
		if !viaNull.Doc.Equal(res.Doc) {
			t.Errorf("zero values and null give different documents\nzero: %s\nnull: %s", mustEncode(t, res.Doc), mustEncode(t, viaNull.Doc))
		}
	})

	t.Run("opacity 0 is a pointer to 0", func(t *testing.T) {
		d := validDoc()
		res := applyOK(t, d, patchFor(t, d, updateOp("n1", `"opacity":0`)))
		_, n := nodeByID(t, res.Doc, "n1")
		if n.Opacity == nil {
			t.Fatalf("opacity 0 gives a nil pointer, want a pointer to 0")
		}
		if *n.Opacity != 0 {
			t.Errorf("opacity = %v, want 0", *n.Opacity)
		}
		if enc := mustEncode(t, res.Doc); !bytes.Contains(enc, []byte(`"opacity":0`)) {
			t.Errorf("the encoding has no opacity 0: %s", enc)
		}
		// Each write is a new pointer: a second result does not share it.
		again := applyOK(t, d, patchFor(t, d, updateOp("n1", `"opacity":0`)))
		if _, m := nodeByID(t, again.Doc, "n1"); m.Opacity == n.Opacity {
			t.Errorf("two results share the pointer behind opacity")
		}
		res = applyOK(t, res.Doc, patchFor(t, res.Doc, updateOp("n1", `"opacity":null`)))
		if _, n := nodeByID(t, res.Doc, "n1"); n.Opacity != nil {
			t.Errorf("opacity null leaves a pointer to %v", *n.Opacity)
		}
	})

	t.Run("null on a member that is already zero", func(t *testing.T) {
		d := validDoc()
		res := applyOK(t, d, patchFor(t, d, updateOp("n1", `"stroke":null,"opacity":null,"at_mm":null,"style.font":null`)))
		wantChanged(t, res, "n1")
		_, n := nodeByID(t, res.Doc, "n1")
		if n.StyleOver != nil || n.Opacity != nil || n.AtMM != nil || n.Stroke != "" {
			t.Errorf("clearing zero members changed the node: %+v", *n)
		}
		want := d.Clone()
		want.Version++
		if !res.Doc.Equal(want) {
			t.Errorf("the result differs from the input by more than its version\n%s", mustEncode(t, res.Doc))
		}
	})

	t.Run("numbers in any JSON form", func(t *testing.T) {
		d := validDoc()
		res := applyOK(t, d, patchFor(t, d, updateOp("n1", `"at_mm":[1e1,-2.5E0],"rotate_deg":-0.5,"box_mm":[0,0,1.0,2]`)))
		_, n := nodeByID(t, res.Doc, "n1")
		if n.AtMM == nil || *n.AtMM != [2]float64{10, -2.5} || n.RotateDeg != -0.5 || n.BoxMM == nil || *n.BoxMM != [4]float64{0, 0, 1, 2} {
			t.Errorf("the node is %+v", *n)
		}
	})
}

// TestApplyAddAndMove proves AC-05-9: add assigns the next free n<k> id from
// the working document, deterministically, and add and move honour index
// within a layer and across layers (B21-B23).
func TestApplyAddAndMove(t *testing.T) {
	addTo := func(layer, value string) string { return `{"op":"add","layer":"` + layer + `","value":` + value + `}` }

	t.Run("assigned id on the sample", func(t *testing.T) {
		d := sampleDoc(t)
		p := samplePatch(t, addTo("L4", textValue))
		res := applyOK(t, d, p)
		wantChanged(t, res, "n14")
		wantNodes(t, res.Doc, "L4", "n9", "n11", "n14")
		l, n := nodeByID(t, res.Doc, "n14")
		if l.ID != "L4" || n.Type != carddoc.NodeText || n.Copy != "copy.invocation" || n.Style != "body" ||
			n.AtMM == nil || *n.AtMM != [2]float64{63.5, 40} || n.Bind != "" {
			t.Errorf("the added node is %+v on %s", *n, l.ID)
		}
		if got := compactJSON(t, p.Ops[0].Value); got != textValue {
			t.Errorf("the patch was given the assigned id: %s", got)
		}
		if _, _, ok := d.Node("n14"); ok {
			t.Errorf("the node was added to the input document")
		}
		for range 5 {
			again := applyOK(t, d, p)
			if !slices.Equal(again.Changed, res.Changed) || !again.Doc.Equal(res.Doc) {
				t.Fatalf("the same add gives %v, then %v", res.Changed, again.Changed)
			}
		}
	})

	t.Run("assigned ids", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			doc  func() *carddoc.Doc
			ops  []string
			want []string
		}{
			{"two adds on the sample", func() *carddoc.Doc { return sampleDoc(t) },
				[]string{addTo("L4", textValue), addTo("L5", `{"type":"text","bind":"fact:venue","style":"names"}`)}, []string{"n14", "n15"}},
			{"n007 and n3 give n8", func() *carddoc.Doc { return shapesDoc([]string{"L1", "n007", "n3"}) },
				[]string{addTo("L1", shapeValue)}, []string{"n8"}},
			{"a layer id counts", func() *carddoc.Doc { return shapesDoc([]string{"n20", "n2"}) },
				[]string{addTo("n20", shapeValue)}, []string{"n21"}},
			{"no numbered id gives n1", func() *carddoc.Doc {
				return shapesDoc([]string{"art", "frame", "n", "nx1", "N5", "n1a", "n-1", "n 2", "1n", "n1234567890123456789"})
			}, []string{addTo("art", shapeValue)}, []string{"n1"}},
			{"a layer without nodes gives n1", func() *carddoc.Doc { return shapesDoc([]string{"art"}) },
				[]string{addTo("art", shapeValue)}, []string{"n1"}},
			{"n0 gives n1", func() *carddoc.Doc { return shapesDoc([]string{"L1", "n0", "n000"}) },
				[]string{addTo("L1", shapeValue)}, []string{"n1"}},
			{"leading zeros over 18 digits", func() *carddoc.Doc { return shapesDoc([]string{"L1", "n000000000000000041"}) },
				[]string{addTo("L1", shapeValue)}, []string{"n42"}},
			{"the highest 18-digit id", func() *carddoc.Doc { return shapesDoc([]string{"L1", "n999999999999999999"}) },
				[]string{addTo("L1", shapeValue)}, []string{"n1000000000000000000"}},
			{"an explicit numbered id counts for the next", func() *carddoc.Doc { return sampleDoc(t) },
				[]string{addTo("L4", `{"id":"n40","type":"text","copy":"copy.invocation"}`), addTo("L4", textValue)}, []string{"n40", "n41"}},
			{"an explicit id is kept", func() *carddoc.Doc { return sampleDoc(t) },
				[]string{addTo("L4", `{"id":"hero","type":"text","copy":"copy.invocation"}`), addTo("L4", textValue)}, []string{"hero", "n14"}},
			{"the id of a removed node is reused", func() *carddoc.Doc { return sampleDoc(t) },
				[]string{`{"op":"remove","node":"n13"}`, addTo("L4", textValue)}, []string{"n13"}},
			{"a removed lower id does not matter", func() *carddoc.Doc { return sampleDoc(t) },
				[]string{`{"op":"remove","node":"n9"}`, addTo("L4", textValue)}, []string{"n9", "n14"}},
			{"the ids of a removed layer do not count", func() *carddoc.Doc { return sampleDoc(t) },
				[]string{`{"op":"remove_layer","layer":"L5"}`, addTo("L4", textValue)}, []string{"L5", "n12", "n13"}},
			{"a moved node keeps counting", func() *carddoc.Doc { return sampleDoc(t) },
				[]string{`{"op":"move","node":"n13","to_layer":"L4"}`, addTo("L5", `{"type":"text","bind":"fact:groom","style":"names"}`)}, []string{"n13", "n14"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d := tc.doc()
				res := applyOK(t, d, patchFor(t, d, tc.ops...))
				wantChanged(t, res, tc.want...)
				last := tc.want[len(tc.want)-1]
				if tc.name == "the ids of a removed layer do not count" {
					last = "n12"
				}
				if _, _, ok := res.Doc.Node(last); !ok {
					t.Errorf("the result has no node %s", last)
				}
			})
		}

		t.Run("the id of a removed layer's node is assigned again", func(t *testing.T) {
			d := sampleDoc(t)
			res := applyOK(t, d, samplePatch(t, `{"op":"remove_layer","layer":"L5"}`, addTo("L4", textValue)))
			wantNodes(t, res.Doc, "L4", "n9", "n11", "n12")
			l, _ := nodeByID(t, res.Doc, "n12")
			if l.ID != "L4" {
				t.Errorf("the new n12 is on %s, want L4", l.ID)
			}
		})

		t.Run("an assigned id that is in use is a duplicate", func(t *testing.T) {
			d := shapesDoc([]string{"L1", "n999999999999999999", "n1000000000000000000"})
			err := applyErr(t, d, patchFor(t, d, addTo("L1", shapeValue)))
			wantPatchError(t, err, 0, carddoc.OpAdd, carddoc.ErrDuplicateID)
		})
	})

	t.Run("add honours index", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			index string
			want  []string // nil: ErrInvalidValue
		}{
			{"first", `"index":0,`, []string{"n14", "n9", "n11"}},
			{"middle", `"index":1,`, []string{"n9", "n14", "n11"}},
			{"at the length", `"index":2,`, []string{"n9", "n11", "n14"}},
			{"absent", ``, []string{"n9", "n11", "n14"}},
			{"null", `"index":null,`, []string{"n9", "n11", "n14"}},
			{"one beyond the length", `"index":3,`, nil},
			{"negative", `"index":-1,`, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d := sampleDoc(t)
				p := samplePatch(t, `{"op":"add","layer":"L4",`+tc.index+`"value":`+textValue+`}`)
				if tc.want == nil {
					err := applyErr(t, d, p)
					wantPatchError(t, err, 0, carddoc.OpAdd, carddoc.ErrInvalidValue)
					return
				}
				res := applyOK(t, d, p)
				wantChanged(t, res, "n14")
				wantNodes(t, res.Doc, "L4", tc.want...)
				wantNodes(t, res.Doc, "L2", "n4")
				wantNodes(t, res.Doc, "L5", "n12", "n13")
			})
		}

		t.Run("into an empty layer", func(t *testing.T) {
			d := shapesDoc([]string{"L1"}, []string{"L2", "x"})
			res := applyOK(t, d, patchFor(t, d, `{"op":"add","layer":"L1","index":0,"value":`+shapeValue+`}`))
			wantNodes(t, res.Doc, "L1", "n1")
			wantNodes(t, res.Doc, "L2", "x")
			err := applyErr(t, d, patchFor(t, d, `{"op":"add","layer":"L1","index":1,"value":`+shapeValue+`}`))
			wantPatchError(t, err, 0, carddoc.OpAdd, carddoc.ErrInvalidValue)
		})

		t.Run("the index counts nodes added before", func(t *testing.T) {
			d := sampleDoc(t)
			res := applyOK(t, d, samplePatch(t,
				`{"op":"add","layer":"L4","index":2,"value":`+textValue+`}`,
				`{"op":"add","layer":"L4","index":3,"value":`+textValue+`}`,
				`{"op":"add","layer":"L4","index":0,"value":`+textValue+`}`,
			))
			wantChanged(t, res, "n14", "n15", "n16")
			wantNodes(t, res.Doc, "L4", "n16", "n9", "n11", "n14", "n15")
		})
	})

	t.Run("move honours index", func(t *testing.T) {
		abc := func() *carddoc.Doc { return shapesDoc([]string{"L1", "a", "b", "c"}, []string{"L2", "x"}) }
		for _, tc := range []struct {
			name   string
			op     string
			l1, l2 []string // nil l1: ErrInvalidValue
		}{
			{"a to index 2", `{"op":"move","node":"a","index":2}`, []string{"b", "c", "a"}, []string{"x"}},
			{"a to index 1", `{"op":"move","node":"a","index":1}`, []string{"b", "a", "c"}, []string{"x"}},
			{"a to index 0 stays", `{"op":"move","node":"a","index":0}`, []string{"a", "b", "c"}, []string{"x"}},
			{"b to index 1 stays", `{"op":"move","node":"b","index":1}`, []string{"a", "b", "c"}, []string{"x"}},
			{"c to index 0", `{"op":"move","node":"c","index":0}`, []string{"c", "a", "b"}, []string{"x"}},
			{"c to index 2 stays", `{"op":"move","node":"c","index":2}`, []string{"a", "b", "c"}, []string{"x"}},
			{"a to index 3", `{"op":"move","node":"a","index":3}`, nil, nil},
			{"a to index -1", `{"op":"move","node":"a","index":-1}`, nil, nil},
			{"a to its own layer without index goes last", `{"op":"move","node":"a","to_layer":"L1"}`, []string{"b", "c", "a"}, []string{"x"}},
			{"b to its own layer without index goes last", `{"op":"move","node":"b","to_layer":"L1"}`, []string{"a", "c", "b"}, []string{"x"}},
			{"c to its own layer without index stays last", `{"op":"move","node":"c","to_layer":"L1"}`, []string{"a", "b", "c"}, []string{"x"}},
			{"a to its own layer at index 2", `{"op":"move","node":"a","to_layer":"L1","index":2}`, []string{"b", "c", "a"}, []string{"x"}},
			{"a to its own layer at index 3", `{"op":"move","node":"a","to_layer":"L1","index":3}`, nil, nil},
			{"a across without index", `{"op":"move","node":"a","to_layer":"L2"}`, []string{"b", "c"}, []string{"x", "a"}},
			{"a across at index 0", `{"op":"move","node":"a","to_layer":"L2","index":0}`, []string{"b", "c"}, []string{"a", "x"}},
			{"b across at index 1", `{"op":"move","node":"b","to_layer":"L2","index":1}`, []string{"a", "c"}, []string{"x", "b"}},
			{"a across at index 2", `{"op":"move","node":"a","to_layer":"L2","index":2}`, nil, nil},
			{"a across at index -1", `{"op":"move","node":"a","to_layer":"L2","index":-1}`, nil, nil},
			{"x across at index 3", `{"op":"move","node":"x","to_layer":"L1","index":3}`, []string{"a", "b", "c", "x"}, []string{}},
			{"x across at index 4", `{"op":"move","node":"x","to_layer":"L1","index":4}`, nil, nil},
			{"x within its layer of one at index 0", `{"op":"move","node":"x","index":0}`, []string{"a", "b", "c"}, []string{"x"}},
			{"x within its layer of one at index 1", `{"op":"move","node":"x","index":1}`, nil, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d := abc()
				p := patchFor(t, d, tc.op)
				if tc.l1 == nil {
					err := applyErr(t, d, p)
					wantPatchError(t, err, 0, carddoc.OpMove, carddoc.ErrInvalidValue)
					return
				}
				res := applyOK(t, d, p)
				wantChanged(t, res, p.Ops[0].Node)
				wantNodes(t, res.Doc, "L1", tc.l1...)
				wantNodes(t, res.Doc, "L2", tc.l2...)
				_, n := nodeByID(t, res.Doc, p.Ops[0].Node)
				if n.Type != carddoc.NodeShape || n.Fill != "ink" || n.Path != "M0 0L10 0L10 10Z" {
					t.Errorf("the move changed the node itself: %+v", *n)
				}
				if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L1", "L2"}) {
					t.Errorf("layers = %v, want L1, L2", got)
				}
			})
		}

		t.Run("across layers of the sample", func(t *testing.T) {
			for _, tc := range []struct {
				op   string
				want []string
			}{
				{`{"op":"move","node":"n4","to_layer":"L4","index":0}`, []string{"n4", "n9", "n11"}},
				{`{"op":"move","node":"n4","to_layer":"L4","index":1}`, []string{"n9", "n4", "n11"}},
				{`{"op":"move","node":"n4","to_layer":"L4","index":2}`, []string{"n9", "n11", "n4"}},
				{`{"op":"move","node":"n4","to_layer":"L4"}`, []string{"n9", "n11", "n4"}},
			} {
				d := sampleDoc(t)
				res := applyOK(t, d, samplePatch(t, tc.op))
				wantChanged(t, res, "n4")
				wantNodes(t, res.Doc, "L4", tc.want...)
				wantNodes(t, res.Doc, "L2")
				wantNodes(t, res.Doc, "L5", "n12", "n13")
				if res.Warnings != nil {
					t.Errorf("Warnings = %q, want nil: n4 is on a process layer", res.Warnings)
				}
			}
			d := sampleDoc(t)
			err := applyErr(t, d, samplePatch(t, `{"op":"move","node":"n4","to_layer":"L4","index":3}`))
			wantPatchError(t, err, 0, carddoc.OpMove, carddoc.ErrInvalidValue)
		})

		t.Run("moves see the moves before them", func(t *testing.T) {
			d := abc()
			res := applyOK(t, d, patchFor(t, d,
				`{"op":"move","node":"a","to_layer":"L2","index":0}`,
				`{"op":"move","node":"x","to_layer":"L1","index":0}`,
				`{"op":"move","node":"c","index":0}`,
				`{"op":"move","node":"a","index":0}`,
			))
			wantChanged(t, res, "a", "x", "c")
			wantNodes(t, res.Doc, "L1", "c", "x", "b")
			wantNodes(t, res.Doc, "L2", "a")
		})
	})

	t.Run("remove deletes only the node", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t, `{"op":"remove","node":"n4"}`, `{"op":"remove","node":"n12"}`))
		wantChanged(t, res, "n4", "n12")
		wantNodes(t, res.Doc, "L2")
		wantNodes(t, res.Doc, "L4", "n9", "n11")
		wantNodes(t, res.Doc, "L5", "n13")
		if len(res.Doc.Copy) != 2 || len(res.Doc.Styles) != 3 || len(res.Doc.Swatches) != 3 {
			t.Errorf("remove deleted a copy block, a style or a swatch")
		}
	})
}

// TestApplyChangedOrder proves AC-05-10: Changed lists ids and keys in the
// order of their first touch, each once, also when several operations touch
// one node and when a node is added and removed by the same patch (B34, B30).
func TestApplyChangedOrder(t *testing.T) {
	t.Run("update, move, update, set_swatch, update", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"update","node":"n12","set":{"at_mm":[63.5,102]}}`,
			`{"op":"move","node":"n4","to_layer":"L5"}`,
			`{"op":"update","node":"n12","set":{"style.size_pt":30}}`,
			`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
			`{"op":"update","node":"n4","set":{"rotate_deg":5}}`,
		))
		wantChanged(t, res, "n12", "n4", "leaf")
	})

	t.Run("one node updated, moved and updated", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"update","node":"n9","set":{"rotate_deg":1}}`,
			`{"op":"update","node":"n13","set":{"rotate_deg":1}}`,
			`{"op":"move","node":"n13","index":0}`,
			`{"op":"move","node":"n9","to_layer":"L5"}`,
			`{"op":"update","node":"n13","set":{"rotate_deg":2}}`,
			`{"op":"update","node":"n9","set":{"rotate_deg":2}}`,
			`{"op":"move","node":"n11","index":0}`,
		))
		wantChanged(t, res, "n9", "n13", "n11")
		wantNodes(t, res.Doc, "L5", "n13", "n12", "n9")
	})

	t.Run("a move that changes nothing is still recorded", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t, `{"op":"move","node":"n9","index":0}`))
		wantChanged(t, res, "n9")
		want := d.Clone()
		want.Version++
		if !res.Doc.Equal(want) {
			t.Errorf("the result differs from the input by more than its version")
		}
	})

	t.Run("added then removed", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"add","layer":"L4","value":{"id":"tmp","type":"text","copy":"copy.invocation"}}`,
			`{"op":"update","node":"tmp","set":{"at_mm":[10,10]}}`,
			`{"op":"remove","node":"tmp"}`,
		))
		wantChanged(t, res, "tmp")
		if _, _, ok := res.Doc.Node("tmp"); ok {
			t.Errorf("the removed node is in the result")
		}
		want := d.Clone()
		want.Version++
		if !res.Doc.Equal(want) {
			t.Errorf("adding and removing a node changed more than the version")
		}
	})

	t.Run("an assigned id added then removed", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"add","layer":"L4","value":`+textValue+`}`,
			`{"op":"remove","node":"n14"}`,
			`{"op":"add","layer":"L5","value":`+textValue+`}`,
		))
		wantChanged(t, res, "n14")
		wantNodes(t, res.Doc, "L5", "n12", "n13", "n14")
	})

	t.Run("a swatch and a style of one name give one entry", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"set_style","key":"ink","value":{"font":"noto-serif-bengali-regular","size_pt":8,"fill":"ink"}}`,
			`{"op":"set_copy","key":"rsvp","value":{"text":"Kindly reply","approved":true}}`,
			`{"op":"set_swatch","key":"ink","value":{"cmyk":[20,100,90,30]}}`,
			`{"op":"set_copy","key":"ink","value":{"text":"Kindly reply","approved":true}}`,
		))
		wantChanged(t, res, "ink", "rsvp")
	})

	t.Run("layers and their nodes", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"update","node":"n11","set":{"rotate_deg":1}}`,
			`{"op":"remove_layer","layer":"L4"}`,
			`{"op":"add_layer","value":{"id":"L6","plate":"process","name":"more","nodes":[{"id":"n9","type":"shape","path":"M0 0L1 1Z"},{"type":"shape","path":"M0 0L1 1Z"}]}}`,
		))
		wantChanged(t, res, "n11", "L4", "n9", "L6", "n14")
	})
}

// TestApplySetEntries proves AC-05-11: set_copy, set_swatch and set_style
// create an entry (also in a nil map), replace it as a whole, delete it with
// null, leave a nil map when the last copy block or style goes, and fail
// validation when the deleted entry is still referenced (B27-B31).
func TestApplySetEntries(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"set_copy","key":"rsvp","value":{"text":"Kindly reply","lang":"en","approved":true}}`,
			`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
			`{"op":"set_style","key":"small","value":{"font":"noto-serif-bengali-regular","size_pt":8,"fill":"ink"}}`,
			`{"op":"set_swatch","key":"silver","value":{"spot":"SilverFoil","preview":"#C0C0C0"}}`,
		))
		wantChanged(t, res, "rsvp", "leaf", "small", "silver")
		if got, ok := res.Doc.Copy["rsvp"]; !ok || got != (carddoc.CopyBlock{Text: "Kindly reply", Lang: "en", Approved: true}) {
			t.Errorf("copy rsvp = %+v (%t)", got, ok)
		}
		if got, ok := res.Doc.Swatches["leaf"]; !ok || got.CMYK == nil || *got.CMYK != [4]float64{60, 0, 80, 10} || got.Spot != "" || got.Preview != "" {
			t.Errorf("swatch leaf = %+v (%t)", got, ok)
		}
		if got, ok := res.Doc.Swatches["silver"]; !ok || got.CMYK != nil || got.Spot != "SilverFoil" || got.Preview != "#C0C0C0" {
			t.Errorf("swatch silver = %+v (%t)", got, ok)
		}
		if got, ok := res.Doc.Styles["small"]; !ok || got != (carddoc.TextStyle{Font: "noto-serif-bengali-regular", SizePt: 8, Fill: "ink"}) {
			t.Errorf("style small = %+v (%t)", got, ok)
		}
		if len(res.Doc.Copy) != 3 || len(res.Doc.Swatches) != 5 || len(res.Doc.Styles) != 4 {
			t.Errorf("the maps hold %d copy blocks, %d swatches, %d styles, want 3, 5, 4", len(res.Doc.Copy), len(res.Doc.Swatches), len(res.Doc.Styles))
		}
		if len(d.Copy) != 2 || len(d.Swatches) != 3 || len(d.Styles) != 3 {
			t.Errorf("the entries were created in the input document")
		}
		// The entries can be used by the next patch.
		next := applyOK(t, res.Doc, patchFor(t, res.Doc,
			`{"op":"update","node":"n9","set":{"copy":"copy.rsvp","style":"small","fill":"leaf"}}`))
		wantChanged(t, next, "n9")
	})

	t.Run("create in a nil map", func(t *testing.T) {
		d := workedExample()
		d.Swatches = nil
		d.Layers[0].Nodes[0].Fill = ""
		if d.Styles != nil || d.Copy != nil {
			t.Fatalf("test error: the worked example has styles or copy")
		}
		res := applyOK(t, d, patchFor(t, d,
			`{"op":"set_copy","key":"rsvp","value":{"text":"Kindly reply","approved":true}}`,
			`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
			`{"op":"set_style","key":"small","value":{"font":"f1","size_pt":8,"fill":"leaf"}}`,
		))
		wantChanged(t, res, "rsvp", "leaf", "small")
		if len(res.Doc.Copy) != 1 || len(res.Doc.Swatches) != 1 || len(res.Doc.Styles) != 1 {
			t.Fatalf("the maps hold %d copy blocks, %d swatches, %d styles, want one each", len(res.Doc.Copy), len(res.Doc.Swatches), len(res.Doc.Styles))
		}
		if got := res.Doc.Copy["rsvp"]; got != (carddoc.CopyBlock{Text: "Kindly reply", Approved: true}) {
			t.Errorf("copy rsvp = %+v", got)
		}
		if got := res.Doc.Styles["small"]; got != (carddoc.TextStyle{Font: "f1", SizePt: 8, Fill: "leaf"}) {
			t.Errorf("style small = %+v", got)
		}
		if d.Swatches != nil || d.Styles != nil || d.Copy != nil {
			t.Errorf("a map was created in the input document")
		}
	})

	t.Run("replace as a whole", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"set_copy","key":"invocation","value":{"text":"Shubho Bibaho","approved":true}}`,
			`{"op":"set_swatch","key":"foil","value":{"cmyk":[0,20,60,20]}}`,
			`{"op":"set_style","key":"body","value":{"font":"noto-serif-bengali-bold","size_pt":10}}`,
		))
		wantChanged(t, res, "invocation", "foil", "body")
		if got := res.Doc.Copy["invocation"]; got != (carddoc.CopyBlock{Text: "Shubho Bibaho", Approved: true}) {
			t.Errorf("copy invocation = %+v, want the new block without the old lang", got)
		}
		if got := res.Doc.Swatches["foil"]; got.CMYK == nil || *got.CMYK != [4]float64{0, 20, 60, 20} || got.Spot != "" || got.Preview != "" {
			t.Errorf("swatch foil = %+v, want the new swatch without the old spot and preview", got)
		}
		if got := res.Doc.Styles["body"]; got != (carddoc.TextStyle{Font: "noto-serif-bengali-bold", SizePt: 10}) {
			t.Errorf("style body = %+v, want the new style without the old align, leading and fill", got)
		}
		if len(res.Doc.Copy) != 2 || len(res.Doc.Swatches) != 3 || len(res.Doc.Styles) != 3 {
			t.Errorf("replacing changed the number of entries")
		}
		if d.Copy["invocation"].Text != invocationText || d.Swatches["foil"].Spot != "GoldFoil" || d.Styles["body"].Leading != 1.4 {
			t.Errorf("the entries were replaced in the input document")
		}
	})

	t.Run("replace twice in one patch keeps the last", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"set_swatch","key":"leaf","value":{"spot":"LeafGreen"}}`,
			`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
		))
		wantChanged(t, res, "leaf")
		if got := res.Doc.Swatches["leaf"]; got.Spot != "" || got.CMYK == nil || *got.CMYK != [4]float64{60, 0, 80, 10} {
			t.Errorf("swatch leaf = %+v, want only the cmyk of the second operation", got)
		}
	})

	t.Run("delete with null", func(t *testing.T) {
		d := sampleDoc(t)
		d.Copy["rsvp"] = carddoc.CopyBlock{Text: "Kindly reply", Approved: true}
		d.Swatches["leaf"] = cmyk(60, 0, 80, 10)
		d.Styles["small"] = carddoc.TextStyle{Font: "f1", SizePt: 8}
		res := applyOK(t, d, samplePatch(t,
			`{"op":"set_copy","key":"rsvp","value":null}`,
			`{"op":"set_swatch","key":"leaf","value":null}`,
			`{"op":"set_style","key":"small","value":null}`,
		))
		wantChanged(t, res, "rsvp", "leaf", "small")
		if _, ok := res.Doc.Copy["rsvp"]; ok || len(res.Doc.Copy) != 2 {
			t.Errorf("copy = %v, want rsvp deleted and the two others kept", res.Doc.Copy)
		}
		if _, ok := res.Doc.Swatches["leaf"]; ok || len(res.Doc.Swatches) != 3 {
			t.Errorf("swatches: want leaf deleted and the three others kept")
		}
		if _, ok := res.Doc.Styles["small"]; ok || len(res.Doc.Styles) != 3 {
			t.Errorf("styles: want small deleted and the three others kept")
		}
		if len(d.Copy) != 3 || len(d.Swatches) != 4 || len(d.Styles) != 4 {
			t.Errorf("the entries were deleted in the input document")
		}
		if !res.Doc.Equal(func() *carddoc.Doc { s := sampleDoc(t); s.Version = 15; return s }()) {
			t.Errorf("deleting the three extra entries does not give the sample back")
		}
	})

	t.Run("null between whitespace deletes", func(t *testing.T) {
		d := sampleDoc(t)
		d.Styles["small"] = carddoc.TextStyle{Font: "f1", SizePt: 8}
		res := applyOK(t, d, goPatch(d, carddoc.Op{Op: carddoc.OpSetStyle, Key: "small", Value: raw(" \t\r\nnull \n")}))
		if _, ok := res.Doc.Styles["small"]; ok {
			t.Errorf("the style is still there")
		}
	})

	t.Run("created then deleted", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
			`{"op":"set_swatch","key":"leaf","value":null}`,
		))
		wantChanged(t, res, "leaf")
		if _, ok := res.Doc.Swatches["leaf"]; ok {
			t.Errorf("the swatch is still there")
		}
	})

	t.Run("deleting the last copy block and style leaves nil maps", func(t *testing.T) {
		d := workedExample()
		d.Styles = map[string]carddoc.TextStyle{"small": {Font: "f1", SizePt: 8}}
		d.Copy = map[string]carddoc.CopyBlock{"rsvp": {Text: "Kindly reply", Approved: true}}
		res := applyOK(t, d, patchFor(t, d,
			`{"op":"set_style","key":"small","value":null}`,
			`{"op":"set_copy","key":"rsvp","value":null}`,
		))
		wantChanged(t, res, "small", "rsvp")
		if res.Doc.Styles != nil {
			t.Errorf("Styles = %v, want nil", res.Doc.Styles)
		}
		if res.Doc.Copy != nil {
			t.Errorf("Copy = %v, want nil", res.Doc.Copy)
		}
		enc := mustEncode(t, res.Doc)
		if bytes.Contains(enc, []byte(`"styles"`)) || bytes.Contains(enc, []byte(`"copy"`)) {
			t.Errorf("styles or copy is still in the encoding: %s", enc)
		}
		want := workedExample()
		want.Version = 2
		if !res.Doc.Equal(want) {
			t.Errorf("the result is not the worked example at version 2: %s", enc)
		}
		if len(d.Styles) != 1 || len(d.Copy) != 1 {
			t.Errorf("the entries were deleted in the input document")
		}
	})

	t.Run("deleting a missing entry", func(t *testing.T) {
		d := sampleDoc(t)
		for _, kind := range []carddoc.OpKind{carddoc.OpSetCopy, carddoc.OpSetSwatch, carddoc.OpSetStyle} {
			err := applyErr(t, d, samplePatch(t, `{"op":"`+string(kind)+`","key":"missing","value":null}`))
			wantPatchError(t, err, 0, kind, carddoc.ErrUnknownKey)
		}
		empty := workedExample()
		for _, kind := range []carddoc.OpKind{carddoc.OpSetCopy, carddoc.OpSetStyle} {
			err := applyErr(t, empty, patchFor(t, empty, `{"op":"`+string(kind)+`","key":"missing","value":null}`))
			wantPatchError(t, err, 0, kind, carddoc.ErrUnknownKey)
		}
	})

	t.Run("deleting an entry that is still referenced", func(t *testing.T) {
		for _, tc := range []struct {
			op   string
			want pair
		}{
			{`{"op":"set_swatch","key":"ink","value":null}`, pair{carddoc.CodeSwatchUnknown, "/layers/0/nodes/0/fill"}},
			{`{"op":"set_swatch","key":"foil","value":null}`, pair{carddoc.CodeSwatchUnknown, "/styles/names/fill"}},
			{`{"op":"set_style","key":"names","value":null}`, pair{carddoc.CodeStyleUnknown, "/layers/2/nodes/0/style"}},
			{`{"op":"set_style","key":"body","value":null}`, pair{carddoc.CodeStyleUnknown, "/layers/1/nodes/1/style"}},
			{`{"op":"set_copy","key":"invocation","value":null}`, pair{carddoc.CodeTextCopyRef, "/layers/1/nodes/0/copy"}},
			{`{"op":"set_copy","key":"invite_line","value":null}`, pair{carddoc.CodeTextCopyRef, "/layers/1/nodes/1/copy"}},
		} {
			d := sampleDoc(t)
			err := applyErr(t, d, samplePatch(t, tc.op))
			ve := asValidation(t, err)
			if !slices.Contains(pairsOf(ve.Issues), tc.want) {
				t.Errorf("%s: the issue %v is missing; got %v", tc.op, tc.want, pairsOf(ve.Issues))
			}
			var pe *carddoc.PatchError
			if errors.As(err, &pe) {
				t.Errorf("%s: the error is a *PatchError", tc.op)
			}
		}
	})

	t.Run("deleting an entry after its last reference went", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"remove","node":"n9"}`,
			`{"op":"set_copy","key":"invocation","value":null}`,
			`{"op":"set_style","key":"invocation","value":null}`,
		))
		wantChanged(t, res, "n9", "invocation")
		if _, ok := res.Doc.Copy["invocation"]; ok {
			t.Errorf("the copy block is still there")
		}
		if _, ok := res.Doc.Styles["invocation"]; ok {
			t.Errorf("the style is still there")
		}
	})

	t.Run("the key is used as given", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t, `{"op":"set_copy","key":"copy.rsvp","value":{"text":"Kindly reply","approved":true}}`))
		wantChanged(t, res, "copy.rsvp")
		if _, ok := res.Doc.Copy["copy.rsvp"]; !ok {
			t.Errorf("the block is not under the key as given; keys %d", len(res.Doc.Copy))
		}
		if _, ok := res.Doc.Copy["rsvp"]; ok {
			t.Errorf("the prefix was removed from the key")
		}
	})
}

// TestApplyLayers proves AC-05-13: add_layer appends a layer with its nodes
// after the last layer, assigns empty node ids, reconciles the layer member
// with the id of the value; remove_layer takes the nodes of the layer with
// it; and Changed lists the layer id followed by its node ids (B25, B26).
func TestApplyLayers(t *testing.T) {
	const nodes = `[{"id":"hero","type":"shape","path":"M0 0L1 1Z","fill":"foil"},{"type":"text","copy":"copy.invocation","style":"body"},{"type":"asset","ref":"asset:lotus-02"}]`

	t.Run("an empty layer is appended", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t, `{"op":"add_layer","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":[]}}`))
		wantChanged(t, res, "L6")
		if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L2", "L4", "L5", "L6"}) {
			t.Fatalf("layers = %v, want the new layer last", got)
		}
		l := layerByID(t, res.Doc, "L6")
		if l.Plate != carddoc.PlateEmboss || l.Name != "emboss" || len(l.Nodes) != 0 {
			t.Errorf("the new layer is %+v", *l)
		}
		wantNodes(t, res.Doc, "L2", "n4")
		wantNodes(t, res.Doc, "L4", "n9", "n11")
		wantNodes(t, res.Doc, "L5", "n12", "n13")
		if len(d.Layers) != 3 {
			t.Errorf("the layer was added to the input document")
		}
	})

	t.Run("nodes absent or null give an empty layer", func(t *testing.T) {
		for _, value := range []string{
			`{"id":"L6","plate":"emboss","name":"emboss"}`,
			`{"id":"L6","plate":"emboss","name":"emboss","nodes":null}`,
		} {
			d := sampleDoc(t)
			res := applyOK(t, d, samplePatch(t, `{"op":"add_layer","value":`+value+`}`))
			wantChanged(t, res, "L6")
			if l := layerByID(t, res.Doc, "L6"); len(l.Nodes) != 0 {
				t.Errorf("the new layer has %d nodes", len(l.Nodes))
			}
			if enc := mustEncode(t, res.Doc); !bytes.Contains(enc, []byte(`{"id":"L6","plate":"emboss","name":"emboss","nodes":[]}`)) {
				t.Errorf("the encoding does not hold the empty layer: %s", enc)
			}
		}
	})

	t.Run("a layer with nodes", func(t *testing.T) {
		d := sampleDoc(t)
		p := samplePatch(t, `{"op":"add_layer","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":`+nodes+`}}`)
		res := applyOK(t, d, p)
		wantChanged(t, res, "L6", "hero", "n14", "n15")
		wantNodes(t, res.Doc, "L6", "hero", "n14", "n15")
		l, n := nodeByID(t, res.Doc, "n14")
		if l.ID != "L6" || n.Type != carddoc.NodeText || n.Copy != "copy.invocation" || n.Style != "body" {
			t.Errorf("the second node is %+v on %s", *n, l.ID)
		}
		if _, n := nodeByID(t, res.Doc, "n15"); n.Type != carddoc.NodeAsset || n.Ref != "asset:lotus-02" {
			t.Errorf("the third node is %+v", *n)
		}
		if _, n := nodeByID(t, res.Doc, "hero"); n.Type != carddoc.NodeShape || n.Fill != "foil" || n.Path != "M0 0L1 1Z" {
			t.Errorf("the first node is %+v", *n)
		}
		if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L2", "L4", "L5", "L6"}) {
			t.Errorf("layers = %v", got)
		}
		// The next add continues after the ids assigned in the layer.
		next := applyOK(t, res.Doc, patchFor(t, res.Doc, `{"op":"add","layer":"L6","index":0,"value":`+shapeValue+`}`))
		wantChanged(t, next, "n16")
		wantNodes(t, next.Doc, "L6", "n16", "hero", "n14", "n15")
	})

	t.Run("assigned ids count the new layer and its earlier nodes", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t, `{"op":"add_layer","value":{"id":"n20","plate":"process","name":"more","nodes":[{"type":"shape","path":"M0 0L1 1Z"},{"id":"n30","type":"shape","path":"M0 0L1 1Z"},{"type":"shape","path":"M0 0L1 1Z"}]}}`))
		wantChanged(t, res, "n20", "n21", "n30", "n31")
		wantNodes(t, res.Doc, "n20", "n21", "n30", "n31")
	})

	t.Run("the layer member and the id of the value", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			op   string
			want string // "": ErrInvalidValue
		}{
			{"only the value has an id", `{"op":"add_layer","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":[]}}`, "L6"},
			{"only the layer member", `{"op":"add_layer","layer":"L7","value":{"plate":"emboss","name":"emboss","nodes":[]}}`, "L7"},
			{"the layer member and an empty id", `{"op":"add_layer","layer":"L7","value":{"id":"","plate":"emboss","name":"emboss","nodes":[]}}`, "L7"},
			{"the layer member and a null id", `{"op":"add_layer","layer":"L7","value":{"id":null,"plate":"emboss","name":"emboss","nodes":[]}}`, "L7"},
			{"both and equal", `{"op":"add_layer","layer":"L8","value":{"id":"L8","plate":"emboss","name":"emboss","nodes":[]}}`, "L8"},
			{"both and different", `{"op":"add_layer","layer":"L8","value":{"id":"L9","plate":"emboss","name":"emboss","nodes":[]}}`, ""},
			{"both and different in case", `{"op":"add_layer","layer":"l8","value":{"id":"L8","plate":"emboss","name":"emboss","nodes":[]}}`, ""},
			{"neither", `{"op":"add_layer","value":{"plate":"emboss","name":"emboss","nodes":[]}}`, ""},
			{"neither, with an empty id", `{"op":"add_layer","value":{"id":"","plate":"emboss","name":"emboss","nodes":[]}}`, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d := sampleDoc(t)
				p := samplePatch(t, tc.op)
				if tc.want == "" {
					err := applyErr(t, d, p)
					wantPatchError(t, err, 0, carddoc.OpAddLayer, carddoc.ErrInvalidValue)
					return
				}
				res := applyOK(t, d, p)
				wantChanged(t, res, tc.want)
				if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L2", "L4", "L5", tc.want}) {
					t.Errorf("layers = %v, want %s last", got, tc.want)
				}
			})
		}
	})

	t.Run("remove_layer takes its nodes", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t, `{"op":"remove_layer","layer":"L4"}`))
		wantChanged(t, res, "L4", "n9", "n11")
		if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L2", "L5"}) {
			t.Errorf("layers = %v, want L2, L5", got)
		}
		for _, id := range []string{"n9", "n11"} {
			if _, _, ok := res.Doc.Node(id); ok {
				t.Errorf("the node %s of the removed layer is still in the document", id)
			}
		}
		wantNodes(t, res.Doc, "L2", "n4")
		wantNodes(t, res.Doc, "L5", "n12", "n13")
		if len(res.Doc.Copy) != 2 || len(res.Doc.Styles) != 3 {
			t.Errorf("remove_layer deleted a copy block or a style")
		}
		if len(d.Layers) != 3 {
			t.Errorf("the layer was removed from the input document")
		}
	})

	t.Run("remove_layer of an empty layer", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t, `{"op":"move","node":"n4","to_layer":"L4","index":0}`, `{"op":"remove_layer","layer":"L2"}`))
		wantChanged(t, res, "n4", "L2")
		if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L4", "L5"}) {
			t.Errorf("layers = %v, want L4, L5", got)
		}
		wantNodes(t, res.Doc, "L4", "n4", "n9", "n11")
	})

	t.Run("removing the last layer is allowed", func(t *testing.T) {
		d := workedExample()
		res := applyOK(t, d, patchFor(t, d, `{"op":"remove_layer","layer":"L1"}`))
		wantChanged(t, res, "L1", "n1")
		if len(res.Doc.Layers) != 0 {
			t.Errorf("the result has %d layers, want none", len(res.Doc.Layers))
		}
		if enc := mustEncode(t, res.Doc); !bytes.HasSuffix(enc, []byte(`"layers":[]}`)) {
			t.Errorf("the encoding does not end with an empty layers array: %s", enc)
		}
	})

	t.Run("every layer removed and one added", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"remove_layer","layer":"L5"}`,
			`{"op":"remove_layer","layer":"L2"}`,
			`{"op":"remove_layer","layer":"L4"}`,
			`{"op":"add_layer","layer":"L2","value":{"plate":"foil","name":"again","nodes":[{"type":"text","bind":"fact:bride","style":"names"}]}}`,
		))
		wantChanged(t, res, "L5", "n12", "n13", "L2", "n4", "L4", "n9", "n11", "n1")
		if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L2"}) {
			t.Errorf("layers = %v, want only the new L2", got)
		}
		wantNodes(t, res.Doc, "L2", "n1")
		if l := layerByID(t, res.Doc, "L2"); l.Plate != carddoc.PlateFoil || l.Name != "again" {
			t.Errorf("the new layer is %+v", *l)
		}
	})

	t.Run("added then removed", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, samplePatch(t,
			`{"op":"add_layer","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":`+nodes+`}}`,
			`{"op":"remove_layer","layer":"L6"}`,
		))
		wantChanged(t, res, "L6", "hero", "n14", "n15")
		want := d.Clone()
		want.Version++
		if !res.Doc.Equal(want) {
			t.Errorf("adding and removing a layer changed more than the version")
		}
	})
}

// warnDoc returns a valid document of 127 x 178 mm with bleed 3 and safe 5,
// three empty layers (process, foil, emboss), a CMYK swatch ink and a spot
// swatch gold.
func warnDoc() *carddoc.Doc {
	return &carddoc.Doc{
		ID:      "card_w1",
		Version: 1,
		Size:    carddoc.Size{WMM: 127, HMM: 178, BleedMM: 3, SafeMM: 5},
		Locale:  carddoc.Locale{Lang: "en", Script: "Latn", Dir: "ltr"},
		Swatches: map[string]carddoc.Swatch{
			"ink":  cmyk(0, 0, 0, 100),
			"gold": {Spot: "GoldFoil", Preview: "#C9A227"},
		},
		Styles: map[string]carddoc.TextStyle{"body": {Font: "f1", SizePt: 9, Fill: "ink"}},
		Copy:   map[string]carddoc.CopyBlock{"line": {Text: "Together with their families", Approved: true}},
		Layers: []carddoc.Layer{
			{ID: "P", Plate: carddoc.PlateProcess, Name: "art", Nodes: []carddoc.Node{}},
			{ID: "F", Plate: carddoc.PlateFoil, Name: "foil", Nodes: []carddoc.Node{}},
			{ID: "E", Plate: carddoc.PlateEmboss, Name: "emboss", Nodes: []carddoc.Node{}},
		},
	}
}

func warnText(id string, x, y float64) carddoc.Node {
	return carddoc.Node{ID: id, Type: carddoc.NodeText, Copy: "copy.line", Style: "body", AtMM: &[2]float64{x, y}}
}

func warnAsset(id, fill string, box ...float64) carddoc.Node {
	n := carddoc.Node{ID: id, Type: carddoc.NodeAsset, Ref: "asset:lotus-02", Fill: fill}
	if len(box) == 4 {
		n.BoxMM = &[4]float64{box[0], box[1], box[2], box[3]}
	}
	return n
}

// TestApplyWarnings proves AC-05-14: W1 for a process fill on foil and emboss
// and not on process or for a spot fill; W2 and W3 at, inside and beyond
// their boundaries; W1, W2, W3 in that order for one node and nodes in
// document order; nil when there is none; and warnings for nodes the patch
// did not touch (B35-B37).
func TestApplyWarnings(t *testing.T) {
	const (
		w2 = ": text anchor is outside the safe zone"
		w3 = ": box is outside the bleed box"
	)
	w1 := func(id, plate, swatch string) string {
		return id + " on " + plate + ": fill " + swatch + " is a process colour"
	}
	const (
		layerP = 0
		layerF = 1
		layerE = 2
	)
	type placed struct {
		layer int
		node  carddoc.Node
	}
	on := func(layer int, n carddoc.Node) placed { return placed{layer, n} }
	with := func(n carddoc.Node, f func(n *carddoc.Node)) carddoc.Node { f(&n); return n }

	for _, tc := range []struct {
		name  string
		nodes []placed
		want  []string
	}{
		{name: "no node", want: nil},

		// W2: the safe zone is 5..122 by 5..173.
		{name: "anchor on the top-left corner of the safe zone", nodes: []placed{on(layerP, warnText("t1", 5, 5))}},
		{name: "anchor on the bottom-right corner of the safe zone", nodes: []placed{on(layerP, warnText("t1", 122, 173))}},
		{name: "anchor in the middle", nodes: []placed{on(layerP, warnText("t1", 63.5, 89))}},
		{name: "anchor left of the safe zone", nodes: []placed{on(layerP, warnText("t1", 4.9, 50))}, want: []string{"t1" + w2}},
		{name: "anchor below the safe zone", nodes: []placed{on(layerP, warnText("t1", 63.5, 173.1))}, want: []string{"t1" + w2}},
		{name: "anchor right of the safe zone", nodes: []placed{on(layerP, warnText("t1", 122.1, 50))}, want: []string{"t1" + w2}},
		{name: "anchor above the safe zone", nodes: []placed{on(layerP, warnText("t1", 50, 4.9))}, want: []string{"t1" + w2}},
		{name: "anchor outside the card", nodes: []placed{on(layerP, warnText("t1", -20, 400))}, want: []string{"t1" + w2}},
		{name: "text without anchor", nodes: []placed{on(layerP, with(warnText("t1", 0, 0), func(n *carddoc.Node) { n.AtMM = nil }))}},
		{name: "anchor of an asset outside the safe zone", nodes: []placed{on(layerP, with(warnAsset("a1", "ink"), func(n *carddoc.Node) { n.AtMM = &[2]float64{1, 1} }))}},

		// W3: the bleed box is -3..130 by -3..181.
		{name: "box touching the four bleed edges", nodes: []placed{on(layerP, warnAsset("a1", "ink", -3, -3, 133, 184))}},
		{name: "box inside the card", nodes: []placed{on(layerP, warnAsset("a1", "ink", 8, 8, 111, 162))}},
		{name: "box left of the bleed", nodes: []placed{on(layerP, warnAsset("a1", "ink", -3.1, 0, 10, 10))}, want: []string{"a1" + w3}},
		{name: "box right of the bleed", nodes: []placed{on(layerP, warnAsset("a1", "ink", 0, 0, 130.1, 10))}, want: []string{"a1" + w3}},
		{name: "box above the bleed", nodes: []placed{on(layerP, warnAsset("a1", "ink", 0, -3.1, 10, 10))}, want: []string{"a1" + w3}},
		{name: "box below the bleed", nodes: []placed{on(layerP, warnAsset("a1", "ink", 0, 0, 10, 181.1))}, want: []string{"a1" + w3}},
		{name: "box of a text node outside the bleed", nodes: []placed{on(layerP, with(warnText("t1", 50, 50), func(n *carddoc.Node) { n.BoxMM = &[4]float64{120, 10, 20, 10} }))}, want: []string{"t1" + w3}},
		{name: "rotation is ignored", nodes: []placed{on(layerP, with(warnAsset("a1", "ink", -3, -3, 133, 184), func(n *carddoc.Node) { n.RotateDeg = 45 }))}},

		// W1: a process colour on a foil or emboss plate.
		{name: "process fill on process", nodes: []placed{on(layerP, warnAsset("a1", "ink", 8, 8, 10, 10))}},
		{name: "process fill on foil", nodes: []placed{on(layerF, warnAsset("a1", "ink", 8, 8, 10, 10))}, want: []string{w1("a1", "foil", "ink")}},
		{name: "process fill on emboss", nodes: []placed{on(layerE, warnAsset("a1", "ink", 8, 8, 10, 10))}, want: []string{w1("a1", "emboss", "ink")}},
		{name: "spot fill on foil", nodes: []placed{on(layerF, warnAsset("a1", "gold", 8, 8, 10, 10))}},
		{name: "spot fill on emboss", nodes: []placed{on(layerE, warnAsset("a1", "gold", 8, 8, 10, 10))}},
		{name: "no fill on foil", nodes: []placed{on(layerF, warnAsset("a1", "", 8, 8, 10, 10))}},
		{name: "process stroke on foil is not looked at", nodes: []placed{on(layerF, with(warnAsset("a1", "gold", 8, 8, 10, 10), func(n *carddoc.Node) { n.Stroke = "ink"; n.StrokeMM = 0.3 }))}},
		{name: "process fill of the style on foil is not looked at", nodes: []placed{on(layerF, warnText("t1", 50, 50))}},
		{name: "process fill of the override on foil is not looked at", nodes: []placed{on(layerE, with(warnText("t1", 50, 50), func(n *carddoc.Node) { n.StyleOver = &carddoc.TextStyle{Fill: "ink"} }))}},
		{name: "text with a process fill on foil", nodes: []placed{on(layerF, with(warnText("t1", 50, 50), func(n *carddoc.Node) { n.Fill = "ink" }))}, want: []string{w1("t1", "foil", "ink")}},

		// Order.
		{name: "W1 before W3 on one node", nodes: []placed{on(layerF, warnAsset("a1", "ink", 0, 0, 130.1, 10))},
			want: []string{w1("a1", "foil", "ink"), "a1" + w3}},
		{name: "W2 before W3 on one node", nodes: []placed{on(layerP, with(warnText("t1", 1, 1), func(n *carddoc.Node) { n.BoxMM = &[4]float64{-10, 0, 5, 5} }))},
			want: []string{"t1" + w2, "t1" + w3}},
		{name: "W1, W2 and W3 on one node", nodes: []placed{on(layerE, with(warnText("t1", 1, 1), func(n *carddoc.Node) { n.Fill = "ink"; n.BoxMM = &[4]float64{-10, 0, 5, 5} }))},
			want: []string{w1("t1", "emboss", "ink"), "t1" + w2, "t1" + w3}},
		{name: "document order", nodes: []placed{
			on(layerE, warnAsset("z9", "ink", 8, 8, 10, 10)),
			on(layerP, warnText("t2", 0, 0)),
			on(layerF, warnAsset("b1", "ink", 8, 8, 10, 10)),
			on(layerP, warnAsset("a0", "ink", 8, 8, 10, 10)),
			on(layerF, warnAsset("a2", "gold", 0, 0, 10, 181.1)),
			on(layerP, warnText("t1", 126, 177)),
			on(layerE, warnAsset("a3", "ink", -4, 8, 10, 10)),
		}, want: []string{
			"t2" + w2, "t1" + w2,
			w1("b1", "foil", "ink"), "a2" + w3,
			w1("z9", "emboss", "ink"), w1("a3", "emboss", "ink"), "a3" + w3,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := warnDoc()
			for _, pl := range tc.nodes {
				d.Layers[pl.layer].Nodes = append(d.Layers[pl.layer].Nodes, pl.node)
			}
			if err := carddoc.Validate(d); err != nil {
				t.Fatalf("test error: the document is invalid: %v", err)
			}
			// The patch touches no node: the warnings come from the document.
			res := applyOK(t, d, patchFor(t, d, `{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`))
			wantChanged(t, res, "leaf")
			if !slices.Equal(res.Warnings, tc.want) {
				t.Errorf("Warnings = %q\nwant %q", res.Warnings, tc.want)
			}
			if len(tc.want) == 0 && res.Warnings != nil {
				t.Errorf("Warnings = %#v, want nil when there is none", res.Warnings)
			}
			for _, w := range res.Warnings {
				if strings.Contains(w, "Together") || strings.Contains(w, reasonMarker) {
					t.Errorf("the warning %q repeats copy text or the reason", w)
				}
			}
		})
	}

	t.Run("warnings follow the result, not the input", func(t *testing.T) {
		d := warnDoc()
		d.Layers[layerP].Nodes = []carddoc.Node{warnText("t1", 50, 50), warnAsset("a1", "ink", 8, 8, 10, 10)}
		d.Layers[layerF].Nodes = []carddoc.Node{warnAsset("a2", "ink", 8, 8, 10, 10)}

		res := applyOK(t, d, patchFor(t, d, `{"op":"update","node":"t1","set":{"at_mm":[1,1]}}`))
		if want := []string{"t1" + w2, w1("a2", "foil", "ink")}; !slices.Equal(res.Warnings, want) {
			t.Errorf("after moving the anchor out: Warnings = %q, want %q", res.Warnings, want)
		}
		res = applyOK(t, d, patchFor(t, d, `{"op":"move","node":"a2","to_layer":"P"}`, `{"op":"move","node":"a1","to_layer":"E"}`))
		if want := []string{w1("a1", "emboss", "ink")}; !slices.Equal(res.Warnings, want) {
			t.Errorf("after swapping the plates: Warnings = %q, want %q", res.Warnings, want)
		}
		res = applyOK(t, d, patchFor(t, d, `{"op":"update","node":"a2","set":{"fill":"gold"}}`))
		if res.Warnings != nil {
			t.Errorf("after giving a2 a spot fill: Warnings = %q, want nil", res.Warnings)
		}
		res = applyOK(t, d, patchFor(t, d, `{"op":"set_swatch","key":"ink","value":{"spot":"BlackFoil"}}`))
		if res.Warnings != nil {
			t.Errorf("after making ink a spot colour: Warnings = %q, want nil", res.Warnings)
		}
		res = applyOK(t, d, patchFor(t, d, `{"op":"set_swatch","key":"gold","value":{"cmyk":[0,20,60,20]}}`, `{"op":"update","node":"a2","set":{"fill":"gold","box_mm":[0,0,131,10]}}`))
		if want := []string{w1("a2", "foil", "gold"), "a2" + w3}; !slices.Equal(res.Warnings, want) {
			t.Errorf("after making gold a process colour: Warnings = %q, want %q", res.Warnings, want)
		}
		res = applyOK(t, d, patchFor(t, d, `{"op":"remove_layer","layer":"F"}`))
		if res.Warnings != nil {
			t.Errorf("after removing the foil layer: Warnings = %q, want nil", res.Warnings)
		}
	})

	t.Run("ids and keys are written as they are", func(t *testing.T) {
		d := warnDoc()
		d.Swatches["deep red"] = cmyk(22, 100, 88, 28)
		d.Layers[layerF].Nodes = []carddoc.Node{warnAsset("frame 1", "deep red", 8, 8, 10, 10)}
		res := applyOK(t, d, patchFor(t, d, `{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`))
		if want := []string{"frame 1 on foil: fill deep red is a process colour"}; !slices.Equal(res.Warnings, want) {
			t.Errorf("Warnings = %q, want %q", res.Warnings, want)
		}
	})
}

// applyErrorInSet reports whether err is one of the errors of Apply (B42).
func applyErrorInSet(err error, ops int) (string, bool) {
	var pe *carddoc.PatchError
	if errors.As(err, &pe) && pe != nil {
		if pe.Op < 0 || pe.Op >= ops {
			return fmt.Sprintf("PatchError.Op = %d with %d operations", pe.Op, ops), false
		}
		if !strings.HasPrefix(pe.Error(), "carddoc:") {
			return "PatchError.Error() does not start with carddoc:", false
		}
		for _, s := range opSentinels {
			if errors.Is(err, s) {
				return "", true
			}
		}
		return "the *PatchError wraps none of the eight sentinels", false
	}
	var ve *carddoc.ValidationError
	if errors.As(err, &ve) && ve != nil {
		if len(ve.Issues) == 0 {
			return "the *ValidationError has no issue", false
		}
		return "", true
	}
	for _, s := range []error{
		carddoc.ErrNilDoc, carddoc.ErrEmptyPatch, carddoc.ErrWrongCard,
		carddoc.ErrVersionConflict, carddoc.ErrTooLarge, carddoc.ErrEncode,
	} {
		if errors.Is(err, s) {
			return "", true
		}
	}
	return "the error is not in the set of Apply", false
}

// FuzzApply proves AC-05-18: for a decoded document and a parsed patch, Apply
// never panics; the input document encodes to the same bytes afterwards; on
// error the result is nil and the error is in the set of B42; when card and
// version match and TouchesFacts is true the error is ErrFactsLocked; on
// success the invariants of B33 and B34 hold, the result validates and
// survives a round trip (B31-B34, B38, B40, B42).
func FuzzApply(f *testing.F) {
	sample := readSample(f)
	f.Add(sample, readSheetPatch(f))
	all := make([]string, 0, len(exampleOps))
	for _, ex := range exampleOps {
		f.Add(sample, []byte(patchText(sampleID, sampleVersion, ex.text)))
		all = append(all, ex.text)
	}
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, all[:len(all)-1]...)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, everyKindOps...)))
	f.Add(sample, []byte(patchText(sampleID, 13, exampleOps[0].text)))
	f.Add(sample, []byte(patchText("card_other", sampleVersion, exampleOps[0].text)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"update","node":"n12","set":{"text":"`+brideBangla+`"}}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"update","node":"n99","set":{"fill":"ink"}}`, `{"op":"update","node":"n12","set":{"bind":"`+hostNastaliq+`"}}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"add","layer":"L4","value":{"type":"text","bind":"fact:bride","caption":"`+groomDeva+`"}}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"update","node":"n12","set":{"bind":null}}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"set_swatch","key":"ink","value":null}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"set_copy","key":"invocation","value":null}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"update","node":"n4","set":{"opacity":2,"style.color":1,"at_mm":[1]}}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"move","node":"n4","to_layer":"L4","index":-1}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"add","layer":"L4","index":99,"value":null}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"add_layer","layer":"L7","value":{"id":"L6","nodes":[{"id":"n4"},{}]}}`)))
	f.Add(sample, []byte(patchText(sampleID, sampleVersion, `{"op":"remove_layer","layer":"L2"}`, `{"op":"remove_layer","layer":"L4"}`, `{"op":"remove_layer","layer":"L5"}`)))
	f.Add([]byte(workedExampleJSON), []byte(patchText("c1", 1, `{"op":"add","layer":"L1","value":`+shapeValue+`}`, `{"op":"remove","node":"n1"}`)))
	f.Add([]byte(smallJSON), []byte(patchText("c1", 1, `{"op":"update","node":"n1","set":{"style.size_pt":null,"copy":null,"bind":"fact:bride"}}`, `{"op":"set_copy","key":"line","value":null}`, `{"op":"set_style","key":"body","value":null}`)))

	f.Fuzz(func(t *testing.T, docJSON, patchJSON []byte) {
		d, err := carddoc.Decode(docJSON)
		if err != nil {
			return
		}
		p, err := carddoc.ParsePatch(patchJSON)
		if err != nil {
			return
		}
		before, err := d.Encode()
		if err != nil {
			t.Fatalf("Encode of a decoded document fails: %v", err)
		}
		snap := snapshot(p)
		touches := p.TouchesFacts()

		res, err := carddoc.Apply(d, p)

		after, encErr := d.Encode()
		if encErr != nil || !bytes.Equal(before, after) {
			t.Fatalf("Apply modified its input document (%v)\nbefore: %s\nafter:  %s", encErr, before, after)
		}
		if got := snapshot(p); got != snap {
			t.Fatalf("Apply modified its patch\nbefore: %s\nafter:  %s", snap, got)
		}
		fits := p.Card == d.ID && p.BaseVersion == d.Version

		if err != nil {
			if res != nil {
				t.Fatalf("Apply returns a non-nil result together with the error %v", err)
			}
			if why, ok := applyErrorInSet(err, len(p.Ops)); !ok {
				t.Fatalf("%s: %v (%T)", why, err, err)
			}
			var pe *carddoc.PatchError
			isOp := errors.As(err, &pe)
			switch {
			case p.Card != d.ID:
				if !errors.Is(err, carddoc.ErrWrongCard) || isOp {
					t.Fatalf("a patch for another card fails with %v, want a plain ErrWrongCard", err)
				}
			case p.BaseVersion != d.Version:
				if !errors.Is(err, carddoc.ErrVersionConflict) || isOp {
					t.Fatalf("a patch with another base version fails with %v, want a plain ErrVersionConflict", err)
				}
			case touches:
				if !errors.Is(err, carddoc.ErrFactsLocked) || !isOp {
					t.Fatalf("a patch that touches facts fails with %v, want a *PatchError that is ErrFactsLocked", err)
				}
			}
			if !(fits && touches) && errors.Is(err, carddoc.ErrFactsLocked) {
				t.Fatalf("ErrFactsLocked for a patch with fits = %t and TouchesFacts = %t: %v", fits, touches, err)
			}
			if isOp && pe.Kind != p.Ops[pe.Op].Op {
				t.Fatalf("PatchError.Kind = %q, operation %d is %q", pe.Kind, pe.Op, p.Ops[pe.Op].Op)
			}
			if errors.Is(err, carddoc.ErrNilDoc) || errors.Is(err, carddoc.ErrEmptyPatch) || errors.Is(err, carddoc.ErrInvalidOp) {
				t.Fatalf("a decoded document and a parsed patch fail with %v", err)
			}

			// B39: the same inputs fail the same way.
			res2, err2 := carddoc.Apply(d, p)
			if res2 != nil || err2 == nil {
				t.Fatalf("a second Apply gives %v, %v after the error %v", res2, err2, err)
			}
			var pe2 *carddoc.PatchError
			if errors.As(err2, &pe2) != isOp || (isOp && (pe2.Op != pe.Op || pe2.Kind != pe.Kind)) {
				t.Fatalf("a second Apply fails differently: %v, then %v", err, err2)
			}
			return
		}

		if !fits {
			t.Fatalf("Apply succeeds for the card %q at base %d on the document %q at version %d", p.Card, p.BaseVersion, d.ID, d.Version)
		}
		if touches {
			t.Fatalf("Apply succeeds for a patch that touches facts")
		}
		checkResult(t, d, p, res)
		if t.Failed() {
			t.FailNow()
		}
		enc, err := res.Doc.Encode()
		if err != nil {
			t.Fatalf("Encode of the result fails: %v", err)
		}
		if len(enc) > carddoc.MaxDocBytes {
			t.Fatalf("the result encodes to %d bytes, more than MaxDocBytes", len(enc))
		}
		back, err := carddoc.Decode(enc)
		if err != nil || back == nil || !back.Equal(res.Doc) {
			t.Fatalf("Decode of the encoded result is not Equal to it (%v)\n%s", err, enc)
		}

		// B39: the same inputs give the same result.
		res2, err2 := carddoc.Apply(d, p)
		if err2 != nil || res2 == nil || res2.Doc == nil {
			t.Fatalf("a second Apply gives %v, %v after a success", res2, err2)
		}
		if !res2.Doc.Equal(res.Doc) || res2.Version != res.Version ||
			!slices.Equal(res2.Changed, res.Changed) || !slices.Equal(res2.Warnings, res.Warnings) {
			t.Fatalf("a second Apply gives a different result\nfirst:  %v %q\nsecond: %v %q", res.Changed, res.Warnings, res2.Changed, res2.Warnings)
		}
	})
}
