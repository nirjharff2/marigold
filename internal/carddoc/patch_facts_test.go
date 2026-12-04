package carddoc_test

import (
	"errors"
	"testing"

	"marigold/internal/carddoc"
)

// The eight member names that could hold literal text, and the names that
// begin with "facts": the forbidden names of the specification.
var (
	literalNames = []string{"text", "content", "literal", "value", "raw", "string", "caption", "label"}
	factsNames   = []string{"facts_sha256", "facts", "facts.bride", "factsheet"}
)

// The fact values a patch tries to write in these tests. None may reach an
// error text.
var factMarkers = []string{brideLatin, brideBangla, groomDeva, hostNastaliq, dateValue, venueValue}

// factCase is one patch for the sample, at its version, and whether it
// touches facts. A case gives its operations as JSON texts (parsed by
// ParsePatch) or as Go values (shapes and bytes ParsePatch would refuse).
type factCase struct {
	name  string
	ops   []string
	built []carddoc.Op
	want  bool
	op    int // when want: the lowest index of an offending operation
}

func (c factCase) patch(tb testing.TB) *carddoc.Patch {
	tb.Helper()
	if c.built != nil {
		return &carddoc.Patch{Card: sampleID, BaseVersion: sampleVersion, Ops: c.built, Reason: reasonMarker}
	}
	return samplePatch(tb, c.ops...)
}

// factCases returns the rows of B11-B14.
func factCases() []factCase {
	var cases []factCase
	yes := func(name string, ops ...string) {
		cases = append(cases, factCase{name: name, ops: ops, want: true})
	}
	no := func(name string, ops ...string) {
		cases = append(cases, factCase{name: name, ops: ops})
	}
	q := func(s string) string { return `"` + s + `"` }
	update := func(set string) string { return `{"op":"update","node":"n12","set":{` + set + `}}` }
	add := func(value string) string { return `{"op":"add","layer":"L4","value":` + value + `}` }

	// B11: a forbidden set key, whatever its value.
	for i, k := range append(append([]string{}, factsNames...), literalNames...) {
		yes("set key "+k, update(q(k)+":"+q(factMarkers[i%len(factMarkers)])))
	}
	yes("set key text with null", update(`"text":null`))
	yes("set key facts_sha256 with null", update(`"facts_sha256":null`))
	yes("set key facts_sha256 with a hash", update(`"facts_sha256":"`+emptyFactsHash+`"`))
	yes("set key text next to layout keys", update(`"at_mm":[63.5,102],"style.size_pt":30,"text":`+q(brideBangla)))
	yes("set key content on a node that does not exist", `{"op":"update","node":"n99","set":{"content":`+q(groomDeva)+`}}`)

	// B12: a bind that is neither null nor a well-formed reference.
	for name, v := range map[string]string{
		"empty":            `""`,
		"prefix only":      `"fact:"`,
		"upper case":       `"fact:Bride"`,
		"without prefix":   `"bride"`,
		"trailing space":   `"fact:bride "`,
		"a Bangla name":    q(brideBangla),
		"a Latin name":     q(brideLatin),
		"a Nastaliq name":  q(hostNastaliq),
		"a number":         `7`,
		"an object":        `{}`,
		"an array":         `["fact:bride"]`,
		"true":             `true`,
		"a copy reference": `"copy.invocation"`,
	} {
		yes("bind set to "+name, update(`"bind":`+v))
		yes("add with bind "+name, add(`{"type":"text","bind":`+v+`,"style":"names"}`))
	}
	yes("add_layer with a node bound to a name", `{"op":"add_layer","value":{"id":"L6","plate":"foil","name":"foil","nodes":[{"type":"text","bind":"fact:groom"},{"type":"text","bind":`+q(groomDeva)+`}]}}`)
	yes("add with a bind deep inside the value", add(`{"type":"text","copy":"copy.invocation","style_over":{"bind":`+q(brideLatin)+`}}`))

	// B13: a forbidden member at any depth of the value of add and add_layer.
	for i, k := range append(append([]string{}, literalNames...), "facts_sha256", "facts") {
		yes("add with the member "+k, add(`{"type":"text","copy":"copy.invocation","style":"body",`+q(k)+":"+q(factMarkers[i%len(factMarkers)])+`}`))
	}
	yes("add with text and a well-formed bind", add(`{"type":"text","bind":"fact:bride","text":`+q(brideBangla)+`}`))
	yes("add with text null", add(`{"type":"text","copy":"copy.invocation","text":null}`))
	yes("add with text inside style_over", add(`{"type":"text","copy":"copy.invocation","style_over":{"size_pt":12,"text":`+q(hostNastaliq)+`}}`))
	yes("add with label deep inside arrays", add(`{"type":"text","copy":"copy.invocation","at_mm":[1,{"deep":[[{"label":`+q(dateValue)+`}]]}]}`))
	yes("add with a value that is an array holding caption", add(`[{"caption":`+q(venueValue)+`}]`))
	yes("add_layer whose second node has text", `{"op":"add_layer","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":[{"type":"text","copy":"copy.invocation"},{"type":"text","copy":"copy.invocation","text":`+q(brideBangla)+`}]}}`)
	yes("add_layer with facts_sha256 on the layer", `{"op":"add_layer","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":[],"facts_sha256":"`+emptyFactsHash+`"}}`)

	// The lowest offending index is reported.
	cases = append(cases,
		factCase{name: "second operation offends, first is clean", want: true, op: 1, ops: []string{
			`{"op":"move","node":"n4","to_layer":"L5"}`, update(`"text":` + q(brideLatin)),
		}},
		factCase{name: "second operation offends, first names an unknown node", want: true, op: 1, ops: []string{
			`{"op":"update","node":"n99","set":{"fill":"ink"}}`, update(`"bind":` + q(groomDeva)),
		}},
		factCase{name: "third and fourth operations offend", want: true, op: 2, ops: []string{
			`{"op":"remove","node":"n9"}`, `{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
			add(`{"type":"text","text":` + q(brideBangla) + `}`), update(`"facts":1`),
		}},
	)

	// Shapes and bytes only a Go-built patch can have (B10: every operation
	// is inspected whatever its shape; B13: duplicates count).
	cases = append(cases,
		factCase{name: "built: add with a duplicate text member", want: true, built: []carddoc.Op{
			{Op: carddoc.OpAdd, Layer: "L4", Value: raw(`{"type":"text","copy":"copy.invocation","text":"a","text":` + q(brideBangla) + `}`)},
		}},
		factCase{name: "built: add with a second, forbidden bind", want: true, built: []carddoc.Op{
			{Op: carddoc.OpAdd, Layer: "L4", Value: raw(`{"type":"text","bind":"fact:bride","bind":` + q(groomDeva) + `}`)},
		}},
		factCase{name: "built: move with a forbidden set key", want: true, built: []carddoc.Op{
			{Op: carddoc.OpMove, Node: "n4", ToLayer: "L5", Set: rawSet{"text": raw(q(hostNastaliq))}},
		}},
		factCase{name: "built: remove with a forbidden bind in set", want: true, built: []carddoc.Op{
			{Op: carddoc.OpRemove, Node: "n9", Set: rawSet{"bind": raw(q(brideLatin))}},
		}},
		factCase{name: "built: unknown kind with a forbidden set key", want: true, built: []carddoc.Op{
			{Op: "explode", Set: rawSet{"facts_sha256": raw(`null`)}},
		}},
		factCase{name: "built: update whose set value is not JSON, under a forbidden key", want: true, built: []carddoc.Op{
			{Op: carddoc.OpUpdate, Node: "n12", Set: rawSet{"caption": raw(`{"broken`)}},
		}},
		factCase{name: "built: second operation offends", want: true, op: 1, built: []carddoc.Op{
			{Op: carddoc.OpRemove, Node: "n9"},
			{Op: carddoc.OpAddLayer, Value: raw(`{"id":"L6","plate":"foil","name":"foil","nodes":[{"type":"text","label":` + q(venueValue) + `}]}`)},
		}},
	)

	// B14: nothing else touches facts.
	no("the sheet patch", exampleOps[0].text, exampleOps[1].text)
	no("update with every other path of the vocabulary", update(`"at_mm":[1,2],"box_mm":[1,2,3,4],"fill":"ink","stroke":"ink","stroke_mm":0.2,"path":"M0 0L1 1Z","rotate_deg":3,"opacity":0.5,"style":"body","copy":"copy.invocation","ref":"asset:lotus-02","style.font":"f1","style.size_pt":30,"style.align":"end","style.leading":1.2,"style.tracking_em":0.1,"style.fill":"foil"`))
	no("bind re-pointed to another reference", update(`"bind":"fact:groom"`))
	no("bind re-pointed to a key the card does not require", update(`"bind":"fact:venue_2"`))
	no("bind set to null", update(`"bind":null`))
	no("bind null and copy set", update(`"bind":null,"copy":"copy.invocation"`))
	no("copy set to a reference", update(`"copy":"copy.invite_line"`))
	no("copy set to any string", update(`"copy":"anything at all"`))
	no("move", `{"op":"move","node":"n4","to_layer":"L5"}`)
	no("move by index", `{"op":"move","node":"n13","index":0}`)
	no("remove", `{"op":"remove","node":"n12"}`)
	no("remove_layer", `{"op":"remove_layer","layer":"L5"}`)
	no("set_copy with its text member", `{"op":"set_copy","key":"rsvp","value":{"text":"Kindly reply","lang":"en","approved":true}}`)
	no("set_copy named text", `{"op":"set_copy","key":"text","value":{"text":"Kindly reply","approved":true}}`)
	no("set_copy with null", `{"op":"set_copy","key":"invocation","value":null}`)
	no("set_copy with forbidden members in its value", `{"op":"set_copy","key":"facts","value":{"text":"x","bind":"y","facts_sha256":"z","label":1}}`)
	no("set_swatch", `{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`)
	no("set_swatch with a forbidden key and members", `{"op":"set_swatch","key":"facts_sha256","value":{"text":"x","bind":7}}`)
	no("set_style", `{"op":"set_style","key":"small","value":{"font":"f1","size_pt":8,"fill":"ink"}}`)
	no("set_style with a forbidden key and members", `{"op":"set_style","key":"text","value":{"text":"x","bind":"y","caption":"z"}}`)
	no("add with a well-formed bind", add(`{"type":"text","bind":"fact:venue","style":"names","at_mm":[63.5,140]}`))
	no("add with bind null and a copy", add(`{"type":"text","bind":null,"copy":"copy.invocation"}`))
	no("add with a copy", add(textValue))
	no("add of a shape", add(shapeValue))
	no("add whose strings equal forbidden names", add(`{"type":"text","copy":"text","style":"label","fill":"facts"}`))
	no("add with an undeclared member that is not forbidden", add(`{"type":"text","copy":"copy.invocation","colour":"red","Text":"x","my_text":"y","fact":"z"}`))
	no("add_layer with clean nodes", `{"op":"add_layer","value":{"id":"L6","plate":"foil","name":"foil","nodes":[{"type":"text","bind":"fact:bride"},{"type":"text","copy":"copy.invocation"}]}}`)
	no("add_layer without nodes", `{"op":"add_layer","layer":"L6","value":{"plate":"emboss","name":"emboss"}}`)
	for _, k := range []string{"style.color", "id", "type", "Text", "TEXT", "my_text", "text_", "style.text", "fact", "Facts", "fact:bride", "style_over", "name", ""} {
		no("unknown path "+q(k), update(q(k)+`:"x"`))
	}
	no("every example of the specification", func() []string {
		all := make([]string, 0, len(exampleOps))
		for _, ex := range exampleOps {
			all = append(all, ex.text)
		}
		return all
	}()...)

	cases = append(cases,
		factCase{name: "built: add whose value is not valid JSON", built: []carddoc.Op{
			{Op: carddoc.OpAdd, Layer: "L4", Value: raw(`{"type":"text","text":"x"`)},
		}},
		factCase{name: "built: add_layer whose value is not valid JSON", built: []carddoc.Op{
			{Op: carddoc.OpAddLayer, Value: raw(`{"id":"L6","nodes":[{"bind":"x","text":"y"}`)},
		}},
		factCase{name: "built: remove carrying a value with text", built: []carddoc.Op{
			{Op: carddoc.OpRemove, Node: "n9", Value: raw(`{"text":"x","bind":"y"}`)},
		}},
		factCase{name: "built: update carrying a value with text", built: []carddoc.Op{
			{Op: carddoc.OpUpdate, Node: "n12", Set: rawSet{"fill": raw(`"ink"`)}, Value: raw(`{"text":"x"}`)},
		}},
		factCase{name: "built: operation without members", built: []carddoc.Op{{}}},
		factCase{name: "built: unknown kind", built: []carddoc.Op{{Op: "explode", Node: "n9", Index: intp(-1)}}},
	)
	return cases
}

// TestTouchesFacts proves AC-05-6: TouchesFacts is true for every forbidden
// write (a forbidden set key, a bind that is not a well-formed reference, a
// forbidden member in the value of add and add_layer) and false for layout,
// style, swatch and copy changes and for re-pointing a binding; it is false
// for a nil and for an empty patch and never modifies the patch (B10-B14).
func TestTouchesFacts(t *testing.T) {
	names := map[string]bool{}
	for _, tc := range factCases() {
		if names[tc.name] {
			t.Fatalf("test error: two rows are named %q", tc.name)
		}
		names[tc.name] = true
		t.Run(tc.name, func(t *testing.T) {
			p := tc.patch(t)
			snap := snapshot(p)
			for range 3 {
				if got := p.TouchesFacts(); got != tc.want {
					t.Fatalf("TouchesFacts() = %t, want %t\n%s", got, tc.want, snap)
				}
			}
			if got := snapshot(p); got != snap {
				t.Errorf("TouchesFacts modified the patch\nbefore: %s\nafter:  %s", snap, got)
			}
		})
	}

	t.Run("nil patch", func(t *testing.T) {
		var p *carddoc.Patch
		if p.TouchesFacts() {
			t.Errorf("TouchesFacts of a nil patch is true")
		}
	})
	t.Run("patch without operations", func(t *testing.T) {
		for _, p := range []*carddoc.Patch{
			{},
			{Card: sampleID, BaseVersion: sampleVersion, Reason: brideBangla},
			{Card: "text", BaseVersion: 1, Ops: []carddoc.Op{}, Reason: "facts"},
		} {
			if p.TouchesFacts() {
				t.Errorf("TouchesFacts of a patch without operations is true: %s", snapshot(p))
			}
		}
	})
	t.Run("the reason is not read", func(t *testing.T) {
		p := mustParse(t, `{"card":"card_0192f3a1","base_version":14,"ops":[{"op":"remove","node":"n9"}],"reason":"text facts_sha256 bind"}`)
		if p.TouchesFacts() {
			t.Errorf("TouchesFacts is true because of the reason")
		}
	})
}

// TestApplyFactsLocked proves AC-05-6 for Apply: every patch for which
// TouchesFacts is true fails with a *PatchError that is ErrFactsLocked and
// names the first offending operation, with a nil result, an unchanged
// document and an error text without any fact value; and no patch for which
// it is false fails with ErrFactsLocked (B15).
func TestApplyFactsLocked(t *testing.T) {
	for _, tc := range factCases() {
		t.Run(tc.name, func(t *testing.T) {
			d := sampleDoc(t)
			p := tc.patch(t)
			if !tc.want {
				_, err := carddoc.Apply(d, p)
				if errors.Is(err, carddoc.ErrFactsLocked) {
					t.Errorf("Apply fails with ErrFactsLocked for a patch that does not touch facts: %v", err)
				}
				return
			}
			err := applyErr(t, d, p)
			wantPatchError(t, err, tc.op, p.Ops[tc.op].Op, carddoc.ErrFactsLocked)
			wantNoText(t, err, factMarkers...)
			wantNoText(t, err, emptyFactsHash)
		})
	}

	t.Run("an unknown kind is not repeated", func(t *testing.T) {
		d := sampleDoc(t)
		p := goPatch(d, carddoc.Op{Op: leakMarker, Set: rawSet{"text": raw(`"` + brideBangla + `"`)}})
		err := applyErr(t, d, p)
		wantPatchError(t, err, 0, leakMarker, carddoc.ErrFactsLocked)
		wantNoText(t, err, leakMarker, brideBangla)
	})
}
