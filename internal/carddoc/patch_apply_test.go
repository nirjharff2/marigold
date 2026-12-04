package carddoc_test

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"marigold/internal/carddoc"
)

// TestApply proves AC-05-1: the patch of sheet 11 applied to the sample gives
// version 15, changed [n12, n4], n12 with the size override and the new
// position, n4 as the last node of L5, and the warning about its process
// swatch on the foil plate (B16-B19, B23, B33-B37).
func TestApply(t *testing.T) {
	d := sampleDoc(t)
	p := mustParse(t, string(readSheetPatch(t)))
	res := applyOK(t, d, p)

	if res.Version != 15 || res.Doc.Version != 15 {
		t.Errorf("Version = %d, Doc.Version = %d, want 15 and 15", res.Version, res.Doc.Version)
	}
	wantChanged(t, res, "n12", "n4")
	wantWarnings := []string{"n4 on foil: fill ink is a process colour"}
	if !slices.Equal(res.Warnings, wantWarnings) {
		t.Errorf("Warnings = %q, want %q", res.Warnings, wantWarnings)
	}

	l12, n12 := nodeByID(t, res.Doc, "n12")
	if l12.ID != "L5" {
		t.Errorf("n12 is on layer %s, want L5", l12.ID)
	}
	if n12.StyleOver == nil {
		t.Errorf("n12 has no style override, want size_pt 30")
	} else if *n12.StyleOver != (carddoc.TextStyle{SizePt: 30}) {
		t.Errorf("the override of n12 = %+v, want size_pt 30 and the other five members zero", *n12.StyleOver)
	}
	if n12.AtMM == nil || *n12.AtMM != [2]float64{63.5, 102} {
		t.Errorf("n12.AtMM = %v, want [63.5 102]", n12.AtMM)
	}
	if n12.Style != "names" {
		t.Errorf("n12.Style = %q, want it left alone: names", n12.Style)
	}
	if n12.Bind != carddoc.FactKey("bride").Ref() {
		t.Errorf("n12.Bind = %q, want it left alone", n12.Bind)
	}

	l4, n4 := nodeByID(t, res.Doc, "n4")
	if l4.ID != "L5" || l4.Plate != carddoc.PlateFoil {
		t.Errorf("n4 is on layer %s (%s), want L5 (foil)", l4.ID, l4.Plate)
	}
	if n4.Type != carddoc.NodeAsset || n4.Ref != "asset:alpona-frame-07" || n4.Fill != "ink" ||
		n4.BoxMM == nil || *n4.BoxMM != [4]float64{8, 8, 111, 162} {
		t.Errorf("the move changed n4 itself: %+v", *n4)
	}
	if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L2", "L4", "L5"}) {
		t.Errorf("layers = %v, want L2, L4, L5", got)
	}
	wantNodes(t, res.Doc, "L5", "n12", "n13", "n4")
	wantNodes(t, res.Doc, "L4", "n9", "n11")
	wantNodes(t, res.Doc, "L2")

	if res.Doc.FactsSHA256 != abFactsHash {
		t.Errorf("FactsSHA256 = %q, want it unchanged", res.Doc.FactsSHA256)
	}
	if got := res.Doc.Outline(); got != patchedOutline {
		t.Errorf("the outline of the result is\n%s\nwant\n%s", got, patchedOutline)
	}
	enc, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal of the result fails: %v", err)
	}
	if string(enc) != patchedResultJSON {
		t.Errorf("the result encodes to\n%s\nwant\n%s", enc, patchedResultJSON)
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, sheetReason) || strings.Contains(w, invocationText) {
			t.Errorf("the warning %q repeats the reason or copy text", w)
		}
	}

	// The input is still version 14 with n4 on L2 (B38).
	if d.Version != sampleVersion {
		t.Errorf("the input document has version %d after Apply, want %d", d.Version, sampleVersion)
	}
	wantNodes(t, d, "L2", "n4")
	if got := d.Outline(); got != sampleOutline {
		t.Errorf("the outline of the input changed:\n%s", got)
	}

	// B39: the same document and patch give the same result again.
	again := applyOK(t, d, p)
	if !again.Doc.Equal(res.Doc) || !slices.Equal(again.Changed, res.Changed) || !slices.Equal(again.Warnings, res.Warnings) || again.Version != res.Version {
		t.Errorf("a second Apply of the same patch gives a different result")
	}
}

// TestApplyWithoutWarnings proves AC-05-1 and AC-05-14 for the encoding of a
// result: with no warning, Warnings is nil and the member is absent.
func TestApplyWithoutWarnings(t *testing.T) {
	d := sampleDoc(t)
	res := applyOK(t, d, samplePatch(t, `{"op":"update","node":"n12","set":{"style.size_pt":30,"at_mm":[63.5,102]}}`))
	if res.Warnings != nil {
		t.Errorf("Warnings = %q, want nil", res.Warnings)
	}
	enc, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal of the result fails: %v", err)
	}
	if want := `{"version":15,"changed":["n12"]}`; string(enc) != want {
		t.Errorf("the result encodes to %s, want %s", enc, want)
	}
}

// TestApplyVersionAndCard proves AC-05-2: a stale or future base version is
// ErrVersionConflict, another card is ErrWrongCard, and the card is checked
// first; neither is a *PatchError and the result is nil (B15).
func TestApplyVersionAndCard(t *testing.T) {
	const op = `{"op":"update","node":"n12","set":{"at_mm":[63.5,102]}}`
	for _, tc := range []struct {
		name string
		card string
		base int
		want error
	}{
		{"base version one behind", sampleID, 13, carddoc.ErrVersionConflict},
		{"base version one ahead", sampleID, 15, carddoc.ErrVersionConflict},
		{"base version 1", sampleID, 1, carddoc.ErrVersionConflict},
		{"another card", "card_0192f3a2", 14, carddoc.ErrWrongCard},
		{"card id in another case", "CARD_0192F3A1", 14, carddoc.ErrWrongCard},
		{"card id with a suffix", sampleID + " ", 14, carddoc.ErrWrongCard},
		{"another card and a stale version", "card_other", 13, carddoc.ErrWrongCard},
		{"another card and a future version", "card_other", 15, carddoc.ErrWrongCard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sampleDoc(t)
			p := mustParse(t, patchText(tc.card, tc.base, op))
			err := applyErr(t, d, p)
			wantPlainError(t, err, tc.want)
			for _, other := range []error{carddoc.ErrVersionConflict, carddoc.ErrWrongCard} {
				if other != tc.want && errors.Is(err, other) {
					t.Errorf("the error %v is also %v", err, other)
				}
			}
			wantNoText(t, err, "card_other", "card_0192f3a2")
		})
	}

	t.Run("the matching card and version apply", func(t *testing.T) {
		d := sampleDoc(t)
		res := applyOK(t, d, mustParse(t, patchText(sampleID, sampleVersion, op)))
		// The next patch must be based on the new version: the old base is stale.
		err := applyErr(t, res.Doc, mustParse(t, patchText(sampleID, sampleVersion, op)))
		wantPlainError(t, err, carddoc.ErrVersionConflict)
		next := applyOK(t, res.Doc, mustParse(t, patchText(sampleID, 15, op)))
		if next.Version != 16 {
			t.Errorf("the second patch gives version %d, want 16", next.Version)
		}
	})
}

// TestApplyAtomic proves AC-05-3: when the third of four operations fails,
// the error is a *PatchError with Op == 2 and the kind of that operation,
// wrapping the sentinel, the result is nil and the document is unchanged
// (B16, B38, B41).
func TestApplyAtomic(t *testing.T) {
	const (
		first  = `{"op":"update","node":"n12","set":{"style.size_pt":30,"at_mm":[63.5,102]}}`
		second = `{"op":"move","node":"n4","to_layer":"L5"}`
		fourth = `{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`
	)
	for _, tc := range []struct {
		name   string
		third  string
		kind   carddoc.OpKind
		want   error
		hidden []string
	}{
		{"unknown node", `{"op":"update","node":"n99","set":{"fill":"ink"}}`, carddoc.OpUpdate, carddoc.ErrUnknownNode, []string{"n99"}},
		{"unknown node in remove", `{"op":"remove","node":"n99"}`, carddoc.OpRemove, carddoc.ErrUnknownNode, []string{"n99"}},
		{"unknown layer", `{"op":"remove_layer","layer":"L99"}`, carddoc.OpRemoveLayer, carddoc.ErrUnknownLayer, []string{"L99"}},
		{"unknown layer in move", `{"op":"move","node":"n9","to_layer":"L99"}`, carddoc.OpMove, carddoc.ErrUnknownLayer, []string{"L99"}},
		{"unknown path", `{"op":"update","node":"n13","set":{"style.color":"ink"}}`, carddoc.OpUpdate, carddoc.ErrUnknownPath, []string{"style.color", "n13"}},
		{"invalid value", `{"op":"update","node":"n13","set":{"at_mm":["` + leakMarker + `",2]}}`, carddoc.OpUpdate, carddoc.ErrInvalidValue, []string{leakMarker, "at_mm", "n13"}},
		{"duplicate id", `{"op":"add","layer":"L4","value":{"id":"n13","type":"text","copy":"copy.invocation"}}`, carddoc.OpAdd, carddoc.ErrDuplicateID, []string{"n13", "L4"}},
		{"unknown key", `{"op":"set_style","key":"` + leakMarker + `","value":null}`, carddoc.OpSetStyle, carddoc.ErrUnknownKey, []string{leakMarker}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sampleDoc(t)
			before := mustEncode(t, d)
			p := samplePatch(t, first, second, tc.third, fourth)
			err := applyErr(t, d, p)
			wantPatchError(t, err, 2, tc.kind, tc.want)
			wantNoText(t, err, tc.hidden...)
			wantNoText(t, err, "leaf")
			if after := mustEncode(t, d); !bytes.Equal(before, after) {
				t.Errorf("part of the failed patch is visible in the document")
			}
			if d.Version != sampleVersion {
				t.Errorf("the document has version %d after a failed patch", d.Version)
			}
			wantNodes(t, d, "L2", "n4")
			if _, n12 := nodeByID(t, d, "n12"); n12.StyleOver != nil || *n12.AtMM != [2]float64{63.5, 104} {
				t.Errorf("the first operation of the failed patch is visible on n12")
			}
			if _, ok := d.Swatches["leaf"]; ok {
				t.Errorf("the fourth operation of the failed patch was applied")
			}

			// Without the failing operation the same patch succeeds.
			res := applyOK(t, d, samplePatch(t, first, second, fourth))
			wantChanged(t, res, "n12", "n4", "leaf")
		})
	}
}

// everyKindOps is a patch for the sample that uses each of the nine kinds
// and leaves a valid document.
var everyKindOps = []string{
	`{"op":"add","layer":"L4","index":0,"value":` + textValue + `}`,
	`{"op":"update","node":"n12","set":{"style.size_pt":30,"at_mm":[63.5,102]}}`,
	`{"op":"move","node":"n4","to_layer":"L5"}`,
	`{"op":"remove","node":"n11"}`,
	`{"op":"add_layer","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":[]}}`,
	`{"op":"remove_layer","layer":"L2"}`,
	`{"op":"set_copy","key":"rsvp","value":{"text":"Kindly reply","lang":"en","approved":true}}`,
	`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
	`{"op":"set_style","key":"small","value":{"font":"noto-serif-bengali-regular","size_pt":8,"fill":"ink"}}`,
}

// richSample is the sample with a style override and an opacity on n13, a
// node the patches below do not touch.
func richSample(t *testing.T) *carddoc.Doc {
	t.Helper()
	d := sampleDoc(t)
	_, n13 := nodeByID(t, d, "n13")
	n13.StyleOver = &carddoc.TextStyle{SizePt: 26}
	n13.Opacity = f64(0.9)
	if err := carddoc.Validate(d); err != nil {
		t.Fatalf("test error: the rich sample is invalid: %v", err)
	}
	return d
}

// scribble changes a document in every way a shallow copy would leak: nodes,
// the arrays and structs behind pointers, map entries, layers.
func scribble(t *testing.T, d *carddoc.Doc) {
	t.Helper()
	_, n13 := nodeByID(t, d, "n13")
	n13.AtMM[0] = 1
	n13.StyleOver.SizePt = 99
	*n13.Opacity = 0.1
	n13.Style = "body"
	_, n12 := nodeByID(t, d, "n12")
	n12.AtMM[1] = 2
	n12.Bind = carddoc.FactKey("venue").Ref()
	_, n4 := nodeByID(t, d, "n4")
	n4.BoxMM[2] = 1
	n4.Fill = "paper"
	d.Swatches["ink"].CMYK[0] = 55
	d.Swatches["extra"] = cmyk(1, 2, 3, 4)
	delete(d.Swatches, "paper")
	d.Copy["invocation"] = carddoc.CopyBlock{Text: "changed", Approved: false}
	delete(d.Copy, "invite_line")
	d.Styles["names"] = carddoc.TextStyle{Font: "changed"}
	d.Styles["extra"] = carddoc.TextStyle{SizePt: 1}
	for i := range d.Layers {
		d.Layers[i].Name = "changed"
		if len(d.Layers[i].Nodes) > 0 {
			d.Layers[i].Nodes[0].RotateDeg = 45
		}
	}
	d.Layers = append(d.Layers[:1], carddoc.Layer{ID: "LX", Plate: carddoc.PlateEmboss, Name: "x"})
	d.Version = 99
	d.FactsSHA256 = emptyFactsHash
}

// TestApplyDoesNotModifyInput proves AC-05-4: Apply leaves its document and
// its patch as they were, after a success that uses every kind of operation
// and after a failure in a precondition, in an operation and in validation;
// and the result shares no memory with the input (B38).
func TestApplyDoesNotModifyInput(t *testing.T) {
	d := richSample(t)
	before := mustEncode(t, d)
	same := func(t *testing.T, after string) {
		t.Helper()
		if got := mustEncode(t, d); !bytes.Equal(before, got) {
			t.Fatalf("the input document changed after %s\nbefore: %s\nafter:  %s", after, before, got)
		}
	}

	t.Run("success with every kind", func(t *testing.T) {
		p := samplePatch(t, everyKindOps...)
		snap := snapshot(p)
		res := applyOK(t, d, p)
		same(t, "a successful patch")
		if got := snapshot(p); got != snap {
			t.Errorf("the patch changed")
		}
		wantChanged(t, res, "n14", "n12", "n4", "n11", "L6", "L2", "rsvp", "leaf", "small")
		if got := layerIDs(res.Doc); !slices.Equal(got, []string{"L4", "L5", "L6"}) {
			t.Errorf("layers = %v, want L4, L5, L6", got)
		}
		wantNodes(t, res.Doc, "L4", "n14", "n9")
		wantNodes(t, res.Doc, "L5", "n12", "n13", "n4")
		wantNodes(t, res.Doc, "L6")

		// Changing the result afterwards never shows in the input.
		scribble(t, res.Doc)
		same(t, "the result was modified")
	})

	t.Run("the result does not follow the input", func(t *testing.T) {
		in := richSample(t)
		res := applyOK(t, in, samplePatch(t, `{"op":"update","node":"n9","set":{"rotate_deg":2}}`))
		kept := mustEncode(t, res.Doc)
		scribble(t, in)
		if got := mustEncode(t, res.Doc); !bytes.Equal(kept, got) {
			t.Errorf("changing the input document afterwards shows in the result\nbefore: %s\nafter:  %s", kept, got)
		}
	})

	t.Run("failure in a precondition", func(t *testing.T) {
		for _, p := range []*carddoc.Patch{
			mustParse(t, patchText(sampleID, 13, everyKindOps...)),
			mustParse(t, patchText("card_other", sampleVersion, everyKindOps...)),
			samplePatch(t, everyKindOps[0], `{"op":"update","node":"n12","set":{"text":"`+brideBangla+`"}}`),
			{Card: sampleID, BaseVersion: sampleVersion},
		} {
			applyErr(t, d, p)
			same(t, "a patch that fails a precondition")
		}
	})

	t.Run("failure in an operation", func(t *testing.T) {
		for _, failing := range []string{
			`{"op":"update","node":"n99","set":{"fill":"ink"}}`,
			`{"op":"move","node":"n14","to_layer":"L99"}`,
			`{"op":"update","node":"n14","set":{"at_mm":[1]}}`,
			`{"op":"add","layer":"L6","index":9,"value":` + shapeValue + `}`,
			`{"op":"set_copy","key":"missing","value":null}`,
		} {
			p := samplePatch(t, append(slices.Clone(everyKindOps), failing)...)
			err := applyErr(t, d, p)
			var pe *carddoc.PatchError
			if !errors.As(err, &pe) || pe.Op != len(everyKindOps) {
				t.Errorf("the error is %v, want a *PatchError for operation %d", err, len(everyKindOps))
			}
			same(t, "a patch whose last operation fails")
		}
	})

	t.Run("failure in validation", func(t *testing.T) {
		for _, failing := range []string{
			`{"op":"update","node":"n12","set":{"bind":null}}`,
			`{"op":"set_swatch","key":"ink","value":null}`,
			`{"op":"update","node":"n13","set":{"opacity":2}}`,
		} {
			p := samplePatch(t, append(slices.Clone(everyKindOps), failing)...)
			err := applyErr(t, d, p)
			asValidation(t, err)
			same(t, "a patch whose result is invalid")
		}
	})
}

// TestApplyConcurrentUse proves AC-05-4 under concurrency: many goroutines
// applying the same patch to the same document read both without writing
// (the race detector watches) and all get the same result (B38, B39).
func TestApplyConcurrentUse(t *testing.T) {
	d := sampleDoc(t)
	p := mustParse(t, string(readSheetPatch(t)))
	bad := samplePatch(t, `{"op":"update","node":"n99","set":{"fill":"ink"}}`)
	before := mustEncode(t, d)

	const workers = 16
	results := make([]*carddoc.Result, workers)
	errs := make([]error, workers)
	failures := make([]error, workers)
	touches := make([]bool, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			<-start
			touches[i] = p.TouchesFacts()
			results[i], errs[i] = carddoc.Apply(d, p)
			_, failures[i] = carddoc.Apply(d, bad)
		})
	}
	close(start)
	wg.Wait()

	for i := range workers {
		if errs[i] != nil || results[i] == nil || results[i].Doc == nil {
			t.Fatalf("worker %d: Apply = %v, %v", i, results[i], errs[i])
		}
		if touches[i] {
			t.Errorf("worker %d: TouchesFacts is true for the sheet patch", i)
		}
		if !errors.Is(failures[i], carddoc.ErrUnknownNode) {
			t.Errorf("worker %d: the failing patch gives %v, want ErrUnknownNode", i, failures[i])
		}
		if got := results[i].Doc.Outline(); got != patchedOutline {
			t.Errorf("worker %d: the outline differs:\n%s", i, got)
		}
		if !results[i].Doc.Equal(results[0].Doc) || !slices.Equal(results[i].Changed, results[0].Changed) ||
			!slices.Equal(results[i].Warnings, results[0].Warnings) || results[i].Version != 15 {
			t.Errorf("worker %d: the result differs from that of worker 0", i)
		}
		for j := range i {
			if results[i].Doc == results[j].Doc {
				t.Errorf("workers %d and %d share one result document", i, j)
			}
		}
	}
	if after := mustEncode(t, d); !bytes.Equal(before, after) {
		t.Errorf("concurrent Apply modified the input document")
	}
}

// TestApplyOpErrors proves AC-05-5: unknown nodes, layers and paths,
// duplicate ids, wrong value types and an empty patch each fail with their
// sentinel, as a *PatchError naming the operation, with a nil result and an
// unchanged document (B15, B18, B21, B23-B26, B29).
func TestApplyOpErrors(t *testing.T) {
	type row struct {
		name  string
		op    string      // one operation as JSON, parsed by ParsePatch
		built *carddoc.Op // or one built in Go
		kind  carddoc.OpKind
		want  error
	}
	update := func(node, set string) string { return `{"op":"update","node":"` + node + `","set":{` + set + `}}` }
	add := func(layer, value string) string { return `{"op":"add","layer":"` + layer + `","value":` + value + `}` }
	addLayer := func(value string) string { return `{"op":"add_layer","value":` + value + `}` }

	rows := []row{
		// Unknown nodes (B18, B23, B24). A layer id is not a node id.
		{name: "update of an unknown node", op: update("n99", `"fill":"ink"`), kind: carddoc.OpUpdate, want: carddoc.ErrUnknownNode},
		{name: "update of a layer id", op: update("L2", `"fill":"ink"`), kind: carddoc.OpUpdate, want: carddoc.ErrUnknownNode},
		{name: "update of a node id in another case", op: update("N12", `"fill":"ink"`), kind: carddoc.OpUpdate, want: carddoc.ErrUnknownNode},
		{name: "move of an unknown node", op: `{"op":"move","node":"n99","to_layer":"L5"}`, kind: carddoc.OpMove, want: carddoc.ErrUnknownNode},
		{name: "move of an unknown node by index", op: `{"op":"move","node":"n99","index":0}`, kind: carddoc.OpMove, want: carddoc.ErrUnknownNode},
		{name: "move of a layer id", op: `{"op":"move","node":"L4","to_layer":"L5"}`, kind: carddoc.OpMove, want: carddoc.ErrUnknownNode},
		{name: "remove of an unknown node", op: `{"op":"remove","node":"n99"}`, kind: carddoc.OpRemove, want: carddoc.ErrUnknownNode},
		{name: "remove of a layer id", op: `{"op":"remove","node":"L2"}`, kind: carddoc.OpRemove, want: carddoc.ErrUnknownNode},

		// Unknown layers (B21, B23, B26). A node id is not a layer id.
		{name: "add to an unknown layer", op: add("L99", textValue), kind: carddoc.OpAdd, want: carddoc.ErrUnknownLayer},
		{name: "add to a node id", op: add("n4", textValue), kind: carddoc.OpAdd, want: carddoc.ErrUnknownLayer},
		{name: "move to an unknown layer", op: `{"op":"move","node":"n4","to_layer":"L99"}`, kind: carddoc.OpMove, want: carddoc.ErrUnknownLayer},
		{name: "move to a node id", op: `{"op":"move","node":"n4","to_layer":"n9"}`, kind: carddoc.OpMove, want: carddoc.ErrUnknownLayer},
		{name: "remove of an unknown layer", op: `{"op":"remove_layer","layer":"L99"}`, kind: carddoc.OpRemoveLayer, want: carddoc.ErrUnknownLayer},
		{name: "remove_layer of a node id", op: `{"op":"remove_layer","layer":"n4"}`, kind: carddoc.OpRemoveLayer, want: carddoc.ErrUnknownLayer},

		// Duplicate ids (B21, B25): layers and nodes share one namespace.
		{name: "add with the id of a node", op: add("L4", `{"id":"n9","type":"text","copy":"copy.invocation","style":"body"}`), kind: carddoc.OpAdd, want: carddoc.ErrDuplicateID},
		{name: "add with the id of a node of another layer", op: add("L4", `{"id":"n4","type":"text","copy":"copy.invocation","style":"body"}`), kind: carddoc.OpAdd, want: carddoc.ErrDuplicateID},
		{name: "add with the id of a layer", op: add("L4", `{"id":"L2","type":"text","copy":"copy.invocation","style":"body"}`), kind: carddoc.OpAdd, want: carddoc.ErrDuplicateID},
		{name: "add with the id of its own layer", op: add("L4", `{"id":"L4","type":"text","copy":"copy.invocation","style":"body"}`), kind: carddoc.OpAdd, want: carddoc.ErrDuplicateID},
		{name: "add_layer with the id of a layer", op: addLayer(`{"id":"L4","plate":"emboss","name":"emboss","nodes":[]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrDuplicateID},
		{name: "add_layer with the id of a layer in the layer member", op: `{"op":"add_layer","layer":"L4","value":{"plate":"emboss","name":"emboss","nodes":[]}}`, kind: carddoc.OpAddLayer, want: carddoc.ErrDuplicateID},
		{name: "add_layer with the id of a node", op: addLayer(`{"id":"n4","plate":"emboss","name":"emboss","nodes":[]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrDuplicateID},
		{name: "add_layer with two equal node ids", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":[{"id":"n20","type":"shape","path":"M0 0L1 1Z"},{"id":"n20","type":"shape","path":"M0 0L1 1Z"}]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrDuplicateID},
		{name: "add_layer with a node that has the id of a node", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":[{"id":"n12","type":"shape","path":"M0 0L1 1Z"}]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrDuplicateID},
		{name: "add_layer with a node that has the id of a layer", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":[{"id":"L5","type":"shape","path":"M0 0L1 1Z"}]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrDuplicateID},
		{name: "add_layer with a node that has the id of the new layer", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":[{"id":"L6","type":"shape","path":"M0 0L1 1Z"}]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrDuplicateID},

		// Wrong value types in update (B18): one path of each JSON type.
		{name: "at_mm with one number", op: update("n12", `"at_mm":[1]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "at_mm with three numbers", op: update("n12", `"at_mm":[1,2,3]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "at_mm with a string element", op: update("n12", `"at_mm":[1,"2"]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "at_mm with a null element", op: update("n12", `"at_mm":[1,null]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "at_mm an object", op: update("n12", `"at_mm":{"x":1,"y":2}`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "at_mm a number", op: update("n12", `"at_mm":1`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "box_mm with three numbers", op: update("n4", `"box_mm":[1,2,3]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "box_mm with five numbers", op: update("n4", `"box_mm":[1,2,3,4,5]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "box_mm with a boolean element", op: update("n4", `"box_mm":[1,2,true,4]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "fill a number", op: update("n4", `"fill":3`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "fill an array", op: update("n4", `"fill":["ink"]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "stroke a boolean", op: update("n4", `"stroke":false`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "stroke_mm a string", op: update("n4", `"stroke_mm":"1"`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "path a number", op: update("n4", `"path":0`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "rotate_deg an array", op: update("n4", `"rotate_deg":[90]`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "opacity a boolean", op: update("n4", `"opacity":true`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "opacity a string", op: update("n4", `"opacity":"0.5"`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style a number", op: update("n12", `"style":7`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style an object", op: update("n12", `"style":{"size_pt":30}`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "copy a number", op: update("n9", `"copy":7`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "ref an object", op: update("n4", `"ref":{}`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style.font a number", op: update("n12", `"style.font":1`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style.size_pt a string", op: update("n12", `"style.size_pt":"30"`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style.align a number", op: update("n12", `"style.align":0`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style.leading a boolean", op: update("n12", `"style.leading":true`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style.tracking_em a string", op: update("n12", `"style.tracking_em":"0.1"`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "style.fill a number", op: update("n12", `"style.fill":5`), kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "rotate_deg outside float64", built: &carddoc.Op{Op: carddoc.OpUpdate, Node: "n4", Set: rawSet{"rotate_deg": raw(`1e999`)}}, kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "at_mm with an element outside float64", built: &carddoc.Op{Op: carddoc.OpUpdate, Node: "n12", Set: rawSet{"at_mm": raw(`[1,-1e999]`)}}, kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "set value that is not JSON", built: &carddoc.Op{Op: carddoc.OpUpdate, Node: "n4", Set: rawSet{"fill": raw(`"ink`)}}, kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},
		{name: "set value that is two JSON values", built: &carddoc.Op{Op: carddoc.OpUpdate, Node: "n4", Set: rawSet{"stroke_mm": raw(`1 2`)}}, kind: carddoc.OpUpdate, want: carddoc.ErrInvalidValue},

		// The value of add (B21).
		{name: "add with null", op: add("L4", `null`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with an array", op: add("L4", `[`+textValue+`]`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with a string", op: add("L4", `"n9"`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with a number", op: add("L4", `14`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with an undeclared member", op: add("L4", `{"type":"text","copy":"copy.invocation","colour":"red"}`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with a member in another case", op: add("L4", `{"Type":"text","copy":"copy.invocation"}`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with an undeclared member in style_over", op: add("L4", `{"type":"text","copy":"copy.invocation","style_over":{"colour":"red"}}`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with at_mm of the wrong length", op: add("L4", `{"type":"text","copy":"copy.invocation","at_mm":[1,2,3]}`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with an id that is not a string", op: add("L4", `{"id":14,"type":"text","copy":"copy.invocation"}`), kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with a duplicate member", built: &carddoc.Op{Op: carddoc.OpAdd, Layer: "L4", Value: raw(`{"type":"text","type":"text","copy":"copy.invocation"}`)}, kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},
		{name: "add with a value that is not JSON", built: &carddoc.Op{Op: carddoc.OpAdd, Layer: "L4", Value: raw(`{"type":"shape"`)}, kind: carddoc.OpAdd, want: carddoc.ErrInvalidValue},

		// The value of add_layer (B25).
		{name: "add_layer with null", op: addLayer(`null`), kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},
		{name: "add_layer with an array", op: addLayer(`[]`), kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},
		{name: "add_layer with an undeclared member", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":[],"colour":"red"}`), kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},
		{name: "add_layer with nodes that is not an array", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":{}}`), kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},
		{name: "add_layer with an undeclared member in a node", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":[{"type":"shape","path":"M0 0L1 1Z","colour":"red"}]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},
		{name: "add_layer with a node that is not an object", op: addLayer(`{"id":"L6","plate":"emboss","name":"emboss","nodes":["n20"]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},
		{name: "add_layer without any id", op: addLayer(`{"plate":"emboss","name":"emboss","nodes":[]}`), kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},
		{name: "add_layer with two different ids", op: `{"op":"add_layer","layer":"L7","value":{"id":"L6","plate":"emboss","name":"emboss","nodes":[]}}`, kind: carddoc.OpAddLayer, want: carddoc.ErrInvalidValue},

		// The values of set_copy, set_swatch and set_style (B29).
		{name: "set_copy with an array", op: `{"op":"set_copy","key":"rsvp","value":["Kindly reply"]}`, kind: carddoc.OpSetCopy, want: carddoc.ErrInvalidValue},
		{name: "set_copy with a string", op: `{"op":"set_copy","key":"rsvp","value":"Kindly reply"}`, kind: carddoc.OpSetCopy, want: carddoc.ErrInvalidValue},
		{name: "set_copy with text of the wrong type", op: `{"op":"set_copy","key":"rsvp","value":{"text":7,"approved":true}}`, kind: carddoc.OpSetCopy, want: carddoc.ErrInvalidValue},
		{name: "set_copy with approved of the wrong type", op: `{"op":"set_copy","key":"rsvp","value":{"text":"Kindly reply","approved":"yes"}}`, kind: carddoc.OpSetCopy, want: carddoc.ErrInvalidValue},
		{name: "set_copy with an undeclared member", op: `{"op":"set_copy","key":"rsvp","value":{"text":"Kindly reply","approved":true,"font":"f1"}}`, kind: carddoc.OpSetCopy, want: carddoc.ErrInvalidValue},
		{name: "set_copy with a duplicate member", built: &carddoc.Op{Op: carddoc.OpSetCopy, Key: "rsvp", Value: raw(`{"text":"a","text":"b","approved":true}`)}, kind: carddoc.OpSetCopy, want: carddoc.ErrInvalidValue},
		{name: "set_swatch with cmyk of length 3", op: `{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80]}}`, kind: carddoc.OpSetSwatch, want: carddoc.ErrInvalidValue},
		{name: "set_swatch with cmyk of length 5", op: `{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10,0]}}`, kind: carddoc.OpSetSwatch, want: carddoc.ErrInvalidValue},
		{name: "set_swatch with a number", op: `{"op":"set_swatch","key":"leaf","value":60}`, kind: carddoc.OpSetSwatch, want: carddoc.ErrInvalidValue},
		{name: "set_swatch with an undeclared member", op: `{"op":"set_swatch","key":"leaf","value":{"rgb":[1,2,3]}}`, kind: carddoc.OpSetSwatch, want: carddoc.ErrInvalidValue},
		{name: "set_swatch with spot of the wrong type", op: `{"op":"set_swatch","key":"leaf","value":{"spot":1}}`, kind: carddoc.OpSetSwatch, want: carddoc.ErrInvalidValue},
		{name: "set_style with text", op: `{"op":"set_style","key":"small","value":{"text":"x"}}`, kind: carddoc.OpSetStyle, want: carddoc.ErrInvalidValue},
		{name: "set_style with size_pt of the wrong type", op: `{"op":"set_style","key":"small","value":{"font":"f1","size_pt":"8"}}`, kind: carddoc.OpSetStyle, want: carddoc.ErrInvalidValue},
		{name: "set_style with an array", op: `{"op":"set_style","key":"small","value":[]}`, kind: carddoc.OpSetStyle, want: carddoc.ErrInvalidValue},
		{name: "set_style with true", op: `{"op":"set_style","key":"small","value":true}`, kind: carddoc.OpSetStyle, want: carddoc.ErrInvalidValue},
		{name: "set_style with a value that is not JSON", built: &carddoc.Op{Op: carddoc.OpSetStyle, Key: "small", Value: raw(`{"font":`)}, kind: carddoc.OpSetStyle, want: carddoc.ErrInvalidValue},
	}
	// Unknown paths (B17, B18): the vocabulary is closed and case-sensitive.
	for _, k := range []string{"id", "type", "style_over", "style_over.size_pt", "style.color", "style.size", "Fill", "AT_MM", "at_mm ", "atMM", "name", "plate", "layer", "version", "style.", ".fill", ""} {
		rows = append(rows, row{name: "unknown path " + k, op: update("n4", `"`+k+`":"ink"`), kind: carddoc.OpUpdate, want: carddoc.ErrUnknownPath})
	}

	names := map[string]bool{}
	for _, tc := range rows {
		if names[tc.name] {
			t.Fatalf("test error: two rows are named %q", tc.name)
		}
		names[tc.name] = true
		t.Run(tc.name, func(t *testing.T) {
			d := sampleDoc(t)
			var p *carddoc.Patch
			if tc.built != nil {
				p = goPatch(d, *tc.built)
			} else {
				p = samplePatch(t, tc.op)
			}
			if p.TouchesFacts() {
				t.Fatalf("test error: the patch touches facts")
			}
			err := applyErr(t, d, p)
			wantPatchError(t, err, 0, tc.kind, tc.want)

			// The same failure as the second operation is reported at index 1.
			second := *p
			second.Ops = append([]carddoc.Op{{Op: carddoc.OpSetSwatch, Key: "leaf", Value: raw(`{"cmyk":[60,0,80,10]}`)}}, p.Ops...)
			err = applyErr(t, d, &second)
			wantPatchError(t, err, 1, tc.kind, tc.want)
		})
	}

	t.Run("patch without operations", func(t *testing.T) {
		d := sampleDoc(t)
		for _, p := range []*carddoc.Patch{
			nil,
			{Card: sampleID, BaseVersion: sampleVersion, Reason: reasonMarker},
			{Card: sampleID, BaseVersion: sampleVersion, Ops: []carddoc.Op{}},
		} {
			err := applyErr(t, d, p)
			wantPlainError(t, err, carddoc.ErrEmptyPatch)
		}
	})
}

// TestApplyInvalidResult proves AC-05-7: a patch whose operations all apply
// but leave an invalid document returns the *ValidationError of the result,
// which is not a *PatchError, a nil result and no new version (B31).
func TestApplyInvalidResult(t *testing.T) {
	for _, tc := range []struct {
		name string
		ops  []string
		want []pair
	}{
		{"text node left without binding", []string{`{"op":"update","node":"n12","set":{"bind":null}}`},
			[]pair{{carddoc.CodeTextBinding, "/layers/2/nodes/0"}}},
		{"text node with bind and copy", []string{`{"op":"update","node":"n12","set":{"copy":"copy.invocation"}}`},
			[]pair{{carddoc.CodeTextBinding, "/layers/2/nodes/0"}}},
		{"removed copy block still referenced", []string{`{"op":"set_copy","key":"invocation","value":null}`},
			[]pair{{carddoc.CodeTextCopyRef, "/layers/1/nodes/0/copy"}}},
		{"copy pointed at a block that does not exist", []string{`{"op":"update","node":"n9","set":{"copy":"copy.missing"}}`},
			[]pair{{carddoc.CodeTextCopyRef, "/layers/1/nodes/0/copy"}}},
		{"copy replaced by an unapproved block", []string{`{"op":"set_copy","key":"invocation","value":{"text":"Draft","approved":false}}`},
			[]pair{{carddoc.CodeCopyUnapproved, "/layers/1/nodes/0/copy"}}},
		{"unknown swatch in fill", []string{`{"op":"update","node":"n4","set":{"fill":"nope"}}`},
			[]pair{{carddoc.CodeSwatchUnknown, "/layers/0/nodes/0/fill"}}},
		{"removed swatch still used", []string{`{"op":"set_swatch","key":"ink","value":null}`},
			[]pair{
				{carddoc.CodeSwatchUnknown, "/layers/0/nodes/0/fill"},
				{carddoc.CodeSwatchUnknown, "/styles/body/fill"},
				{carddoc.CodeSwatchUnknown, "/styles/invocation/fill"},
			}},
		{"removed style still used", []string{`{"op":"set_style","key":"names","value":null}`},
			[]pair{
				{carddoc.CodeStyleUnknown, "/layers/2/nodes/0/style"},
				{carddoc.CodeStyleUnknown, "/layers/2/nodes/1/style"},
			}},
		{"added text node without bind and copy", []string{`{"op":"add","layer":"L4","value":{"type":"text","style":"body"}}`},
			[]pair{{carddoc.CodeTextBinding, "/layers/1/nodes/2"}}},
		{"added node of an unknown type", []string{`{"op":"add","layer":"L2","index":0,"value":{"type":"sticker"}}`},
			[]pair{{carddoc.CodeNodeType, "/layers/0/nodes/0/type"}}},
		{"opacity of 2", []string{`{"op":"update","node":"n4","set":{"opacity":2}}`},
			[]pair{{carddoc.CodeGeometryInvalid, "/layers/0/nodes/0/opacity"}}},
		{"bind on an asset node", []string{`{"op":"update","node":"n4","set":{"bind":"fact:bride"}}`},
			[]pair{{carddoc.CodeTextBinding, "/layers/0/nodes/0"}}},
		{"box with a width of zero", []string{`{"op":"update","node":"n4","set":{"box_mm":[8,8,0,162]}}`},
			[]pair{{carddoc.CodeGeometryInvalid, "/layers/0/nodes/0/box_mm"}}},
		{"swatch with cmyk and spot", []string{`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10],"spot":"Leaf"}}`},
			[]pair{{carddoc.CodeSwatchInvalid, "/swatches/leaf"}}},
		{"layer with an unknown plate", []string{`{"op":"add_layer","value":{"id":"L6","plate":"varnish","name":"varnish","nodes":[]}}`},
			[]pair{{carddoc.CodeLayerPlate, "/layers/3/plate"}}},
		{"invalid after a valid operation", []string{`{"op":"move","node":"n4","to_layer":"L5"}`, `{"op":"update","node":"n4","set":{"fill":"nope"}}`},
			[]pair{{carddoc.CodeSwatchUnknown, "/layers/2/nodes/2/fill"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sampleDoc(t)
			p := samplePatch(t, tc.ops...)
			err := applyErr(t, d, p)
			ve := asValidation(t, err)
			var pe *carddoc.PatchError
			if errors.As(err, &pe) {
				t.Errorf("the error %v is a *PatchError, want only a *ValidationError", err)
			}
			for _, s := range opSentinels {
				if errors.Is(err, s) {
					t.Errorf("the validation error is also %v", s)
				}
			}
			got := pairsOf(ve.Issues)
			for _, w := range tc.want {
				if !slices.Contains(got, w) {
					t.Errorf("the issue %v is missing; got %v", w, got)
				}
			}
			checkIssueForm(t, ve)
			if d.Version != sampleVersion {
				t.Errorf("the document has version %d after a rejected patch", d.Version)
			}
		})
	}

	t.Run("an invalid input document is judged on its result", func(t *testing.T) {
		// B40: the input is not rejected up front. A patch that repairs it
		// succeeds; one that does not gets the issue of the result.
		d := sampleDoc(t)
		_, n12 := nodeByID(t, d, "n12")
		n12.Fill = "nope"
		if carddoc.Validate(d) == nil {
			t.Fatalf("test error: the document is valid")
		}
		res := applyOK(t, d, samplePatch(t, `{"op":"update","node":"n12","set":{"fill":null}}`))
		wantChanged(t, res, "n12")
		err := applyErr(t, d, samplePatch(t, `{"op":"update","node":"n12","set":{"rotate_deg":1}}`))
		ve := asValidation(t, err)
		if want := (pair{carddoc.CodeSwatchUnknown, "/layers/2/nodes/0/fill"}); !slices.Contains(pairsOf(ve.Issues), want) {
			t.Errorf("the issue %v is missing; got %v", want, pairsOf(ve.Issues))
		}
	})
}

// TestApplyErrorOrder proves AC-05-15: the preconditions fail in the order
// nil document, empty patch, wrong card, stale version, facts; ErrFactsLocked
// names the first offending operation even when an earlier operation would
// fail; a Go-built operation that breaks B6 is ErrInvalidOp before the rules
// of its kind; deleting a missing entry is ErrUnknownKey; an index out of
// range is ErrInvalidValue; the first failing set key in ascending byte order
// decides; and the rules of each kind fail in the order written (B15, B16,
// B18, B21, B23, B25, B28, B41, B42).
func TestApplyErrorOrder(t *testing.T) {
	const (
		okOp   = `{"op":"update","node":"n12","set":{"at_mm":[63.5,102]}}`
		factOp = `{"op":"update","node":"n12","set":{"text":"` + brideBangla + `"}}`
	)

	t.Run("preconditions", func(t *testing.T) {
		d := sampleDoc(t)
		for _, tc := range []struct {
			name string
			doc  *carddoc.Doc
			p    *carddoc.Patch
			want error
		}{
			{"nil document", nil, samplePatch(t, okOp), carddoc.ErrNilDoc},
			{"nil document and nil patch", nil, nil, carddoc.ErrNilDoc},
			{"nil document and a fact-touching patch", nil, samplePatch(t, factOp), carddoc.ErrNilDoc},
			{"nil patch", d, nil, carddoc.ErrEmptyPatch},
			{"no operation, another card, stale version", d, &carddoc.Patch{Card: "card_other", BaseVersion: 3}, carddoc.ErrEmptyPatch},
			{"another card, stale version", d, mustParse(t, patchText("card_other", 13, okOp)), carddoc.ErrWrongCard},
			{"another card, facts", d, mustParse(t, patchText("card_other", sampleVersion, factOp)), carddoc.ErrWrongCard},
			{"another card, malformed operation", d, &carddoc.Patch{Card: "card_other", BaseVersion: sampleVersion, Ops: []carddoc.Op{{Op: "explode"}}}, carddoc.ErrWrongCard},
			{"stale version, facts", d, mustParse(t, patchText(sampleID, 13, factOp)), carddoc.ErrVersionConflict},
			{"stale version, unknown node", d, mustParse(t, patchText(sampleID, 15, `{"op":"remove","node":"n99"}`)), carddoc.ErrVersionConflict},
			{"stale version, malformed operation", d, &carddoc.Patch{Card: sampleID, BaseVersion: 2, Ops: []carddoc.Op{{Op: carddoc.OpUpdate}}}, carddoc.ErrVersionConflict},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := applyErr(t, tc.doc, tc.p)
				wantPlainError(t, err, tc.want)
				if tc.want != carddoc.ErrFactsLocked && errors.Is(err, carddoc.ErrFactsLocked) {
					t.Errorf("the error %v is also ErrFactsLocked", err)
				}
				wantNoText(t, err, brideBangla, "card_other")
			})
		}
	})

	t.Run("facts before any operation", func(t *testing.T) {
		d := sampleDoc(t)
		for _, tc := range []struct {
			name string
			p    *carddoc.Patch
			op   int
		}{
			{"operation 0 names an unknown node", samplePatch(t, `{"op":"update","node":"n99","set":{"fill":"ink"}}`, factOp), 1},
			{"operation 0 has an invalid value", samplePatch(t, `{"op":"update","node":"n12","set":{"at_mm":[1]}}`, okOp, factOp), 2},
			{"operation 0 is malformed", goPatch(d, carddoc.Op{Op: "explode"}, carddoc.Op{Op: carddoc.OpUpdate, Node: "n12", Set: rawSet{"caption": raw(`"` + groomDeva + `"`)}}), 1},
			{"operations 1 and 3 touch facts", samplePatch(t, okOp, factOp, okOp, factOp), 1},
			{"the offending operation is itself malformed", goPatch(d, carddoc.Op{Op: carddoc.OpRemove, Node: "n9"}, carddoc.Op{Op: carddoc.OpMove, Set: rawSet{"facts_sha256": raw(`null`)}}), 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := applyErr(t, d, tc.p)
				wantPatchError(t, err, tc.op, tc.p.Ops[tc.op].Op, carddoc.ErrFactsLocked)
				wantNoText(t, err, factMarkers...)
			})
		}
	})

	t.Run("malformed operation built in Go", func(t *testing.T) {
		d := sampleDoc(t)
		for _, tc := range []struct {
			name string
			op   carddoc.Op
		}{
			{"unknown kind", carddoc.Op{Op: "explode", Node: "n9"}},
			{"empty kind", carddoc.Op{Node: "n9"}},
			{"update without set", carddoc.Op{Op: carddoc.OpUpdate, Node: "n12"}},
			{"update with an empty set", carddoc.Op{Op: carddoc.OpUpdate, Node: "n12", Set: rawSet{}}},
			{"update of an unknown node without set", carddoc.Op{Op: carddoc.OpUpdate, Node: "n99"}},
			{"update with a value", carddoc.Op{Op: carddoc.OpUpdate, Node: "n12", Set: rawSet{"fill": raw(`"ink"`)}, Value: raw(`1`)}},
			{"move without destination", carddoc.Op{Op: carddoc.OpMove, Node: "n4"}},
			{"move of an unknown node without destination", carddoc.Op{Op: carddoc.OpMove, Node: "n99"}},
			{"move with layer", carddoc.Op{Op: carddoc.OpMove, Node: "n4", Layer: "L5", ToLayer: "L5"}},
			{"remove with layer", carddoc.Op{Op: carddoc.OpRemove, Node: "n9", Layer: "L4"}},
			{"remove without node", carddoc.Op{Op: carddoc.OpRemove}},
			{"remove with index", carddoc.Op{Op: carddoc.OpRemove, Node: "n9", Index: intp(0)}},
			{"add without value", carddoc.Op{Op: carddoc.OpAdd, Layer: "L4"}},
			{"add without layer", carddoc.Op{Op: carddoc.OpAdd, Value: raw(shapeValue)}},
			{"add to an unknown layer with a node member", carddoc.Op{Op: carddoc.OpAdd, Layer: "L99", Node: "n9", Value: raw(shapeValue)}},
			{"add_layer without value", carddoc.Op{Op: carddoc.OpAddLayer, Layer: "L6"}},
			{"add_layer with index", carddoc.Op{Op: carddoc.OpAddLayer, Value: raw(`{"id":"L6","plate":"emboss","name":"emboss"}`), Index: intp(0)}},
			{"remove_layer without layer", carddoc.Op{Op: carddoc.OpRemoveLayer}},
			{"remove_layer with node", carddoc.Op{Op: carddoc.OpRemoveLayer, Layer: "L2", Node: "n4"}},
			{"set_copy without value", carddoc.Op{Op: carddoc.OpSetCopy, Key: "rsvp"}},
			{"set_swatch without key", carddoc.Op{Op: carddoc.OpSetSwatch, Value: raw(`{"cmyk":[0,0,0,0]}`)}},
			{"set_style of a missing key with a node member", carddoc.Op{Op: carddoc.OpSetStyle, Key: "missing", Value: raw(`null`), Node: "n9"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := applyErr(t, d, goPatch(d, tc.op))
				wantPatchError(t, err, 0, tc.op.Op, carddoc.ErrInvalidOp)

				ok := carddoc.Op{Op: carddoc.OpRemove, Node: "n9"}
				err = applyErr(t, d, goPatch(d, ok, ok2(), tc.op))
				wantPatchError(t, err, 2, tc.op.Op, carddoc.ErrInvalidOp)
			})
		}

		t.Run("an unknown kind is not repeated in the text", func(t *testing.T) {
			err := applyErr(t, d, goPatch(d, carddoc.Op{Op: leakMarker, Node: "n9"}))
			wantPatchError(t, err, 0, leakMarker, carddoc.ErrInvalidOp)
			wantNoText(t, err, leakMarker)
		})
	})

	t.Run("later operations are not looked at", func(t *testing.T) {
		d := sampleDoc(t)
		err := applyErr(t, d, goPatch(d,
			carddoc.Op{Op: carddoc.OpUpdate, Node: "n99", Set: rawSet{"fill": raw(`"ink"`)}},
			carddoc.Op{Op: "explode"},
		))
		wantPatchError(t, err, 0, carddoc.OpUpdate, carddoc.ErrUnknownNode)

		err = applyErr(t, d, samplePatch(t,
			`{"op":"remove","node":"n9"}`,
			`{"op":"remove","node":"n9"}`,
			`{"op":"remove_layer","layer":"L99"}`,
		))
		wantPatchError(t, err, 1, carddoc.OpRemove, carddoc.ErrUnknownNode)
	})

	t.Run("a failing operation wins over an invalid result", func(t *testing.T) {
		d := sampleDoc(t)
		err := applyErr(t, d, samplePatch(t,
			`{"op":"update","node":"n12","set":{"bind":null}}`,
			`{"op":"remove","node":"n99"}`,
		))
		wantPatchError(t, err, 1, carddoc.OpRemove, carddoc.ErrUnknownNode)
	})

	t.Run("unknown key", func(t *testing.T) {
		d := sampleDoc(t)
		for _, tc := range []struct {
			kind carddoc.OpKind
			key  string
		}{
			{carddoc.OpSetCopy, "rsvp"},
			{carddoc.OpSetCopy, "copy.invocation"}, // the key is the bare id, used as given
			{carddoc.OpSetCopy, "ink"},             // a swatch, not a copy block
			{carddoc.OpSetSwatch, "leaf"},
			{carddoc.OpSetSwatch, "names"}, // a style, not a swatch
			{carddoc.OpSetStyle, "small"},
			{carddoc.OpSetStyle, "foil"}, // a swatch, not a style
			{carddoc.OpSetStyle, "Names"},
		} {
			p := samplePatch(t, `{"op":"`+string(tc.kind)+`","key":"`+tc.key+`","value":null}`)
			err := applyErr(t, d, p)
			wantPatchError(t, err, 0, tc.kind, carddoc.ErrUnknownKey)
		}
		// A null between JSON whitespace is null too.
		err := applyErr(t, d, goPatch(d, carddoc.Op{Op: carddoc.OpSetStyle, Key: "small", Value: raw(" \n\tnull\r ")}))
		wantPatchError(t, err, 0, carddoc.OpSetStyle, carddoc.ErrUnknownKey)
	})

	t.Run("index out of range", func(t *testing.T) {
		d := sampleDoc(t)
		for name, op := range map[string]string{
			"add beyond the end":            `{"op":"add","layer":"L4","index":3,"value":` + textValue + `}`,
			"add at -1":                     `{"op":"add","layer":"L4","index":-1,"value":` + textValue + `}`,
			"add to a layer of one at 2":    `{"op":"add","layer":"L2","index":2,"value":` + textValue + `}`,
			"move across beyond the end":    `{"op":"move","node":"n4","to_layer":"L4","index":3}`,
			"move across at -1":             `{"op":"move","node":"n4","to_layer":"L4","index":-1}`,
			"move within beyond the end":    `{"op":"move","node":"n9","index":2}`,
			"move within at -1":             `{"op":"move","node":"n9","index":-1}`,
			"move within a layer of one, 1": `{"op":"move","node":"n4","index":1}`,
			"move to its own layer by name": `{"op":"move","node":"n12","to_layer":"L5","index":2}`,
			"move far beyond the end":       `{"op":"move","node":"n9","index":2147483647}`,
			"add far beyond the end":        `{"op":"add","layer":"L4","index":2147483647,"value":` + textValue + `}`,
			"add at the smallest index":     `{"op":"add","layer":"L4","index":-2147483648,"value":` + textValue + `}`,
			"move across at the lowest int": `{"op":"move","node":"n4","to_layer":"L5","index":-2147483648}`,
			"add two beyond the end":        `{"op":"add","layer":"L5","index":4,"value":` + textValue + `}`,
		} {
			p := samplePatch(t, op)
			err := applyErr(t, d, p)
			wantPatchError(t, err, 0, p.Ops[0].Op, carddoc.ErrInvalidValue)
			if t.Failed() {
				t.Logf("case: %s", name)
			}
		}
	})

	t.Run("first failing set key in ascending order", func(t *testing.T) {
		d := sampleDoc(t)
		for _, tc := range []struct {
			name string
			set  string
			want error
		}{
			{"invalid at_mm before unknown zzz", `"zzz":1,"at_mm":[1]`, carddoc.ErrInvalidValue},
			{"unknown aaa before invalid at_mm", `"at_mm":[1],"aaa":1`, carddoc.ErrUnknownPath},
			{"unknown aaa before invalid style.size_pt", `"style.size_pt":"x","at_mm":[1,2],"aaa":1`, carddoc.ErrUnknownPath},
			{"invalid fill before unknown zzz", `"zzz":1,"fill":3`, carddoc.ErrInvalidValue},
			{"unknown Fill before invalid at_mm", `"at_mm":[1],"Fill":"ink"`, carddoc.ErrUnknownPath},
			{"invalid box_mm before unknown boy", `"boy":1,"box_mm":[1]`, carddoc.ErrInvalidValue},
			{"invalid style before unknown style.color", `"style.color":"x","style":7`, carddoc.ErrInvalidValue},
			{"unknown style-x before invalid style.align", `"style.align":7,"style-x":1`, carddoc.ErrUnknownPath},
			{"unknown style.color before invalid style.fill", `"style.fill":7,"style.color":"x","at_mm":[1,2]`, carddoc.ErrUnknownPath},
			{"invalid opacity before unknown path2", `"path2":"x","opacity":"x","fill":"ink"`, carddoc.ErrInvalidValue},
		} {
			t.Run(tc.name, func(t *testing.T) {
				// Repeated so that the iteration order of the map cannot hide a wrong order.
				for range 40 {
					p := samplePatch(t, `{"op":"update","node":"n4","set":{`+tc.set+`}}`)
					err := applyErr(t, d, p)
					wantPatchError(t, err, 0, carddoc.OpUpdate, tc.want)
					for _, other := range []error{carddoc.ErrInvalidValue, carddoc.ErrUnknownPath} {
						if other != tc.want && errors.Is(err, other) {
							t.Fatalf("the error %v is also %v", err, other)
						}
					}
					if t.Failed() {
						return
					}
				}
			})
		}
	})

	t.Run("rules of a kind in the order written", func(t *testing.T) {
		d := sampleDoc(t)
		for _, tc := range []struct {
			name string
			op   string
			want error
		}{
			{"update: unknown node before unknown path", `{"op":"update","node":"n99","set":{"colour":"red"}}`, carddoc.ErrUnknownNode},
			{"update: unknown node before invalid value", `{"op":"update","node":"n99","set":{"at_mm":[1]}}`, carddoc.ErrUnknownNode},
			{"add: unknown layer before invalid value", `{"op":"add","layer":"L99","value":null}`, carddoc.ErrUnknownLayer},
			{"add: unknown layer before duplicate id", `{"op":"add","layer":"L99","value":{"id":"n9","type":"shape","path":"M0 0L1 1Z"}}`, carddoc.ErrUnknownLayer},
			{"add: invalid value before index out of range", `{"op":"add","layer":"L4","index":9,"value":{"type":"shape","colour":"red"}}`, carddoc.ErrInvalidValue},
			{"add: duplicate id before index out of range", `{"op":"add","layer":"L4","index":9,"value":{"id":"n9","type":"shape","path":"M0 0L1 1Z"}}`, carddoc.ErrDuplicateID},
			{"move: unknown node before unknown layer", `{"op":"move","node":"n99","to_layer":"L99"}`, carddoc.ErrUnknownNode},
			{"move: unknown layer before index out of range", `{"op":"move","node":"n4","to_layer":"L99","index":9}`, carddoc.ErrUnknownLayer},
			{"add_layer: invalid value before duplicate id", `{"op":"add_layer","value":{"id":"L4","plate":"emboss","name":"emboss","nodes":[],"colour":"red"}}`, carddoc.ErrInvalidValue},
			{"add_layer: different ids before duplicate id", `{"op":"add_layer","layer":"L2","value":{"id":"L4","plate":"emboss","name":"emboss","nodes":[]}}`, carddoc.ErrInvalidValue},
			{"add_layer: duplicate layer id before duplicate node id", `{"op":"add_layer","value":{"id":"L4","plate":"emboss","name":"emboss","nodes":[{"id":"n9","type":"shape","path":"M0 0L1 1Z"}]}}`, carddoc.ErrDuplicateID},
			{"set_style: unknown key for null whatever the key", `{"op":"set_style","key":"missing","value":null}`, carddoc.ErrUnknownKey},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := samplePatch(t, tc.op)
				err := applyErr(t, d, p)
				wantPatchError(t, err, 0, p.Ops[0].Op, tc.want)
				for _, other := range opSentinels {
					if other != tc.want && errors.Is(err, other) {
						t.Errorf("the error %v is also %v", err, other)
					}
				}
			})
		}
	})

	t.Run("PatchError text", func(t *testing.T) {
		// B41, on values built here: the prefix, the decimal index, no kind
		// that is not one of the nine, and Unwrap.
		for _, kind := range append(slices.Clone(allOpKinds), leakMarker, "") {
			for _, sentinel := range opSentinels {
				e := &carddoc.PatchError{Op: 4096, Kind: kind, Err: sentinel}
				text := e.Error()
				if !strings.HasPrefix(text, "carddoc:") || !strings.Contains(text, "4096") {
					t.Errorf("Error() = %q, want the prefix carddoc: and the index 4096", text)
				}
				if strings.Contains(text, leakMarker) {
					t.Errorf("Error() = %q repeats a kind that is not one of the nine", text)
				}
				if !errors.Is(e, sentinel) || !errors.Is(e.Unwrap(), sentinel) {
					t.Errorf("a PatchError wrapping %v is not that sentinel", sentinel)
				}
			}
		}
	})
}

// ok2 is a second well-formed operation for the sample.
func ok2() carddoc.Op {
	return carddoc.Op{Op: carddoc.OpSetSwatch, Key: "leaf", Value: raw(`{"cmyk":[60,0,80,10]}`)}
}
