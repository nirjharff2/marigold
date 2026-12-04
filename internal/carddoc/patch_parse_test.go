package carddoc_test

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"strconv"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// opShapeOK reports whether an operation has the shape of B6, written here
// from the table of the specification.
func opShapeOK(op carddoc.Op) bool {
	node, layer, to, key := op.Node != "", op.Layer != "", op.ToLayer != "", op.Key != ""
	index, set, value := op.Index != nil, len(op.Set) != 0, len(op.Value) != 0
	switch op.Op {
	case carddoc.OpAdd:
		return layer && value && !node && !to && !key && !set
	case carddoc.OpUpdate:
		return node && set && !layer && !to && !index && !key && !value
	case carddoc.OpMove:
		return node && (to || index) && !layer && !key && !set && !value
	case carddoc.OpRemove:
		return node && !layer && !to && !index && !key && !set && !value
	case carddoc.OpAddLayer:
		return value && !node && !to && !index && !key && !set
	case carddoc.OpRemoveLayer:
		return layer && !node && !to && !index && !key && !set && !value
	case carddoc.OpSetCopy, carddoc.OpSetSwatch, carddoc.OpSetStyle:
		return key && value && !node && !layer && !to && !index && !set
	}
	return false
}

// checkParsed asserts B8 of a patch ParsePatch returned without error.
func checkParsed(tb testing.TB, p *carddoc.Patch) {
	tb.Helper()
	if p == nil {
		tb.Fatalf("ParsePatch returns a nil patch and a nil error")
	}
	if p.Card == "" {
		tb.Errorf("a parsed patch has an empty card")
	}
	if p.BaseVersion < 1 {
		tb.Errorf("a parsed patch has the base version %d, want at least 1", p.BaseVersion)
	}
	if len(p.Ops) < 1 {
		tb.Errorf("a parsed patch has no operation")
	}
	for i, op := range p.Ops {
		if !opShapeOK(op) {
			tb.Errorf("operation %d of a parsed patch does not have the shape of its kind: %s", i, snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		for k, v := range op.Set {
			if len(v) == 0 {
				tb.Errorf("operation %d: the set entry %q holds no JSON text", i, k)
			}
		}
	}
}

// TestParsePatch proves AC-05-12, the accepted side: ParsePatch accepts the
// sheet patch and one patch of every kind, keeps set and value raw (a
// forbidden key, an unknown path and a null value survive parsing), treats
// null members as absent and accepts exactly MaxPatchBytes bytes (B1, B6, B7,
// B8).
func TestParsePatch(t *testing.T) {
	t.Run("sheet patch", func(t *testing.T) {
		data := readSheetPatch(t)
		kept := bytes.Clone(data)
		p, err := carddoc.ParsePatch(data)
		if err != nil {
			t.Fatalf("ParsePatch of the sheet patch fails: %v", err)
		}
		checkParsed(t, p)
		if !bytes.Equal(data, kept) {
			t.Errorf("ParsePatch changed its input")
		}
		if p.Card != sampleID || p.BaseVersion != sampleVersion {
			t.Errorf("card = %q, base version = %d, want %q and %d", p.Card, p.BaseVersion, sampleID, sampleVersion)
		}
		if p.Reason != sheetReason {
			t.Errorf("Reason = %q, want it kept as given: %q", p.Reason, sheetReason)
		}
		if len(p.Ops) != 2 {
			t.Fatalf("the sheet patch has %d operations, want 2", len(p.Ops))
		}
		up := p.Ops[0]
		if up.Op != carddoc.OpUpdate || up.Node != "n12" {
			t.Errorf("operation 0 = %q on %q, want update on n12", up.Op, up.Node)
		}
		if len(up.Set) != 2 {
			t.Fatalf("operation 0 has %d set entries, want 2", len(up.Set))
		}
		if got := compactJSON(t, up.Set["style.size_pt"]); got != `30` {
			t.Errorf("set[style.size_pt] = %s, want 30", got)
		}
		if got := compactJSON(t, up.Set["at_mm"]); got != `[63.5,102]` {
			t.Errorf("set[at_mm] = %s, want [63.5,102]", got)
		}
		mv := p.Ops[1]
		if mv.Op != carddoc.OpMove || mv.Node != "n4" || mv.ToLayer != "L5" || mv.Index != nil {
			t.Errorf("operation 1 = %s, want move of n4 to L5 without index", snapshot(&carddoc.Patch{Ops: []carddoc.Op{mv}}))
		}
		if p.TouchesFacts() {
			t.Errorf("the sheet patch touches facts")
		}
	})

	t.Run("one patch of every kind", func(t *testing.T) {
		seen := map[carddoc.OpKind]bool{}
		for i, ex := range exampleOps {
			p, err := carddoc.ParsePatch([]byte(patchText(sampleID, sampleVersion, ex.text)))
			if err != nil {
				t.Errorf("example %d (%s) does not parse: %v", i, ex.kind, err)
				continue
			}
			checkParsed(t, p)
			if len(p.Ops) != 1 || p.Ops[0].Op != ex.kind {
				t.Errorf("example %d parses to %s, want one %s", i, snapshot(p), ex.kind)
			}
			if p.Reason != reasonMarker {
				t.Errorf("example %d: Reason = %q, want %q", i, p.Reason, reasonMarker)
			}
			seen[ex.kind] = true
		}
		for _, k := range allOpKinds {
			if !seen[k] {
				t.Errorf("test error: no example of the kind %s", k)
			}
		}
		all := make([]string, 0, len(exampleOps))
		for _, ex := range exampleOps {
			all = append(all, ex.text)
		}
		p := samplePatch(t, all...)
		checkParsed(t, p)
		if len(p.Ops) != len(exampleOps) {
			t.Fatalf("the patch of all examples has %d operations, want %d", len(p.Ops), len(exampleOps))
		}
		for i, ex := range exampleOps {
			if p.Ops[i].Op != ex.kind {
				t.Errorf("operation %d is %s, want %s: the order of ops is kept", i, p.Ops[i].Op, ex.kind)
			}
		}
	})

	t.Run("members of each kind", func(t *testing.T) {
		p := samplePatch(t,
			`{"op":"add","layer":"L4","index":0,"value":{"type":"text","copy":"copy.invocation"}}`,
			`{"op":"add","layer":"L4","value":{"type":"text","copy":"copy.invocation"}}`,
			`{"op":"move","node":"n13","index":-5}`,
			`{"op":"move","node":"n13","to_layer":"L4","index":1}`,
			`{"op":"add_layer","layer":"L6","value":{"plate":"emboss","name":"emboss"}}`,
			`{"op":"remove_layer","layer":"L2"}`,
			`{"op":"set_swatch","key":"leaf","value":{"cmyk":[60,0,80,10]}}`,
			`{"op":"remove","node":"n9"}`,
		)
		checkParsed(t, p)
		if len(p.Ops) != 8 {
			t.Fatalf("got %d operations, want 8", len(p.Ops))
		}
		if op := p.Ops[0]; op.Layer != "L4" || op.Index == nil || *op.Index != 0 {
			t.Errorf("add with index 0: %s", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		if got := compactJSON(t, p.Ops[0].Value); got != `{"type":"text","copy":"copy.invocation"}` {
			t.Errorf("the value of add = %s, want the JSON text as given", got)
		}
		if op := p.Ops[1]; op.Index != nil {
			t.Errorf("add without index has Index = %d, want nil", *op.Index)
		}
		if op := p.Ops[2]; op.Node != "n13" || op.ToLayer != "" || op.Index == nil || *op.Index != -5 {
			t.Errorf("move with index -5: %s (any integer is accepted for index)", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		if op := p.Ops[3]; op.ToLayer != "L4" || op.Index == nil || *op.Index != 1 {
			t.Errorf("move with to_layer and index: %s", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		if op := p.Ops[4]; op.Layer != "L6" || len(op.Value) == 0 {
			t.Errorf("add_layer with the optional layer member: %s", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		if op := p.Ops[5]; op.Layer != "L2" {
			t.Errorf("remove_layer: Layer = %q, want L2", op.Layer)
		}
		if op := p.Ops[6]; op.Key != "leaf" || compactJSON(t, op.Value) != `{"cmyk":[60,0,80,10]}` {
			t.Errorf("set_swatch: %s", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		if op := p.Ops[7]; op.Node != "n9" {
			t.Errorf("remove: Node = %q, want n9", op.Node)
		}
	})

	t.Run("set and value stay raw", func(t *testing.T) {
		// B7: a forbidden key, an unknown path, a value that is not a node
		// and a null value all parse; ParsePatch never reports ErrFactsLocked.
		text := patchText(sampleID, sampleVersion,
			`{"op":"update","node":"n12","set":{"text":"`+brideBangla+`","facts_sha256":null,"style.color":{"deep":[1,2]},"bind":"`+groomDeva+`"}}`,
			`{"op":"add","layer":"L4","value":[1,"two",{"text":"`+hostNastaliq+`"}]}`,
			`{"op":"add","layer":"L4","value":null}`,
			`{"op":"set_style","key":"small","value":null}`,
			`{"op":"set_copy","key":"rsvp","value":"`+brideLatin+`"}`,
		)
		p, err := carddoc.ParsePatch([]byte(text))
		if err != nil {
			t.Fatalf("ParsePatch fails: %v", err)
		}
		checkParsed(t, p)
		set := p.Ops[0].Set
		if len(set) != 4 {
			t.Fatalf("operation 0 has %d set entries, want 4", len(set))
		}
		var s string
		if err := json.Unmarshal(set["text"], &s); err != nil || s != brideBangla {
			t.Errorf("set[text] = %q (%v), want the string as given", string(set["text"]), err)
		}
		if err := json.Unmarshal(set["bind"], &s); err != nil || s != groomDeva {
			t.Errorf("set[bind] = %q (%v), want the string as given", string(set["bind"]), err)
		}
		if v := set["facts_sha256"]; len(v) == 0 || !isNull(v) {
			t.Errorf("set[facts_sha256] = %q, want the literal null", string(v))
		}
		if got := compactJSON(t, set["style.color"]); got != `{"deep":[1,2]}` {
			t.Errorf("set[style.color] = %s, want the JSON text as given", got)
		}
		if got := compactJSON(t, p.Ops[1].Value); got != `[1,"two",{"text":"`+hostNastaliq+`"}]` {
			t.Errorf("the value of operation 1 = %s, want the JSON text as given", got)
		}
		for _, i := range []int{2, 3} {
			if v := p.Ops[i].Value; len(v) == 0 || !isNull(v) {
				t.Errorf("operation %d: Value = %q, want the literal null and not an empty value", i, string(v))
			}
		}
		if err := json.Unmarshal(p.Ops[4].Value, &s); err != nil || s != brideLatin {
			t.Errorf("the value of operation 4 = %q (%v), want the string as given", string(p.Ops[4].Value), err)
		}
		if !p.TouchesFacts() {
			t.Errorf("TouchesFacts of the parsed patch is false: the forbidden key did not survive parsing")
		}
	})

	t.Run("null members are absent", func(t *testing.T) {
		p := samplePatch(t,
			`{"op":"remove","node":"n9","layer":null,"to_layer":null,"index":null,"key":null,"set":null}`,
			`{"op":"remove","node":"n11","set":{}}`,
			`{"op":"move","node":"n4","to_layer":"L5","index":null}`,
		)
		checkParsed(t, p)
		if op := p.Ops[0]; op.Layer != "" || op.ToLayer != "" || op.Index != nil || op.Key != "" || len(op.Set) != 0 || len(op.Value) != 0 {
			t.Errorf("a null member is present: %s", snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		if op := p.Ops[1]; len(op.Set) != 0 {
			t.Errorf(`"set": {} is present: %s`, snapshot(&carddoc.Patch{Ops: []carddoc.Op{op}}))
		}
		if op := p.Ops[2]; op.Index != nil {
			t.Errorf(`"index": null is present`)
		}
	})

	t.Run("without reason", func(t *testing.T) {
		p := mustParse(t, `{"card":"card_0192f3a1","base_version":1,"ops":[{"op":"remove","node":"n9"}]}`)
		checkParsed(t, p)
		if p.Reason != "" || p.BaseVersion != 1 {
			t.Errorf("Reason = %q, base version = %d, want an empty reason and 1", p.Reason, p.BaseVersion)
		}
	})

	t.Run("whitespace around the object", func(t *testing.T) {
		p := mustParse(t, " \n\t"+patchText(sampleID, sampleVersion, `{"op":"remove","node":"n9"}`)+"\r\n \t")
		checkParsed(t, p)
	})

	t.Run("exactly MaxPatchBytes", func(t *testing.T) {
		if carddoc.MaxPatchBytes != 1<<18 {
			t.Fatalf("MaxPatchBytes = %d, want %d", carddoc.MaxPatchBytes, 1<<18)
		}
		text := patchText(sampleID, sampleVersion, `{"op":"remove","node":"n9"}`)
		data := []byte(text + strings.Repeat(" ", carddoc.MaxPatchBytes-len(text)))
		if len(data) != carddoc.MaxPatchBytes {
			t.Fatalf("test error: the input has %d bytes", len(data))
		}
		p, err := carddoc.ParsePatch(data)
		if err != nil {
			t.Fatalf("an input of exactly MaxPatchBytes bytes fails: %v", err)
		}
		checkParsed(t, p)
	})
}

// TestParsePatchRejects proves AC-05-12, the rejected side: ErrPatchTooLarge
// above the limit, ErrPatchDecode for an input that is not one patch object,
// ErrEmptyPatch without operations and a *PatchError wrapping ErrInvalidOp for
// the first operation that breaks B6, each with a nil patch and an error text
// that repeats no string of the input (B1-B6, B8, B9).
func TestParsePatchRejects(t *testing.T) {
	const okOp = `{"op":"remove","node":"n9"}`
	env := func(members string) string { return `{` + members + `}` }
	one := func(op string) string { return patchText(sampleID, sampleVersion, op) }
	valid := one(okOp)

	type row struct {
		name  string
		input string
		want  error
		op    int            // for ErrInvalidOp: the index of the operation
		kind  carddoc.OpKind // for ErrInvalidOp: its kind as given
	}
	rows := []row{
		// B1
		{name: "one byte too large", input: valid + strings.Repeat(" ", carddoc.MaxPatchBytes+1-len(valid)), want: carddoc.ErrPatchTooLarge},
		{name: "too large and not JSON", input: strings.Repeat("x", carddoc.MaxPatchBytes+1), want: carddoc.ErrPatchTooLarge},

		// B2: not one JSON object
		{name: "empty input", input: ``, want: carddoc.ErrPatchDecode},
		{name: "whitespace only", input: " \n", want: carddoc.ErrPatchDecode},
		{name: "top-level null", input: `null`, want: carddoc.ErrPatchDecode},
		{name: "top-level array", input: `[]`, want: carddoc.ErrPatchDecode},
		{name: "top-level string", input: `"` + leakMarker + `"`, want: carddoc.ErrPatchDecode},
		{name: "top-level number", input: `42`, want: carddoc.ErrPatchDecode},
		{name: "top-level true", input: `true`, want: carddoc.ErrPatchDecode},
		{name: "truncated", input: valid[:len(valid)-1], want: carddoc.ErrPatchDecode},
		{name: "malformed", input: `{"card":`, want: carddoc.ErrPatchDecode},
		{name: "trailing x", input: valid + "x", want: carddoc.ErrPatchDecode},
		{name: "two objects", input: valid + valid, want: carddoc.ErrPatchDecode},
		{name: "trailing comma in ops", input: env(`"card":"c1","base_version":1,"ops":[` + okOp + `,]`), want: carddoc.ErrPatchDecode},

		// B2: undeclared members, matched case-sensitively
		{name: "tool wrapper", input: `{"tool":"carddoc.patch","input":` + valid + `}`, want: carddoc.ErrPatchDecode},
		{name: "member tool next to the envelope", input: env(`"tool":"` + leakMarker + `","card":"c1","base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "Card", input: env(`"Card":"c1","base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "Card next to card", input: env(`"card":"c1","Card":"` + leakMarker + `","base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "baseVersion", input: env(`"card":"c1","baseVersion":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "unknown envelope member", input: env(`"card":"c1","base_version":1,"ops":[` + okOp + `],"` + leakMarker + `":1`), want: carddoc.ErrPatchDecode},
		{name: "unknown member in an operation", input: one(`{"op":"remove","node":"n9","` + leakMarker + `":1}`), want: carddoc.ErrPatchDecode},
		{name: "Op in an operation", input: one(`{"Op":"remove","node":"n9"}`), want: carddoc.ErrPatchDecode},
		{name: "Node in an operation", input: one(`{"op":"remove","node":"n9","Node":"` + leakMarker + `"}`), want: carddoc.ErrPatchDecode},
		{name: "toLayer in an operation", input: one(`{"op":"move","node":"n4","toLayer":"L5"}`), want: carddoc.ErrPatchDecode},

		// B2: duplicate member names, anywhere
		{name: "duplicate card", input: env(`"card":"c1","card":"` + leakMarker + `","base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "duplicate ops", input: env(`"card":"c1","base_version":1,"ops":[` + okOp + `],"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "duplicate node in an operation", input: one(`{"op":"remove","node":"n9","node":"` + leakMarker + `"}`), want: carddoc.ErrPatchDecode},
		{name: "duplicate key inside set", input: one(`{"op":"update","node":"n4","set":{"fill":"ink","fill":"` + leakMarker + `"}}`), want: carddoc.ErrPatchDecode},
		{name: "duplicate key deep inside set", input: one(`{"op":"update","node":"n4","set":{"fill":{"a":1,"a":2}}}`), want: carddoc.ErrPatchDecode},
		{name: "duplicate member inside value", input: one(`{"op":"add","layer":"L4","value":{"type":"text","type":"` + leakMarker + `"}}`), want: carddoc.ErrPatchDecode},
		{name: "duplicate member deep inside value", input: one(`{"op":"add","layer":"L4","value":{"type":"text","style_over":{"size_pt":1,"size_pt":2}}}`), want: carddoc.ErrPatchDecode},
		{name: "duplicate member inside a set_copy value", input: one(`{"op":"set_copy","key":"rsvp","value":{"text":"a","text":"` + leakMarker + `"}}`), want: carddoc.ErrPatchDecode},

		// B2: invalid UTF-8, anywhere
		{name: "invalid UTF-8 in the reason", input: env(`"card":"c1","base_version":1,"ops":[` + okOp + `],"reason":"a` + "\xff" + `b"`), want: carddoc.ErrPatchDecode},
		{name: "invalid UTF-8 in a node id", input: one(`{"op":"remove","node":"n` + "\xff" + `9"}`), want: carddoc.ErrPatchDecode},
		{name: "invalid UTF-8 inside set", input: one(`{"op":"update","node":"n4","set":{"fill":"i` + "\xff" + `nk"}}`), want: carddoc.ErrPatchDecode},
		{name: "invalid UTF-8 inside value", input: one(`{"op":"set_copy","key":"rsvp","value":{"text":"a` + "\xff" + `b","approved":true}}`), want: carddoc.ErrPatchDecode},

		// B2: wrong JSON types
		{name: "card not a string", input: env(`"card":7,"base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "reason not a string", input: env(`"card":"c1","base_version":1,"ops":[` + okOp + `],"reason":7`), want: carddoc.ErrPatchDecode},
		{name: "ops an object", input: env(`"card":"c1","base_version":1,"ops":{}`), want: carddoc.ErrPatchDecode},
		{name: "ops a string", input: env(`"card":"c1","base_version":1,"ops":"` + leakMarker + `"`), want: carddoc.ErrPatchDecode},
		{name: "operation a number", input: env(`"card":"c1","base_version":1,"ops":[1]`), want: carddoc.ErrPatchDecode},
		{name: "operation an array", input: env(`"card":"c1","base_version":1,"ops":[[]]`), want: carddoc.ErrPatchDecode},
		{name: "operation a string", input: env(`"card":"c1","base_version":1,"ops":["` + leakMarker + `"]`), want: carddoc.ErrPatchDecode},
		{name: "op not a string", input: one(`{"op":7,"node":"n9"}`), want: carddoc.ErrPatchDecode},
		{name: "node not a string", input: one(`{"op":"remove","node":7}`), want: carddoc.ErrPatchDecode},
		{name: "layer not a string", input: one(`{"op":"remove_layer","layer":["` + leakMarker + `"]}`), want: carddoc.ErrPatchDecode},
		{name: "to_layer not a string", input: one(`{"op":"move","node":"n4","to_layer":{}}`), want: carddoc.ErrPatchDecode},
		{name: "key not a string", input: one(`{"op":"set_style","key":true,"value":null}`), want: carddoc.ErrPatchDecode},
		{name: "set an array", input: one(`{"op":"update","node":"n4","set":[]}`), want: carddoc.ErrPatchDecode},
		{name: "set a string", input: one(`{"op":"update","node":"n4","set":"` + leakMarker + `"}`), want: carddoc.ErrPatchDecode},
		{name: "base_version a string", input: env(`"card":"c1","base_version":"14","ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "base_version 1.5", input: env(`"card":"c1","base_version":1.5,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "index 1.5", input: one(`{"op":"move","node":"n4","index":1.5}`), want: carddoc.ErrPatchDecode},
		{name: "index a string", input: one(`{"op":"move","node":"n4","index":"0"}`), want: carddoc.ErrPatchDecode},

		// B3
		{name: "card empty", input: env(`"card":"","base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "card absent", input: env(`"base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "card null", input: env(`"card":null,"base_version":1,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "base_version 0", input: env(`"card":"c1","base_version":0,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "base_version negative", input: env(`"card":"c1","base_version":-3,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "base_version absent", input: env(`"card":"c1","ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "base_version null", input: env(`"card":"c1","base_version":null,"ops":[` + okOp + `]`), want: carddoc.ErrPatchDecode},
		{name: "empty object", input: `{}`, want: carddoc.ErrPatchDecode},
		{name: "card empty before ops empty", input: env(`"card":"","base_version":1,"ops":[]`), want: carddoc.ErrPatchDecode},
		{name: "base_version 0 before a malformed operation", input: env(`"card":"c1","base_version":0,"ops":[{"op":"` + leakMarker + `"}]`), want: carddoc.ErrPatchDecode},
		{name: "unknown member before a malformed operation", input: env(`"card":"c1","base_version":1,"ops":[{"op":"remove"},{"op":"remove","node":"n9","colour":1}]`), want: carddoc.ErrPatchDecode},

		// B4
		{name: "ops absent", input: env(`"card":"c1","base_version":1`), want: carddoc.ErrEmptyPatch},
		{name: "ops null", input: env(`"card":"c1","base_version":1,"ops":null`), want: carddoc.ErrEmptyPatch},
		{name: "ops empty", input: env(`"card":"c1","base_version":1,"ops":[],"reason":"` + leakMarker + `"`), want: carddoc.ErrEmptyPatch},
	}

	// B5, B6: one row per way to break the shape of each kind. The offending
	// operation is the second of three, after a well-formed one.
	bad := func(name string, kind carddoc.OpKind, op string) {
		rows = append(rows, row{
			name:  "malformed " + name,
			input: patchText(sampleID, sampleVersion, okOp, op, `{"op":"remove"}`),
			want:  carddoc.ErrInvalidOp, op: 1, kind: kind,
		})
	}
	const node = `{"type":"text","copy":"copy.invocation"}`
	bad("unknown op", "explode", `{"op":"explode","node":"n9"}`)
	bad("unknown op named by a marker", leakMarker, `{"op":"`+leakMarker+`"}`)
	bad("op in upper case", "Remove", `{"op":"Remove","node":"n9"}`)
	bad("op absent", "", `{"node":"n9"}`)
	bad("op empty", "", `{"op":"","node":"n9"}`)
	bad("empty operation", "", `{}`)

	bad("add without layer", carddoc.OpAdd, `{"op":"add","value":`+node+`}`)
	bad("add without value", carddoc.OpAdd, `{"op":"add","layer":"`+leakMarker+`"}`)
	bad("add with layer null", carddoc.OpAdd, `{"op":"add","layer":null,"value":`+node+`}`)
	bad("add with node", carddoc.OpAdd, `{"op":"add","layer":"L4","value":`+node+`,"node":"`+leakMarker+`"}`)
	bad("add with to_layer", carddoc.OpAdd, `{"op":"add","layer":"L4","value":`+node+`,"to_layer":"L5"}`)
	bad("add with key", carddoc.OpAdd, `{"op":"add","layer":"L4","value":`+node+`,"key":"`+leakMarker+`"}`)
	bad("add with set", carddoc.OpAdd, `{"op":"add","layer":"L4","value":`+node+`,"set":{"fill":"ink"}}`)

	bad("update without node", carddoc.OpUpdate, `{"op":"update","set":{"fill":"`+leakMarker+`"}}`)
	bad("update without set", carddoc.OpUpdate, `{"op":"update","node":"`+leakMarker+`"}`)
	bad("update with an empty set", carddoc.OpUpdate, `{"op":"update","node":"n4","set":{}}`)
	bad("update with set null", carddoc.OpUpdate, `{"op":"update","node":"n4","set":null}`)
	bad("update with value", carddoc.OpUpdate, `{"op":"update","node":"n4","set":{"fill":"ink"},"value":"`+leakMarker+`"}`)
	bad("update with value null", carddoc.OpUpdate, `{"op":"update","node":"n4","set":{"fill":"ink"},"value":null}`)
	bad("update with layer", carddoc.OpUpdate, `{"op":"update","node":"n4","set":{"fill":"ink"},"layer":"L2"}`)
	bad("update with to_layer", carddoc.OpUpdate, `{"op":"update","node":"n4","set":{"fill":"ink"},"to_layer":"L5"}`)
	bad("update with index", carddoc.OpUpdate, `{"op":"update","node":"n4","set":{"fill":"ink"},"index":0}`)
	bad("update with key", carddoc.OpUpdate, `{"op":"update","node":"n4","set":{"fill":"ink"},"key":"`+leakMarker+`"}`)

	bad("move without node", carddoc.OpMove, `{"op":"move","to_layer":"`+leakMarker+`"}`)
	bad("move with neither to_layer nor index", carddoc.OpMove, `{"op":"move","node":"`+leakMarker+`"}`)
	bad("move with both null", carddoc.OpMove, `{"op":"move","node":"n4","to_layer":null,"index":null}`)
	bad("move with layer", carddoc.OpMove, `{"op":"move","node":"n4","to_layer":"L5","layer":"`+leakMarker+`"}`)
	bad("move with layer instead of to_layer", carddoc.OpMove, `{"op":"move","node":"n4","layer":"L5"}`)
	bad("move with value", carddoc.OpMove, `{"op":"move","node":"n4","index":0,"value":{}}`)
	bad("move with set", carddoc.OpMove, `{"op":"move","node":"n4","index":0,"set":{"fill":"ink"}}`)
	bad("move with key", carddoc.OpMove, `{"op":"move","node":"n4","index":0,"key":"k"}`)

	bad("remove without node", carddoc.OpRemove, `{"op":"remove"}`)
	bad("remove with node null", carddoc.OpRemove, `{"op":"remove","node":null}`)
	bad("remove with an empty node", carddoc.OpRemove, `{"op":"remove","node":""}`)
	bad("remove with layer", carddoc.OpRemove, `{"op":"remove","node":"n9","layer":"`+leakMarker+`"}`)
	bad("remove with layer only", carddoc.OpRemove, `{"op":"remove","layer":"L2"}`)
	bad("remove with to_layer", carddoc.OpRemove, `{"op":"remove","node":"n9","to_layer":"L5"}`)
	bad("remove with index", carddoc.OpRemove, `{"op":"remove","node":"n9","index":0}`)
	bad("remove with key", carddoc.OpRemove, `{"op":"remove","node":"n9","key":"k"}`)
	bad("remove with set", carddoc.OpRemove, `{"op":"remove","node":"n9","set":{"fill":"ink"}}`)
	bad("remove with value", carddoc.OpRemove, `{"op":"remove","node":"n9","value":null}`)

	bad("add_layer without value", carddoc.OpAddLayer, `{"op":"add_layer","layer":"`+leakMarker+`"}`)
	bad("add_layer with node", carddoc.OpAddLayer, `{"op":"add_layer","value":{"id":"L6"},"node":"n9"}`)
	bad("add_layer with to_layer", carddoc.OpAddLayer, `{"op":"add_layer","value":{"id":"L6"},"to_layer":"L5"}`)
	bad("add_layer with index", carddoc.OpAddLayer, `{"op":"add_layer","value":{"id":"L6"},"index":0}`)
	bad("add_layer with key", carddoc.OpAddLayer, `{"op":"add_layer","value":{"id":"L6"},"key":"`+leakMarker+`"}`)
	bad("add_layer with set", carddoc.OpAddLayer, `{"op":"add_layer","value":{"id":"L6"},"set":{"name":"x"}}`)

	bad("remove_layer without layer", carddoc.OpRemoveLayer, `{"op":"remove_layer"}`)
	bad("remove_layer with an empty layer", carddoc.OpRemoveLayer, `{"op":"remove_layer","layer":""}`)
	bad("remove_layer with node", carddoc.OpRemoveLayer, `{"op":"remove_layer","layer":"L2","node":"`+leakMarker+`"}`)
	bad("remove_layer with node only", carddoc.OpRemoveLayer, `{"op":"remove_layer","node":"L2"}`)
	bad("remove_layer with to_layer", carddoc.OpRemoveLayer, `{"op":"remove_layer","layer":"L2","to_layer":"L5"}`)
	bad("remove_layer with index", carddoc.OpRemoveLayer, `{"op":"remove_layer","layer":"L2","index":0}`)
	bad("remove_layer with key", carddoc.OpRemoveLayer, `{"op":"remove_layer","layer":"L2","key":"k"}`)
	bad("remove_layer with set", carddoc.OpRemoveLayer, `{"op":"remove_layer","layer":"L2","set":{"fill":"ink"}}`)
	bad("remove_layer with value", carddoc.OpRemoveLayer, `{"op":"remove_layer","layer":"L2","value":null}`)

	for _, kind := range []carddoc.OpKind{carddoc.OpSetCopy, carddoc.OpSetSwatch, carddoc.OpSetStyle} {
		k := string(kind)
		bad(k+" without key", kind, `{"op":"`+k+`","value":{"spot":"`+leakMarker+`"}}`)
		bad(k+" with an empty key", kind, `{"op":"`+k+`","key":"","value":null}`)
		bad(k+" with key null", kind, `{"op":"`+k+`","key":null,"value":null}`)
		bad(k+" without value", kind, `{"op":"`+k+`","key":"`+leakMarker+`"}`)
		bad(k+" with node", kind, `{"op":"`+k+`","key":"k","value":null,"node":"`+leakMarker+`"}`)
		bad(k+" with layer", kind, `{"op":"`+k+`","key":"k","value":null,"layer":"L2"}`)
		bad(k+" with to_layer", kind, `{"op":"`+k+`","key":"k","value":null,"to_layer":"L5"}`)
		bad(k+" with index", kind, `{"op":"`+k+`","key":"k","value":null,"index":0}`)
		bad(k+" with set", kind, `{"op":"`+k+`","key":"k","value":null,"set":{"fill":"ink"}}`)
	}

	// B5: the index is that of the first malformed operation.
	rows = append(rows,
		row{name: "malformed first operation", input: one(`{"op":"update","node":"n4"}`), want: carddoc.ErrInvalidOp, op: 0, kind: carddoc.OpUpdate},
		row{name: "malformed fourth operation", input: patchText(sampleID, sampleVersion, okOp, okOp, okOp, `{"op":"move","node":"n4"}`), want: carddoc.ErrInvalidOp, op: 3, kind: carddoc.OpMove},
		row{name: "malformed and fact-touching", input: one(`{"op":"update","set":{"text":"` + brideBangla + `"}}`), want: carddoc.ErrInvalidOp, op: 0, kind: carddoc.OpUpdate},
	)

	names := map[string]bool{}
	for _, tc := range rows {
		if names[tc.name] {
			t.Fatalf("test error: two rows are named %q", tc.name)
		}
		names[tc.name] = true
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(tc.input)
			kept := bytes.Clone(data)
			p, err := carddoc.ParsePatch(data)
			if err == nil {
				t.Fatalf("ParsePatch succeeds, want %v", tc.want)
			}
			if p != nil {
				t.Errorf("ParsePatch returns a non-nil patch together with the error %v", err)
			}
			if !bytes.Equal(data, kept) {
				t.Errorf("ParsePatch changed its input")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("ParsePatch fails with %v, want an error that is %v", err, tc.want)
			}
			if errors.Is(err, carddoc.ErrFactsLocked) {
				t.Errorf("ParsePatch reports ErrFactsLocked: %v", err)
			}
			var pe *carddoc.PatchError
			if tc.want == carddoc.ErrInvalidOp {
				wantPatchError(t, err, tc.op, tc.kind, carddoc.ErrInvalidOp)
				if errors.Is(err, carddoc.ErrPatchDecode) {
					t.Errorf("a malformed operation is also ErrPatchDecode: %v", err)
				}
			} else if errors.As(err, &pe) {
				t.Errorf("the error %v is a *PatchError, want a plain %v", err, tc.want)
			}
			if tc.want == carddoc.ErrEmptyPatch && errors.Is(err, carddoc.ErrPatchDecode) {
				t.Errorf("a patch without operations is also ErrPatchDecode: %v", err)
			}
			wantNoText(t, err, leakMarker, brideBangla, "carddoc.patch")
			if text := err.Error(); text == "" {
				t.Errorf("the error has an empty text")
			}
		})
	}
}

// TestParsePatchErrorText proves AC-05-12 (B9): the text of a ParsePatch
// error repeats no string value and no member name of the input, in any of
// the four scripts, wherever the offending input sits.
func TestParsePatchErrorText(t *testing.T) {
	markers := []string{brideLatin, brideBangla, groomDeva, hostNastaliq, dateValue, venueValue}
	for i, m := range markers {
		inputs := map[string]string{
			"member name in the envelope":  `{"card":"c1","base_version":1,"ops":[{"op":"remove","node":"n9"}],"` + m + `":1}`,
			"member name in an operation":  `{"card":"c1","base_version":1,"ops":[{"op":"remove","node":"n9","` + m + `":1}]}`,
			"card of the wrong type next":  `{"card":"` + m + `","base_version":"` + m + `","ops":[]}`,
			"reason of a patch without op": `{"card":"` + m + `","base_version":1,"ops":[],"reason":"` + m + `"}`,
			"kind of an operation":         `{"card":"c1","base_version":1,"ops":[{"op":"` + m + `","node":"` + m + `"}]}`,
			"node of a malformed update":   `{"card":"c1","base_version":1,"ops":[{"op":"update","node":"` + m + `","value":"` + m + `"}]}`,
			"value after the object":       `{"card":"c1","base_version":1,"ops":[{"op":"remove","node":"n9"}]}"` + m + `"`,
			"duplicate member in a value":  `{"card":"c1","base_version":1,"ops":[{"op":"add","layer":"L4","value":{"` + m + `":1,"` + m + `":2}}]}`,
		}
		for name, input := range inputs {
			p, err := carddoc.ParsePatch([]byte(input))
			if err == nil || p != nil {
				t.Errorf("marker %d, %s: ParsePatch = %v, %v, want a nil patch and an error", i, name, p, err)
				continue
			}
			if strings.Contains(err.Error(), m) {
				t.Errorf("marker %d, %s: the error text repeats the input: %s", i, name, err)
			}
			quoted := strconv.QuoteToASCII(m)
			if strings.Contains(err.Error(), quoted[1:len(quoted)-1]) {
				t.Errorf("marker %d, %s: the error text repeats the input, escaped: %s", i, name, err)
			}
		}
	}
}

// FuzzParsePatch proves AC-05-17: ParsePatch never panics; on error the patch
// is nil and the error is ErrPatchTooLarge, ErrPatchDecode, ErrEmptyPatch or
// a *PatchError wrapping ErrInvalidOp (B42); on success the patch satisfies
// B8 and TouchesFacts does not panic and does not change it (B10).
func FuzzParsePatch(f *testing.F) {
	f.Add(readSheetPatch(f))
	all := make([]string, 0, len(exampleOps))
	for _, ex := range exampleOps {
		f.Add([]byte(patchText(sampleID, sampleVersion, ex.text)))
		all = append(all, ex.text)
	}
	f.Add([]byte(patchText(sampleID, sampleVersion, all...)))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(``))
	f.Add([]byte(`{"card":"c1","card":"c2","base_version":1,"ops":[{"op":"remove","node":"n9"}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"remove","node":"n9","colour":1}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"remove","node":"n9"}],"tool":"carddoc.patch"}`))
	f.Add([]byte("{\"card\":\"c\xff1\",\"base_version\":1,\"ops\":[{\"op\":\"remove\",\"node\":\"n9\"}]}"))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"update","node":"n12","set":{"text":"` + brideBangla + `","facts_sha256":null}}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"update","node":"n12","set":{"bind":"` + hostNastaliq + `"}}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"add","layer":"L4","value":{"type":"text","text":"` + groomDeva + `"}}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"add","layer":"L4","value":` + strings.Repeat("[", 512) + strings.Repeat("]", 512) + `}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"explode"}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"move","node":"n4"}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[]}`))
	f.Add([]byte(`{"card":"","base_version":0,"ops":null}`))
	f.Add([]byte(`{"card":"c1","base_version":1.5,"ops":[{"op":"move","node":"n4","index":1.5}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"move","node":"n4","index":-9223372036854775808}]}`))
	f.Add([]byte(`{"card":"c1","base_version":1,"ops":[{"op":"set_style","key":"small","value": null }]}`))
	f.Add([]byte(strings.Repeat("[", 4096) + strings.Repeat("]", 4096)))

	f.Fuzz(func(t *testing.T, data []byte) {
		kept := bytes.Clone(data)
		p, err := carddoc.ParsePatch(data)
		if !bytes.Equal(data, kept) {
			t.Fatalf("ParsePatch changed its input")
		}
		if err != nil {
			if p != nil {
				t.Fatalf("ParsePatch returns a non-nil patch together with the error %v", err)
			}
			var pe *carddoc.PatchError
			isOp := errors.As(err, &pe) && pe != nil
			tooLarge := errors.Is(err, carddoc.ErrPatchTooLarge)
			switch {
			case isOp:
				if !errors.Is(err, carddoc.ErrInvalidOp) {
					t.Fatalf("the *PatchError %v does not wrap ErrInvalidOp", err)
				}
				if errors.Is(err, carddoc.ErrPatchDecode) {
					t.Fatalf("a malformed operation is also ErrPatchDecode: %v", err)
				}
				if pe.Op < 0 {
					t.Fatalf("PatchError.Op = %d", pe.Op)
				}
				if !strings.HasPrefix(pe.Error(), "carddoc:") {
					t.Fatalf("PatchError.Error() = %q, want the prefix carddoc:", pe.Error())
				}
			case tooLarge, errors.Is(err, carddoc.ErrPatchDecode), errors.Is(err, carddoc.ErrEmptyPatch):
			default:
				t.Fatalf("the error %v (%T) is not one of the four errors of ParsePatch", err, err)
			}
			if tooLarge != (len(data) > carddoc.MaxPatchBytes) {
				t.Fatalf("ErrPatchTooLarge = %t for an input of %d bytes", tooLarge, len(data))
			}
			if errors.Is(err, carddoc.ErrFactsLocked) {
				t.Fatalf("ParsePatch reports ErrFactsLocked: %v", err)
			}
			return
		}
		checkParsed(t, p)
		if t.Failed() {
			t.FailNow()
		}
		snap := snapshot(p)
		first := p.TouchesFacts()
		if second := p.TouchesFacts(); first != second {
			t.Fatalf("TouchesFacts gives %t and then %t for the same patch", first, second)
		}
		if got := snapshot(p); got != snap {
			t.Fatalf("TouchesFacts modified the patch\nbefore: %s\nafter:  %s", snap, got)
		}
	})
}
