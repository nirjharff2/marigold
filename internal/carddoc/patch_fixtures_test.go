package carddoc_test

import (
	"encoding/json/v2"
	"testing"

	"marigold/internal/carddoc"
)

// TestPatchFixtures guards the fixtures of the patch tests (AC-05-1 and the
// criteria built on them): the documents the tests start from are valid, the
// sample is the one the expected results were written for, and
// testdata/sheet11_patch.json is the sheet patch of the specification. A
// failure here is a mistake in a fixture, not in the patch engine.
func TestPatchFixtures(t *testing.T) {
	docs := map[string]*carddoc.Doc{
		"sample":              sampleDoc(t),
		"rich sample":         richSample(t),
		"valid document":      validDoc(),
		"worked example":      workedExample(),
		"warning document":    warnDoc(),
		"shapes":              shapesDoc([]string{"L1", "a", "b", "c"}, []string{"L2", "x"}),
		"shapes, odd ids":     shapesDoc([]string{"art", "frame", "n", "nx1", "N5", "n1a", "n-1", "n 2", "1n", "n1234567890123456789"}),
		"shapes, empty layer": shapesDoc([]string{"L1"}, []string{"L2", "x"}),
		"shapes, large ids":   shapesDoc([]string{"L1", "n999999999999999999", "n1000000000000000000"}),
	}
	withoutSwatches := workedExample()
	withoutSwatches.Swatches = nil
	withoutSwatches.Layers[0].Nodes[0].Fill = ""
	docs["worked example without swatches"] = withoutSwatches

	warned := warnDoc()
	warned.Swatches["deep red"] = cmyk(22, 100, 88, 28)
	warned.Layers[0].Nodes = []carddoc.Node{warnText("t1", 0, 0), warnAsset("a1", "ink", -3.1, 0, 10, 10)}
	warned.Layers[1].Nodes = []carddoc.Node{warnAsset("frame 1", "deep red", 8, 8, 10, 10)}
	warned.Layers[2].Nodes = []carddoc.Node{warnAsset("a2", "gold")}
	docs["warning document with nodes"] = warned

	for name, d := range docs {
		if err := carddoc.Validate(d); err != nil {
			t.Errorf("%s: the fixture is invalid: %v", name, err)
			continue
		}
		checkRoundTrip(t, d)
	}

	sample := docs["sample"]
	if sample.ID != sampleID || sample.Version != sampleVersion || sample.FactsSHA256 != abFactsHash {
		t.Errorf("the sample is %q at version %d", sample.ID, sample.Version)
	}
	if got := sample.Outline(); got != sampleOutline {
		t.Errorf("the outline of the sample changed:\n%s", got)
	}

	// The sheet patch, read without ParsePatch.
	var p carddoc.Patch
	if err := json.Unmarshal(readSheetPatch(t), &p, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("testdata/sheet11_patch.json is not a patch: %v", err)
	}
	if p.Card != sampleID || p.BaseVersion != sampleVersion || p.Reason != sheetReason || len(p.Ops) != 2 {
		t.Fatalf("the sheet patch is %s", snapshot(&p))
	}
	if op := p.Ops[0]; op.Op != carddoc.OpUpdate || op.Node != "n12" || len(op.Set) != 2 ||
		compactJSON(t, op.Set["style.size_pt"]) != `30` || compactJSON(t, op.Set["at_mm"]) != `[63.5,102]` {
		t.Errorf("operation 0 of the sheet patch is %s", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
	}
	if op := p.Ops[1]; op.Op != carddoc.OpMove || op.Node != "n4" || op.ToLayer != "L5" || op.Index != nil {
		t.Errorf("operation 1 of the sheet patch is %s", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
	}

	// Every operation the tests write as JSON is one JSON object of the
	// shape of Op, and has the shape of its kind.
	texts := append([]string{}, everyKindOps...)
	for _, ex := range exampleOps {
		texts = append(texts, ex.text)
	}
	for _, text := range texts {
		var op carddoc.Op
		if err := json.Unmarshal([]byte(text), &op, json.RejectUnknownMembers(true)); err != nil {
			t.Errorf("the operation %s does not decode: %v", text, err)
			continue
		}
		if !opShapeOK(op) {
			t.Errorf("the operation %s does not have the shape of its kind", text)
		}
	}
	for _, tc := range factCases() {
		for _, text := range tc.ops {
			var op carddoc.Op
			if err := json.Unmarshal([]byte(text), &op, json.RejectUnknownMembers(true)); err != nil {
				t.Errorf("%s: the operation %s does not decode: %v", tc.name, text, err)
			} else if !opShapeOK(op) {
				t.Errorf("%s: the operation %s does not have the shape of its kind", tc.name, text)
			}
		}
		if tc.want && (tc.op < 0 || tc.op >= len(tc.ops)+len(tc.built)) {
			t.Errorf("%s: the offending index %d is out of range", tc.name, tc.op)
		}
	}
}
