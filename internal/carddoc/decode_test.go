package carddoc_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// smallJSON is a small valid document. The rejection tests change one piece
// of it at a time.
const smallJSON = `{"id":"c1","version":1,"size":{"w_mm":127,"h_mm":178,"bleed_mm":3,"safe_mm":5},"locale":{"lang":"en","script":"Latn","dir":"ltr"},"swatches":{"ink":{"cmyk":[0,0,0,100]}},"styles":{"body":{"font":"f1","size_pt":9}},"copy":{"line":{"text":"Together with their families","approved":true}},"layers":[{"id":"L1","plate":"process","name":"art","nodes":[{"id":"n1","type":"text","copy":"copy.line","style":"body","style_over":{"size_pt":10},"at_mm":[10,20],"box_mm":[1,2,30,40]}]}]}`

// swapIn returns smallJSON with its only occurrence of old replaced by new.
func swapIn(t *testing.T, old, new string) string {
	t.Helper()
	if n := strings.Count(smallJSON, old); n != 1 {
		t.Fatalf("test error: %q occurs %d times in the small document, want once", old, n)
	}
	return strings.Replace(smallJSON, old, new, 1)
}

// checkDecodeFails asserts B7 and the kind of the error: a nil document and an
// error that is want.
func checkDecodeFails(t *testing.T, input string, want error) error {
	t.Helper()
	doc, err := carddoc.Decode([]byte(input))
	if err == nil {
		t.Fatalf("Decode succeeds, want %v", want)
	}
	if doc != nil {
		t.Errorf("Decode returns a non-nil document together with the error %v", err)
	}
	if !errors.Is(err, want) {
		t.Fatalf("Decode fails with %v, want an error that is %v", err, want)
	}
	return err
}

// TestDecodeSample proves AC-04-1: the document of sheet 11 decodes, validates
// and re-encodes to bytes that decode to an equal document.
func TestDecodeSample(t *testing.T) {
	data := readSample(t)
	kept := bytes.Clone(data)

	d, err := carddoc.Decode(data)
	if err != nil {
		t.Fatalf("Decode of the sample fails: %v", err)
	}
	if d == nil {
		t.Fatalf("Decode of the sample returns a nil document and a nil error")
	}
	if !bytes.Equal(data, kept) {
		t.Errorf("Decode changed its input")
	}
	if err := carddoc.Validate(d); err != nil {
		t.Errorf("Validate of the decoded sample = %v, want nil", err)
	}

	if d.ID != "card_0192f3a1" || d.Version != 14 {
		t.Errorf("id and version are %q and %d, want card_0192f3a1 and 14", d.ID, d.Version)
	}
	if want := (carddoc.Size{WMM: 127, HMM: 178, BleedMM: 3, SafeMM: 5}); d.Size != want {
		t.Errorf("size is %+v, want %+v", d.Size, want)
	}
	if want := (carddoc.Locale{Lang: "bn", Script: "Beng", Dir: "ltr"}); d.Locale != want {
		t.Errorf("locale is %+v, want %+v", d.Locale, want)
	}
	if d.FactsSHA256 != abFactsHash {
		t.Errorf("facts_sha256 is %q, want %q", d.FactsSHA256, abFactsHash)
	}
	if len(d.Swatches) != 3 || len(d.Styles) != 3 || len(d.Copy) != 2 {
		t.Errorf("the sample has %d swatches, %d styles and %d copy blocks, want 3, 3 and 2", len(d.Swatches), len(d.Styles), len(d.Copy))
	}
	if ink := d.Swatches["ink"]; ink.CMYK == nil || *ink.CMYK != [4]float64{22, 100, 88, 28} || ink.Spot != "" {
		t.Errorf("the swatch ink is %+v, want cmyk 22 100 88 28", ink)
	}
	if foil := d.Swatches["foil"]; foil.CMYK != nil || foil.Spot != "GoldFoil" || foil.Preview != "#C9A227" {
		t.Errorf("the swatch foil is %+v, want the spot GoldFoil with preview #C9A227", foil)
	}
	if want := (carddoc.TextStyle{Font: "noto-serif-bengali-bold", SizePt: 28, Align: "center", TrackingEm: 0.02, Fill: "foil"}); d.Styles["names"] != want {
		t.Errorf("the style names is %+v, want %+v", d.Styles["names"], want)
	}
	if want := (carddoc.CopyBlock{Text: invocationText, Lang: "en", Approved: true}); d.Copy["invocation"] != want {
		t.Errorf("the copy block invocation is %+v, want %+v", d.Copy["invocation"], want)
	}
	if len(d.Layers) != 3 {
		t.Fatalf("the sample has %d layers, want 3", len(d.Layers))
	}
	for i, want := range []struct {
		id    string
		plate carddoc.Plate
		nodes int
	}{{"L2", carddoc.PlateProcess, 1}, {"L4", carddoc.PlateProcess, 2}, {"L5", carddoc.PlateFoil, 2}} {
		l := d.Layers[i]
		if l.ID != want.id || l.Plate != want.plate || len(l.Nodes) != want.nodes {
			t.Errorf("layer %d is %q on %q with %d nodes, want %q on %q with %d", i, l.ID, l.Plate, len(l.Nodes), want.id, want.plate, want.nodes)
		}
	}
	layer, node, ok := d.Node("n12")
	if !ok || layer == nil || node == nil {
		t.Fatalf("Node(n12) is not found in the sample")
	}
	if layer.ID != "L5" || node.Type != carddoc.NodeText || node.Bind != carddoc.FactKey("bride").Ref() || node.Copy != "" || node.Style != "names" {
		t.Errorf("n12 is %+v on layer %q, want a text node bound to the bride on L5", *node, layer.ID)
	}
	if node.AtMM == nil || *node.AtMM != [2]float64{63.5, 104} {
		t.Errorf("n12 is at %v, want 63.5, 104", node.AtMM)
	}
	if _, n4, ok := d.Node("n4"); !ok || n4.BoxMM == nil || *n4.BoxMM != [4]float64{8, 8, 111, 162} || n4.Ref != "asset:alpona-frame-07" {
		t.Errorf("n4 is not the asset node of the sample")
	}

	checkRoundTrip(t, d)
}

// TestDecodeRejects proves AC-04-2: an input that is not exactly one JSON
// object of the shape of Doc fails with ErrDecode and a nil document (B2–B4).
func TestDecodeRejects(t *testing.T) {
	t.Run("the unmodified text decodes", func(t *testing.T) {
		for name, input := range map[string]string{
			"as is":                     smallJSON,
			"with whitespace around":    " \t\r\n" + smallJSON + "\n \t\r",
			"with whitespace inside":    strings.ReplaceAll(smallJSON, ",", " ,\n\t"),
			"with members in any order": swapIn(t, `"id":"c1","version":1,`, `"version":1,"id":"c1",`),
		} {
			d, err := carddoc.Decode([]byte(input))
			if err != nil || d == nil {
				t.Fatalf("Decode of the small document %s = %v, %v; every rejection below would prove nothing", name, d, err)
			}
			if err := carddoc.Validate(d); err != nil {
				t.Errorf("Validate of the decoded document %s = %v, want nil", name, err)
			}
		}
	})

	type row struct{ name, input string }
	rows := []row{
		// Not one JSON object.
		{"empty input", ""},
		{"whitespace only", " \n\t"},
		{"top-level null", "null"},
		{"top-level array", "[]"},
		{"top-level string", `""`},
		{"top-level number", "1"},
		{"top-level boolean", "true"},
		{"the document inside an array", "[" + smallJSON + "]"},
		{"truncated", smallJSON[:len(smallJSON)-1]},
		{"cut in the middle", smallJSON[:len(smallJSON)/2]},
		{"a trailing comma in an object", swapIn(t, `"id":"c1",`, `"id":"c1",,`)},
		{"single quotes", swapIn(t, `"id":"c1"`, `'id':'c1'`)},
		{"a comment", "/* card */" + smallJSON},
		{"a NaN literal", swapIn(t, `"w_mm":127`, `"w_mm":NaN`)},
		{"trailing x", smallJSON + "x"},
		{"trailing object", smallJSON + "{}"},
		{"trailing null", smallJSON + " null"},
		{"trailing comma", smallJSON + ","},
		{"the document twice", smallJSON + "\n" + smallJSON},

		// Unknown members, at every depth (B2).
		{"unknown top-level member", swapIn(t, `{"id":"c1"`, `{"extra":1,"id":"c1"`)},
		{"unknown top-level member at the end", smallJSON[:len(smallJSON)-1] + `,"extra":null}`},
		{"unknown member in size", swapIn(t, `"safe_mm":5}`, `"safe_mm":5,"trim_mm":1}`)},
		{"unknown member in locale", swapIn(t, `"dir":"ltr"}`, `"dir":"ltr","region":"BD"}`)},
		{"unknown member in a swatch", swapIn(t, `"cmyk":[0,0,0,100]}`, `"cmyk":[0,0,0,100],"rgb":"#000000"}`)},
		{"unknown member in a style", swapIn(t, `"font":"f1",`, `"font":"f1","weight":700,`)},
		{"unknown member in a style override", swapIn(t, `{"size_pt":10}`, `{"size_pt":10,"italic":true}`)},
		{"unknown member in a copy block", swapIn(t, `"approved":true}`, `"approved":true,"note":"x"}`)},
		{"unknown member in a layer", swapIn(t, `"name":"art",`, `"name":"art","locked":true,`)},
		{"unknown member in a node", swapIn(t, `"type":"text",`, `"type":"text","z":1,`)},

		// Member names are case-sensitive (B3).
		{"ID instead of id", swapIn(t, `"id":"c1"`, `"ID":"c1"`)},
		{"ID beside id", swapIn(t, `"id":"c1"`, `"id":"c1","ID":"c1"`)},
		{"Type instead of type in a node", swapIn(t, `"type":"text"`, `"Type":"text"`)},
		{"W_MM instead of w_mm", swapIn(t, `"w_mm":127`, `"W_MM":127`)},
		{"Layers instead of layers", swapIn(t, `"layers":[`, `"Layers":[`)},

		// No member of a node can hold literal text (B4).
		{"text node with text", swapIn(t, `"type":"text",`, `"type":"text","text":"Together",`)},
		{"text node with content", swapIn(t, `"type":"text",`, `"type":"text","content":"Together",`)},
		{"text node with literal", swapIn(t, `"type":"text",`, `"type":"text","literal":"Together",`)},
		{"text node with value", swapIn(t, `"type":"text",`, `"type":"text","value":"Together",`)},
		{"text node with raw", swapIn(t, `"type":"text",`, `"type":"text","raw":"Together",`)},
		{"text node with string", swapIn(t, `"type":"text",`, `"type":"text","string":"Together",`)},
		{"text node with caption", swapIn(t, `"type":"text",`, `"type":"text","caption":"Together",`)},
		{"text node with label", swapIn(t, `"type":"text",`, `"type":"text","label":"Together",`)},
		{"text node with text instead of copy", swapIn(t, `"copy":"copy.line",`, `"text":"Together",`)},
		{"text node with an empty text", swapIn(t, `"type":"text",`, `"type":"text","text":"",`)},
		{"text node with a null text", swapIn(t, `"type":"text",`, `"type":"text","text":null,`)},

		// Duplicate members, in every kind of object (B2).
		{"duplicate id", swapIn(t, `"id":"c1"`, `"id":"c1","id":"c2"`)},
		{"duplicate id with the same value", swapIn(t, `"id":"c1"`, `"id":"c1","id":"c1"`)},
		{"duplicate member in size", swapIn(t, `"w_mm":127,`, `"w_mm":127,"w_mm":127,`)},
		{"duplicate member in a node", swapIn(t, `"type":"text",`, `"type":"text","type":"text",`)},
		{"duplicate member in a layer", swapIn(t, `"name":"art",`, `"name":"art","name":"art",`)},
		{"duplicate key in swatches", swapIn(t, `"ink":{"cmyk":[0,0,0,100]}`, `"ink":{"cmyk":[0,0,0,100]},"ink":{"cmyk":[0,0,0,100]}`)},
		{"duplicate key in styles", swapIn(t, `"body":{"font":"f1","size_pt":9}`, `"body":{"font":"f1","size_pt":9},"body":{"font":"f1","size_pt":9}`)},
		{"duplicate key in copy", swapIn(t, `"copy":{"line":{`, `"copy":{"line":{"text":"Together","approved":true},"line":{`)},
		{"duplicate layers", smallJSON[:len(smallJSON)-1] + `,"layers":[]}`},

		// Invalid UTF-8.
		{"invalid UTF-8 in a layer name", swapIn(t, `"name":"art"`, "\"name\":\"a\xffrt\"")},
		{"invalid UTF-8 in a copy text", swapIn(t, `Together with`, "Together\xc3\x28with")},
		{"invalid UTF-8 in a member name", swapIn(t, `"name":"art"`, "\"na\xffme\":\"art\"")},
		{"invalid UTF-8 in a map key", swapIn(t, `"ink":`, "\"in\xffk\":")},
		{"a truncated UTF-8 sequence in the id", swapIn(t, `"id":"c1"`, "\"id\":\"c\xe0\xa6\"")},

		// Wrong types.
		{"version as a string", swapIn(t, `"version":1,`, `"version":"1",`)},
		{"version with a fraction", swapIn(t, `"version":1,`, `"version":1.5,`)},
		{"version as a boolean", swapIn(t, `"version":1,`, `"version":true,`)},
		{"id as a number", swapIn(t, `"id":"c1"`, `"id":7`)},
		{"width as a string", swapIn(t, `"w_mm":127`, `"w_mm":"127"`)},
		{"width outside the range of a float64", swapIn(t, `"w_mm":127`, `"w_mm":1e999`)},
		{"negative width outside the range of a float64", swapIn(t, `"w_mm":127`, `"w_mm":-1e999`)},
		{"size as an array", swapIn(t, `{"w_mm":127,"h_mm":178,"bleed_mm":3,"safe_mm":5}`, `[127,178,3,5]`)},
		{"locale as a string", swapIn(t, `{"lang":"en","script":"Latn","dir":"ltr"}`, `"en-Latn"`)},
		{"swatches as an array", swapIn(t, `{"ink":{"cmyk":[0,0,0,100]}}`, `[]`)},
		{"cmyk as a string", swapIn(t, `[0,0,0,100]`, `"black"`)},
		{"cmyk with a string component", swapIn(t, `[0,0,0,100]`, `[0,0,0,"100"]`)},
		{"approved as a string", swapIn(t, `"approved":true`, `"approved":"yes"`)},
		{"copy text as a number", swapIn(t, `"text":"Together with their families"`, `"text":4`)},
		{"layers as an object", smallJSON[:strings.Index(smallJSON, `"layers":`)] + `"layers":{}}`},
		{"a layer as a string", smallJSON[:strings.Index(smallJSON, `"layers":`)] + `"layers":["L1"]}`},
		{"nodes as an object", smallJSON[:strings.Index(smallJSON, `"nodes":`)] + `"nodes":{}}]}`},
		{"a node as an array", smallJSON[:strings.Index(smallJSON, `"nodes":`)] + `"nodes":[[]]}]}`},
		{"node type as a number", swapIn(t, `"type":"text"`, `"type":5`)},
		{"at_mm as a string", swapIn(t, `"at_mm":[10,20]`, `"at_mm":"10,20"`)},
		{"at_mm as an object", swapIn(t, `"at_mm":[10,20]`, `"at_mm":{"x":10,"y":20}`)},
		{"style_over as a string", swapIn(t, `"style_over":{"size_pt":10}`, `"style_over":"body"`)},
		{"size_pt as a string", swapIn(t, `"size_pt":9`, `"size_pt":"9"`)},

		// Arrays of the wrong length.
		{"cmyk with three numbers", swapIn(t, `[0,0,0,100]`, `[0,0,100]`)},
		{"cmyk with five numbers", swapIn(t, `[0,0,0,100]`, `[0,0,0,0,100]`)},
		{"cmyk empty", swapIn(t, `[0,0,0,100]`, `[]`)},
		{"at_mm with one number", swapIn(t, `"at_mm":[10,20]`, `"at_mm":[10]`)},
		{"at_mm with three numbers", swapIn(t, `"at_mm":[10,20]`, `"at_mm":[10,20,30]`)},
		{"at_mm empty", swapIn(t, `"at_mm":[10,20]`, `"at_mm":[]`)},
		{"box_mm with three numbers", swapIn(t, `[1,2,30,40]`, `[1,2,30]`)},
		{"box_mm with five numbers", swapIn(t, `[1,2,30,40]`, `[1,2,30,40,50]`)},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			err := checkDecodeFails(t, r.input, carddoc.ErrDecode)
			if errors.Is(err, carddoc.ErrTooLarge) {
				t.Errorf("the error is also ErrTooLarge: %v", err)
			}
			var ve *carddoc.ValidationError
			if errors.As(err, &ve) {
				t.Errorf("the error is also a *ValidationError: %v", err)
			}
		})
	}
}

// TestDecodeErrors proves AC-04-14: ErrTooLarge above MaxDocBytes (B1), null
// members as zero values (B5), a *ValidationError and not ErrDecode for a
// well-formed but invalid document (B6), a nil document on every error (B7)
// and an error text that repeats nothing of the input (B8).
func TestDecodeErrors(t *testing.T) {
	if carddoc.MaxDocBytes != 1<<20 {
		t.Fatalf("MaxDocBytes = %d, want %d", carddoc.MaxDocBytes, 1<<20)
	}
	pad := func(n int) string { return smallJSON + strings.Repeat(" ", n-len(smallJSON)) }

	t.Run("a valid document padded to exactly MaxDocBytes decodes", func(t *testing.T) {
		input := pad(carddoc.MaxDocBytes)
		d, err := carddoc.Decode([]byte(input))
		if err != nil || d == nil {
			t.Fatalf("Decode of %d bytes = %v, %v; want the document", len(input), d, err)
		}
		if d.ID != "c1" {
			t.Errorf("the id is %q, want c1", d.ID)
		}
	})
	t.Run("a valid document padded to MaxDocBytes+1 is too large", func(t *testing.T) {
		err := checkDecodeFails(t, pad(carddoc.MaxDocBytes+1), carddoc.ErrTooLarge)
		if errors.Is(err, carddoc.ErrDecode) {
			t.Errorf("the error is also ErrDecode: %v", err)
		}
	})
	t.Run("the size is checked before the content", func(t *testing.T) {
		const marker = "zzq7oversize"
		input := strings.Repeat(marker+"\xff{[", carddoc.MaxDocBytes/15+1)
		if len(input) <= carddoc.MaxDocBytes {
			t.Fatalf("test error: the input has %d bytes", len(input))
		}
		err := checkDecodeFails(t, input, carddoc.ErrTooLarge)
		if errors.Is(err, carddoc.ErrDecode) {
			t.Errorf("an oversized malformed input is ErrDecode, want ErrTooLarge only: %v", err)
		}
		if strings.Contains(err.Error(), marker) {
			t.Errorf("the error text repeats the input: %q", err)
		}
	})
	t.Run("malformed input of exactly MaxDocBytes is ErrDecode", func(t *testing.T) {
		err := checkDecodeFails(t, strings.Repeat("[", carddoc.MaxDocBytes), carddoc.ErrDecode)
		if errors.Is(err, carddoc.ErrTooLarge) {
			t.Errorf("an input of MaxDocBytes bytes is ErrTooLarge: %v", err)
		}
	})

	t.Run("a well-formed document with version 0 is a validation error", func(t *testing.T) {
		doc, err := carddoc.Decode([]byte(swapIn(t, `"version":1,`, `"version":0,`)))
		if doc != nil {
			t.Errorf("Decode returns a non-nil document for an invalid one")
		}
		if errors.Is(err, carddoc.ErrDecode) || errors.Is(err, carddoc.ErrTooLarge) {
			t.Errorf("the error is ErrDecode or ErrTooLarge: %v", err)
		}
		checkIssues(t, err, []pair{{carddoc.CodeVersionInvalid, "/version"}}, nil)
	})
	t.Run("every issue of an invalid document is returned", func(t *testing.T) {
		input := swapIn(t, `"copy":"copy.line",`, `"copy":"copy.nosuch","fill":"nosuch",`)
		input = strings.Replace(input, `"plate":"process"`, `"plate":"letterpress"`, 1)
		doc, err := carddoc.Decode([]byte(input))
		if doc != nil {
			t.Errorf("Decode returns a non-nil document for an invalid one")
		}
		if errors.Is(err, carddoc.ErrDecode) {
			t.Errorf("the error is ErrDecode: %v", err)
		}
		checkIssues(t, err, []pair{
			{carddoc.CodeLayerPlate, "/layers/0/plate"},
			{carddoc.CodeTextCopyRef, "/layers/0/nodes/0/copy"},
			{carddoc.CodeSwatchUnknown, "/layers/0/nodes/0/fill"},
		}, nil)
	})
	t.Run("an empty object is a validation error", func(t *testing.T) {
		doc, err := carddoc.Decode([]byte(`{}`))
		if doc != nil {
			t.Errorf("Decode returns a non-nil document for {}")
		}
		if errors.Is(err, carddoc.ErrDecode) {
			t.Errorf("the error is ErrDecode: %v", err)
		}
		ve := asValidation(t, err)
		got := pairsOf(ve.Issues)
		for _, want := range []pair{{carddoc.CodeIDMissing, "/id"}, {carddoc.CodeVersionInvalid, "/version"}} {
			if !slices.Contains(got, want) {
				t.Errorf("the issue %v is missing; got %v", want, got)
			}
		}
		checkIssueForm(t, ve)
	})

	t.Run("the error text repeats no member name and no string of the input", func(t *testing.T) {
		const nameMarker, valueMarker = "zzq7member", "zzq7value"
		inputs := map[string]string{
			"unknown member":     swapIn(t, `{"id":"c1"`, `{"`+nameMarker+`":"`+valueMarker+`","id":"c1"`),
			"wrong type":         swapIn(t, `"version":1,`, `"version":"`+valueMarker+`",`),
			"duplicate map key":  swapIn(t, `"ink":{"cmyk":[0,0,0,100]}`, `"`+nameMarker+`":{"spot":"`+valueMarker+`"},"`+nameMarker+`":{"spot":"`+valueMarker+`"}`),
			"node with a text":   swapIn(t, `"type":"text",`, `"type":"text","text":"`+valueMarker+`",`),
			"malformed after it": swapIn(t, `"id":"c1"`, `"id":"`+valueMarker+`" "`+nameMarker+`"`),
			"invalid UTF-8":      swapIn(t, `"name":"art"`, "\"name\":\""+valueMarker+"\xff\""),
		}
		for name, input := range inputs {
			err := checkDecodeFails(t, input, carddoc.ErrDecode)
			for _, marker := range []string{nameMarker, valueMarker} {
				if strings.Contains(err.Error(), marker) {
					t.Errorf("%s: the error text repeats %q of the input: %q", name, marker, err)
				}
			}
		}
	})

	t.Run("a null at_mm decodes to a nil pointer", func(t *testing.T) {
		d, err := carddoc.Decode([]byte(swapIn(t, `"at_mm":[10,20]`, `"at_mm":null`)))
		if err != nil || d == nil {
			t.Fatalf("Decode = %v, %v; want the document", d, err)
		}
		_, n, ok := d.Node("n1")
		if !ok {
			t.Fatalf("the node n1 is not found")
		}
		if n.AtMM != nil {
			t.Errorf("at_mm is %v, want nil", *n.AtMM)
		}
		if n.BoxMM == nil || *n.BoxMM != [4]float64{1, 2, 30, 40} {
			t.Errorf("box_mm is %v, want 1 2 30 40", n.BoxMM)
		}
	})
	t.Run("null members decode to zero values", func(t *testing.T) {
		const input = `{"id":"c1","version":1,"size":{"w_mm":127,"h_mm":178,"bleed_mm":null,"safe_mm":5},` +
			`"locale":{"lang":"en","script":"Latn","dir":"ltr"},"swatches":null,"styles":null,"copy":null,"facts_sha256":null,` +
			`"layers":[{"id":"L1","plate":"process","name":null,"nodes":[{"id":"n1","type":"shape","bind":null,"copy":null,` +
			`"ref":null,"style":null,"style_over":null,"at_mm":null,"box_mm":null,"fill":null,"stroke":null,"stroke_mm":null,` +
			`"path":"M0 0L10 0L10 10Z","rotate_deg":null,"opacity":null}]},{"id":"L2","plate":"foil","name":"empty","nodes":null}]}`
		d, err := carddoc.Decode([]byte(input))
		if err != nil || d == nil {
			t.Fatalf("Decode = %v, %v; want the document", d, err)
		}
		if d.Swatches != nil || d.Styles != nil || d.Copy != nil {
			t.Errorf("swatches, styles and copy are %v, %v and %v; want three nil maps", d.Swatches, d.Styles, d.Copy)
		}
		if d.FactsSHA256 != "" || d.Size.BleedMM != 0 {
			t.Errorf("facts_sha256 is %q and bleed_mm is %v, want the zero values", d.FactsSHA256, d.Size.BleedMM)
		}
		if len(d.Layers) != 2 || len(d.Layers[0].Nodes) != 1 {
			t.Fatalf("the document has %d layers, want 2 with one node in the first", len(d.Layers))
		}
		if d.Layers[0].Name != "" {
			t.Errorf("the name of the first layer is %q, want empty", d.Layers[0].Name)
		}
		if d.Layers[1].Nodes != nil {
			t.Errorf("the nodes of the second layer are %v, want a nil slice", d.Layers[1].Nodes)
		}
		n := d.Layers[0].Nodes[0]
		if n.StyleOver != nil || n.AtMM != nil || n.BoxMM != nil || n.Opacity != nil {
			t.Errorf("the pointers of the node are not all nil: %+v", n)
		}
		if n.Bind != "" || n.Copy != "" || n.Ref != "" || n.Style != "" || n.Fill != "" || n.Stroke != "" || n.StrokeMM != 0 || n.RotateDeg != 0 {
			t.Errorf("a null member of the node is not the zero value: %+v", n)
		}
	})
	t.Run("null layers decode to a nil slice", func(t *testing.T) {
		const input = `{"id":"c1","version":1,"size":{"w_mm":127,"h_mm":178,"bleed_mm":3,"safe_mm":5},` +
			`"locale":{"lang":"en","script":"Latn","dir":"ltr"},"swatches":{},"layers":null}`
		d, err := carddoc.Decode([]byte(input))
		if err != nil || d == nil {
			t.Fatalf("Decode = %v, %v; want the document", d, err)
		}
		if d.Layers != nil {
			t.Errorf("layers are %v, want a nil slice", d.Layers)
		}
	})
	t.Run("a null in a required place is validated, not refused", func(t *testing.T) {
		for name, tc := range map[string]struct {
			input string
			want  pair
		}{
			"id":      {swapIn(t, `"id":"c1"`, `"id":null`), pair{carddoc.CodeIDMissing, "/id"}},
			"version": {swapIn(t, `"version":1,`, `"version":null,`), pair{carddoc.CodeVersionInvalid, "/version"}},
			"plate":   {swapIn(t, `"plate":"process"`, `"plate":null`), pair{carddoc.CodeLayerPlate, "/layers/0/plate"}},
			"type":    {swapIn(t, `"type":"text"`, `"type":null`), pair{carddoc.CodeNodeType, "/layers/0/nodes/0/type"}},
			"copy":    {swapIn(t, `"copy":"copy.line"`, `"copy":null`), pair{carddoc.CodeTextBinding, "/layers/0/nodes/0"}},
		} {
			doc, err := carddoc.Decode([]byte(tc.input))
			if doc != nil {
				t.Errorf("%s: Decode returns a non-nil document for an invalid one", name)
			}
			if errors.Is(err, carddoc.ErrDecode) {
				t.Errorf("%s: a null member is ErrDecode: %v", name, err)
				continue
			}
			checkIssues(t, err, []pair{tc.want}, nil)
		}
	})
}

// FuzzDecode proves AC-04-18: Decode never panics (B9); on error the document
// is nil and the error is ErrTooLarge, ErrDecode or a *ValidationError (B7);
// on success the document validates, encodes, decodes to an Equal document,
// encodes again to the same bytes (B11, B13) and its outline has one line for
// the card, one per layer and one per node (B41).
func FuzzDecode(f *testing.F) {
	f.Add(readSample(f))
	f.Add([]byte(workedExampleJSON))
	f.Add([]byte(smallJSON))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(``))
	f.Add([]byte(strings.Replace(smallJSON, `"id":"c1"`, `"id":"c1","id":"c2"`, 1)))
	f.Add([]byte(strings.Replace(smallJSON, `"type":"text",`, `"type":"text","text":"Together",`, 1)))
	f.Add([]byte(strings.Replace(smallJSON, `"name":"art"`, "\"name\":\"a\xffrt\"", 1)))
	f.Add([]byte(strings.Replace(smallJSON, `"version":1,`, `"version":0,`, 1)))
	f.Add([]byte(strings.Replace(smallJSON, `"at_mm":[10,20]`, `"at_mm":null`, 1)))
	f.Add([]byte(strings.Replace(smallJSON, `"w_mm":127`, `"w_mm":1e999`, 1)))
	f.Add([]byte(strings.Repeat("[", 4096) + strings.Repeat("]", 4096)))
	f.Add([]byte(`{"layers":` + strings.Repeat("[", 512) + strings.Repeat("]", 512) + `}`))
	f.Add([]byte(`{"id":"c1","version":1,"size":{"w_mm":1,"h_mm":1,"bleed_mm":0,"safe_mm":0},"locale":{"lang":"ur","script":"Arab","dir":"rtl"},"swatches":{},"layers":[{"id":"a b","plate":"emboss","name":"x\ny","nodes":[]}]}`))
	f.Add([]byte(smallJSON + "x"))

	f.Fuzz(func(t *testing.T, data []byte) {
		kept := bytes.Clone(data)
		doc, err := carddoc.Decode(data)
		if !bytes.Equal(data, kept) {
			t.Fatalf("Decode changed its input")
		}
		if err != nil {
			if doc != nil {
				t.Fatalf("Decode returns a non-nil document together with the error %v", err)
			}
			var ve *carddoc.ValidationError
			tooLarge := errors.Is(err, carddoc.ErrTooLarge)
			if !tooLarge && !errors.Is(err, carddoc.ErrDecode) && !errors.As(err, &ve) {
				t.Fatalf("the error %v (%T) is neither ErrTooLarge, ErrDecode nor a *ValidationError", err, err)
			}
			if tooLarge != (len(data) > carddoc.MaxDocBytes) {
				t.Fatalf("ErrTooLarge = %t for an input of %d bytes", tooLarge, len(data))
			}
			if ve != nil && len(ve.Issues) == 0 {
				t.Fatalf("a *ValidationError has no issue")
			}
			return
		}
		if doc == nil {
			t.Fatalf("Decode returns a nil document and a nil error")
		}
		if err := carddoc.Validate(doc); err != nil {
			t.Fatalf("Validate of a decoded document = %v, want nil", err)
		}
		enc, err := doc.Encode()
		if err != nil {
			t.Fatalf("Encode of a decoded document fails: %v", err)
		}
		back, err := carddoc.Decode(enc)
		if err != nil || back == nil {
			t.Fatalf("Decode of the encoding fails: %v\n%s", err, enc)
		}
		if !back.Equal(doc) {
			t.Fatalf("the round trip is not Equal to the document\n%s", enc)
		}
		again, err := back.Encode()
		if err != nil || !bytes.Equal(enc, again) {
			t.Fatalf("the second encoding differs (%v)\nfirst:  %s\nsecond: %s", err, enc, again)
		}
		wantLines := 1 + len(doc.Layers)
		for _, l := range doc.Layers {
			wantLines += len(l.Nodes)
		}
		outline := doc.Outline()
		if got := len(lines(outline)); got != wantLines {
			t.Fatalf("the outline has %d lines, want %d\n%s", got, wantLines, outline)
		}
		if outline != back.Outline() {
			t.Fatalf("equal documents have different outlines")
		}
	})
}
