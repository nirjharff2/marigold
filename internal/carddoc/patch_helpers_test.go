package carddoc_test

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// The sample of sheet 11 and the patch of sheet 11.
const (
	sampleID      = "card_0192f3a1"
	sampleVersion = 14
	sheetReason   = "names crowd the inner border; border moves to the foil plate"
)

// reasonMarker is the Reason of every patch the helpers build. No error text
// and no warning may repeat it.
const reasonMarker = "zzq7reason the border crowds the names"

// The outline of the sample after the sheet patch.
const patchedOutline = `card card_0192f3a1 v15 size=127x178 bleed=3 safe=5 lang=bn script=Beng dir=ltr facts=locked
layer L2 process border
layer L4 process text
  n9 text copy.invocation style=invocation at=63.5,24
  n11 text copy.invite_line style=body at=63.5,128
layer L5 foil foil
  n12 text fact:bride style=names over at=63.5,102
  n13 text fact:groom style=names at=63.5,116
  n4 asset asset:alpona-frame-07 fill=ink box=8,8,111,162`

// The result line of the sample after the sheet patch.
const patchedResultJSON = `{"version":15,"changed":["n12","n4"],"warnings":["n4 on foil: fill ink is a process colour"]}`

// The nine kinds of operation.
var allOpKinds = []carddoc.OpKind{
	carddoc.OpAdd, carddoc.OpUpdate, carddoc.OpMove, carddoc.OpRemove,
	carddoc.OpAddLayer, carddoc.OpRemoveLayer,
	carddoc.OpSetCopy, carddoc.OpSetSwatch, carddoc.OpSetStyle,
}

// The eight sentinels a *PatchError of Apply may wrap (B42).
var opSentinels = []error{
	carddoc.ErrFactsLocked, carddoc.ErrInvalidOp, carddoc.ErrUnknownNode,
	carddoc.ErrUnknownLayer, carddoc.ErrUnknownPath, carddoc.ErrUnknownKey,
	carddoc.ErrDuplicateID, carddoc.ErrInvalidValue,
}

// One operation of every kind, as the specification writes them. Each has
// the shape of B6; on the sample some succeed and some fail.
var exampleOps = []struct {
	kind carddoc.OpKind
	text string
}{
	{carddoc.OpUpdate, `{ "op": "update", "node": "n12", "set": { "style.size_pt": 30, "at_mm": [63.5, 102] } }`},
	{carddoc.OpMove, `{ "op": "move",   "node": "n4",  "to_layer": "L5" }`},
	{carddoc.OpAdd, `{ "op": "add", "layer": "L4", "index": 0, "value": { "type": "text", "copy": "copy.invocation", "style": "body", "at_mm": [63.5, 40] } }`},
	{carddoc.OpRemove, `{ "op": "remove", "node": "n9" }`},
	{carddoc.OpMove, `{ "op": "move", "node": "n13", "index": 0 }`},
	{carddoc.OpAddLayer, `{ "op": "add_layer", "value": { "id": "L6", "plate": "emboss", "name": "emboss", "nodes": [] } }`},
	{carddoc.OpRemoveLayer, `{ "op": "remove_layer", "layer": "L2" }`},
	{carddoc.OpSetCopy, `{ "op": "set_copy",   "key": "rsvp",  "value": { "text": "Kindly reply", "lang": "en", "approved": true } }`},
	{carddoc.OpSetSwatch, `{ "op": "set_swatch", "key": "leaf",  "value": { "cmyk": [60, 0, 80, 10] } }`},
	{carddoc.OpSetStyle, `{ "op": "set_style",  "key": "small", "value": { "font": "noto-serif-bengali-regular", "size_pt": 8, "fill": "ink" } }`},
	{carddoc.OpSetStyle, `{ "op": "set_style",  "key": "small", "value": null }`},
}

// Values of add operations that no test expects to touch facts.
const (
	textValue  = `{"type":"text","copy":"copy.invocation","style":"body","at_mm":[63.5,40]}`
	shapeValue = `{"type":"shape","fill":"ink","path":"M0 0L1 1Z"}`
)

// sampleDoc returns the decoded sample of sheet 11.
func sampleDoc(tb testing.TB) *carddoc.Doc {
	tb.Helper()
	d, err := carddoc.Decode(readSample(tb))
	if err != nil || d == nil {
		tb.Fatalf("test error: the sample does not decode: %v", err)
	}
	return d
}

// readSheetPatch returns the bytes of the patch of sheet 11.
func readSheetPatch(tb testing.TB) []byte {
	tb.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "sheet11_patch.json"))
	if err != nil {
		tb.Fatalf("test error: read the sheet patch: %v", err)
	}
	return data
}

// patchText returns the JSON of a patch with the operations given as JSON
// texts and reasonMarker as its reason.
func patchText(card string, base int, ops ...string) string {
	return fmt.Sprintf(`{"card":%s,"base_version":%d,"ops":[%s],"reason":%s}`,
		strconv.Quote(card), base, strings.Join(ops, ","), strconv.Quote(reasonMarker))
}

// mustParse parses a patch that the test expects to be well-formed.
func mustParse(tb testing.TB, text string) *carddoc.Patch {
	tb.Helper()
	p, err := carddoc.ParsePatch([]byte(text))
	if err != nil {
		tb.Fatalf("ParsePatch fails: %v\n%s", err, text)
	}
	if p == nil {
		tb.Fatalf("ParsePatch returns a nil patch and a nil error\n%s", text)
	}
	return p
}

// samplePatch parses a patch for the sample at its version.
func samplePatch(tb testing.TB, ops ...string) *carddoc.Patch {
	tb.Helper()
	return mustParse(tb, patchText(sampleID, sampleVersion, ops...))
}

// patchFor parses a patch for d at its version.
func patchFor(tb testing.TB, d *carddoc.Doc, ops ...string) *carddoc.Patch {
	tb.Helper()
	return mustParse(tb, patchText(d.ID, d.Version, ops...))
}

// goPatch builds, without ParsePatch, a patch for d at its version.
func goPatch(d *carddoc.Doc, ops ...carddoc.Op) *carddoc.Patch {
	return &carddoc.Patch{Card: d.ID, BaseVersion: d.Version, Ops: ops, Reason: reasonMarker}
}

func intp(v int) *int { return &v }

func raw(s string) jsontext.Value { return jsontext.Value(s) }

// rawSet is the type of Op.Set.
type rawSet = map[string]jsontext.Value

// snapshot writes every member of a patch, so that a test can tell whether a
// call changed it. It works for malformed Set and Value bytes too.
func snapshot(p *carddoc.Patch) string {
	if p == nil {
		return "<nil>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "card=%q base=%d reason=%q ops=%d nil=%t\n", p.Card, p.BaseVersion, p.Reason, len(p.Ops), p.Ops == nil)
	for i, op := range p.Ops {
		index := "absent"
		if op.Index != nil {
			index = strconv.Itoa(*op.Index)
		}
		fmt.Fprintf(&b, "%d op=%q node=%q layer=%q to=%q index=%s key=%q value=%q nil=%t set=%t",
			i, op.Op, op.Node, op.Layer, op.ToLayer, index, op.Key, string(op.Value), op.Value == nil, op.Set == nil)
		for _, k := range slices.Sorted(maps.Keys(op.Set)) {
			fmt.Fprintf(&b, " %q=%q", k, string(op.Set[k]))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// compactJSON returns a raw value without insignificant whitespace.
func compactJSON(tb testing.TB, v jsontext.Value) string {
	tb.Helper()
	c := v.Clone()
	if err := c.Compact(); err != nil {
		tb.Fatalf("the raw value %q is not JSON: %v", string(v), err)
	}
	return string(c)
}

// isNull reports whether a raw value is null in the sense of the
// specification: exactly null between JSON whitespace.
func isNull(v jsontext.Value) bool {
	return string(bytes.Trim(v, " \t\n\r")) == "null"
}

// nodeIDs returns the ids of nodes in order.
func nodeIDs(nodes []carddoc.Node) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.ID)
	}
	return out
}

// layerIDs returns the ids of the layers of d in order.
func layerIDs(d *carddoc.Doc) []string {
	out := make([]string, 0, len(d.Layers))
	for _, l := range d.Layers {
		out = append(out, l.ID)
	}
	return out
}

// layerByID returns the layer of d with the id, failing the test when there
// is none.
func layerByID(t *testing.T, d *carddoc.Doc, id string) *carddoc.Layer {
	t.Helper()
	for i := range d.Layers {
		if d.Layers[i].ID == id {
			return &d.Layers[i]
		}
	}
	t.Fatalf("the document has no layer %q; layers %v", id, layerIDs(d))
	return nil
}

// nodeByID returns the node of d with the id and its layer, failing the test
// when there is none.
func nodeByID(t *testing.T, d *carddoc.Doc, id string) (*carddoc.Layer, *carddoc.Node) {
	t.Helper()
	l, n, ok := d.Node(id)
	if !ok || l == nil || n == nil {
		t.Fatalf("the document has no node %q", id)
	}
	return l, n
}

// wantNodes asserts the ids of the nodes of a layer, in order.
func wantNodes(t *testing.T, d *carddoc.Doc, layer string, want ...string) {
	t.Helper()
	got := nodeIDs(layerByID(t, d, layer).Nodes)
	if !slices.Equal(got, want) {
		t.Errorf("layer %s holds %v, want %v", layer, got, want)
	}
}

// wantChanged asserts Result.Changed exactly.
func wantChanged(t *testing.T, res *carddoc.Result, want ...string) {
	t.Helper()
	if !slices.Equal(res.Changed, want) {
		t.Errorf("Changed = %v, want %v", res.Changed, want)
	}
}

// shapesDoc returns a valid document of shape nodes, version 1, id c1. Each
// argument is a layer id followed by the ids of its nodes.
func shapesDoc(layers ...[]string) *carddoc.Doc {
	d := workedExample()
	d.Layers = []carddoc.Layer{}
	for _, l := range layers {
		layer := carddoc.Layer{ID: l[0], Plate: carddoc.PlateProcess, Name: "art", Nodes: []carddoc.Node{}}
		for _, id := range l[1:] {
			layer.Nodes = append(layer.Nodes, carddoc.Node{ID: id, Type: carddoc.NodeShape, Fill: "ink", Path: "M0 0L10 0L10 10Z"})
		}
		d.Layers = append(d.Layers, layer)
	}
	return d
}

// checkResult asserts what holds for every successful Apply (B33, B34, B35):
// the version, the members a patch cannot change, a Changed list without
// repeats, warnings that are nil or not empty, and a valid result that
// survives a round trip.
func checkResult(t *testing.T, d *carddoc.Doc, p *carddoc.Patch, res *carddoc.Result) {
	t.Helper()
	if res == nil {
		t.Fatalf("Apply returns a nil result and a nil error")
	}
	if res.Doc == nil {
		t.Fatalf("Result.Doc is nil")
	}
	if res.Version != p.BaseVersion+1 {
		t.Errorf("Version = %d, want the base version %d plus one", res.Version, p.BaseVersion)
	}
	if res.Doc.Version != res.Version {
		t.Errorf("Doc.Version = %d, want Version = %d", res.Doc.Version, res.Version)
	}
	if res.Doc.ID != d.ID {
		t.Errorf("Doc.ID = %q, want %q", res.Doc.ID, d.ID)
	}
	if res.Doc.FactsSHA256 != d.FactsSHA256 {
		t.Errorf("Doc.FactsSHA256 = %q, want it unchanged: %q", res.Doc.FactsSHA256, d.FactsSHA256)
	}
	if res.Doc.Size != d.Size {
		t.Errorf("Doc.Size = %+v, want it unchanged: %+v", res.Doc.Size, d.Size)
	}
	if res.Doc.Locale != d.Locale {
		t.Errorf("Doc.Locale = %+v, want it unchanged: %+v", res.Doc.Locale, d.Locale)
	}
	if res.Changed == nil || len(res.Changed) == 0 {
		t.Errorf("Changed = %#v, want a non-nil list with at least one entry", res.Changed)
	}
	seen := map[string]bool{}
	for _, c := range res.Changed {
		if seen[c] {
			t.Errorf("Changed repeats %q: %v", c, res.Changed)
		}
		seen[c] = true
	}
	if res.Warnings != nil && len(res.Warnings) == 0 {
		t.Errorf("Warnings is empty and not nil")
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, reasonMarker) || (p.Reason != "" && strings.Contains(w, p.Reason)) {
			t.Errorf("the warning %q repeats the reason of the patch", w)
		}
	}
	if res.Doc == d {
		t.Fatalf("Result.Doc is the input document itself")
	}
	if err := carddoc.Validate(res.Doc); err != nil {
		t.Fatalf("Validate(Result.Doc) = %v, want nil", err)
	}
	checkRoundTrip(t, res.Doc)
}

// applyOK applies a patch that must succeed. It asserts the invariants of
// checkResult and that neither the document nor the patch was modified (B38).
func applyOK(t *testing.T, d *carddoc.Doc, p *carddoc.Patch) *carddoc.Result {
	t.Helper()
	before := mustEncode(t, d)
	snap := snapshot(p)
	res, err := carddoc.Apply(d, p)
	if err != nil {
		t.Fatalf("Apply fails: %v", err)
	}
	if after := mustEncode(t, d); !bytes.Equal(before, after) {
		t.Errorf("Apply modified its input document\nbefore: %s\nafter:  %s", before, after)
	}
	if got := snapshot(p); got != snap {
		t.Errorf("Apply modified its patch\nbefore: %s\nafter:  %s", snap, got)
	}
	checkResult(t, d, p, res)
	return res
}

// applyErr applies a patch that must fail. It asserts a nil result and that
// neither the document nor the patch was modified, and that the error text
// repeats neither the reason of the patch nor reasonMarker (B38, B41).
func applyErr(t *testing.T, d *carddoc.Doc, p *carddoc.Patch) error {
	t.Helper()
	var before []byte
	if d != nil {
		before = mustEncode(t, d)
	}
	snap := snapshot(p)
	res, err := carddoc.Apply(d, p)
	if err == nil {
		t.Fatalf("Apply succeeds, want an error")
	}
	if res != nil {
		t.Errorf("Apply returns a non-nil result together with the error %v", err)
	}
	if d != nil {
		if after := mustEncode(t, d); !bytes.Equal(before, after) {
			t.Errorf("a failed Apply modified its input document\nbefore: %s\nafter:  %s", before, after)
		}
	}
	if got := snapshot(p); got != snap {
		t.Errorf("a failed Apply modified its patch\nbefore: %s\nafter:  %s", snap, got)
	}
	text := err.Error()
	if text == "" {
		t.Errorf("the error has an empty text")
	}
	if strings.Contains(text, reasonMarker) || (p != nil && p.Reason != "" && strings.Contains(text, p.Reason)) {
		t.Errorf("the error text repeats the reason of the patch: %s", text)
	}
	return err
}

// wantPatchError asserts that err is a *PatchError for the operation op of
// the kind given, that it is the sentinel, and the form of B41.
func wantPatchError(t *testing.T, err error, op int, kind carddoc.OpKind, sentinel error) *carddoc.PatchError {
	t.Helper()
	var pe *carddoc.PatchError
	if !errors.As(err, &pe) || pe == nil {
		t.Fatalf("the error is %T (%v), want a *carddoc.PatchError that is %v", err, err, sentinel)
	}
	if pe.Op != op {
		t.Errorf("PatchError.Op = %d, want %d (%v)", pe.Op, op, err)
	}
	if pe.Kind != kind {
		t.Errorf("PatchError.Kind = %q, want %q", pe.Kind, kind)
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("the error %v is not %v", err, sentinel)
	}
	if pe.Err == nil || !errors.Is(pe.Err, sentinel) {
		t.Errorf("PatchError.Err = %v, want an error that is %v", pe.Err, sentinel)
	}
	if un := pe.Unwrap(); un == nil || !errors.Is(un, sentinel) {
		t.Errorf("PatchError.Unwrap() = %v, want Err, which is %v", un, sentinel)
	}
	var ve *carddoc.ValidationError
	if errors.As(err, &ve) {
		t.Errorf("the error %v is also a *ValidationError", err)
	}
	text := pe.Error()
	if !strings.HasPrefix(text, "carddoc:") {
		t.Errorf("PatchError.Error() = %q, want a text that starts with %q", text, "carddoc:")
	}
	if !strings.Contains(text, strconv.Itoa(pe.Op)) {
		t.Errorf("PatchError.Error() = %q, want it to contain the index %d", text, pe.Op)
	}
	return pe
}

// wantPlainError asserts that err is the sentinel and not a *PatchError.
func wantPlainError(t *testing.T, err error, sentinel error) {
	t.Helper()
	if !errors.Is(err, sentinel) {
		t.Errorf("the error is %v, want an error that is %v", err, sentinel)
	}
	var pe *carddoc.PatchError
	if errors.As(err, &pe) {
		t.Errorf("the error %v is a *PatchError, want a plain %v", err, sentinel)
	}
}

// wantNoText asserts that an error text contains none of the given strings.
func wantNoText(t *testing.T, err error, forbidden ...string) {
	t.Helper()
	if err == nil {
		return
	}
	text := err.Error()
	for _, f := range forbidden {
		if f != "" && strings.Contains(text, f) {
			t.Errorf("the error text %q contains %q", text, f)
		}
	}
}
