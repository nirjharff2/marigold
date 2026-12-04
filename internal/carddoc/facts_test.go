package carddoc_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"marigold/internal/carddoc"
)

// Fact values, in four scripts. They exist only here: every test below asserts
// that none of them reaches a formatted, logged or encoded output.
const (
	brideLatin   = "Anwesha Chattopadhyay"
	brideBangla  = "অন্বেষা চট্টোপাধ্যায়"
	groomDeva    = "आरव मल्होत्रा"
	hostNastaliq = "زینب فاطمہ"
	dateValue    = "14 February 2027"
	venueValue   = "Rajbari Bawali, Kolkata"
)

// markerFacts returns a fresh map of the marker values.
func markerFacts() map[carddoc.FactKey]string {
	return map[carddoc.FactKey]string{
		"bride":    brideLatin,
		"bride_bn": brideBangla,
		"groom":    groomDeva,
		"host":     hostNastaliq,
		"date":     dateValue,
		"venue":    venueValue,
	}
}

// refHash computes the hash of B49 without the package: SHA-256 over the keys
// in ascending byte order, each written as key, 0x1F, value, 0x1E.
func refHash(values map[string]string) string {
	keys := slices.Collect(maps.Keys(values))
	slices.SortFunc(keys, func(a, b string) int { return bytes.Compare([]byte(a), []byte(b)) })
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0x1F})
		h.Write([]byte(values[k]))
		h.Write([]byte{0x1E})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func plain(values map[carddoc.FactKey]string) map[string]string {
	out := make(map[string]string, len(values))
	for k, v := range values {
		out[string(k)] = v
	}
	return out
}

// checkNoFact asserts that out shows no value of facts, in clear, in
// hexadecimal, escaped or as a list of byte values, and no key.
func checkNoFact(t *testing.T, what, out string, facts map[carddoc.FactKey]string) {
	t.Helper()
	for k, v := range facts {
		if strings.Contains(out, string(k)) {
			t.Errorf("%s shows the fact key %q: %s", what, k, out)
		}
		if v == "" {
			continue
		}
		quoted := strconv.QuoteToASCII(v)
		byteList := strings.Trim(fmt.Sprint([]byte(v)), "[]")
		forms := map[string]string{
			"in clear":       v,
			"in hexadecimal": hex.EncodeToString([]byte(v)),
			"in upper hex":   strings.ToUpper(hex.EncodeToString([]byte(v))),
			"escaped":        quoted[1 : len(quoted)-1],
			"as byte values": byteList,
		}
		for form, text := range forms {
			if strings.Contains(out, text) {
				t.Errorf("%s shows the value of %q %s: %s", what, k, form, out)
			}
		}
	}
}

// TestHashFacts proves AC-04-6: HashFacts equals an independently computed
// SHA-256 of the documented encoding, does not depend on map order, changes
// with any byte of any key or value, and cannot be collided by moving a
// separator between key and value (B49, B50).
func TestHashFacts(t *testing.T) {
	t.Run("the constants of the specification", func(t *testing.T) {
		if got := carddoc.HashFacts(nil); got != emptyFactsHash {
			t.Errorf("HashFacts(nil) = %s, want %s", got, emptyFactsHash)
		}
		if got := carddoc.HashFacts(map[carddoc.FactKey]string{}); got != emptyFactsHash {
			t.Errorf("HashFacts of an empty map = %s, want %s", got, emptyFactsHash)
		}
		if got := carddoc.HashFacts(map[carddoc.FactKey]string{"a": "x", "b": "y"}); got != abFactsHash {
			t.Errorf("HashFacts(a=x, b=y) = %s, want %s", got, abFactsHash)
		}
		sum := sha256.Sum256([]byte{0x61, 0x1F, 0x78, 0x1E, 0x62, 0x1F, 0x79, 0x1E})
		if hex.EncodeToString(sum[:]) != abFactsHash {
			t.Fatalf("test error: the eight documented bytes do not hash to the documented constant")
		}
		empty := sha256.Sum256(nil)
		if hex.EncodeToString(empty[:]) != emptyFactsHash {
			t.Fatalf("test error: the empty input does not hash to the documented constant")
		}
	})

	t.Run("equals an independent SHA-256 of the documented bytes", func(t *testing.T) {
		cases := map[string]map[carddoc.FactKey]string{
			"one fact":                      {"bride": brideLatin},
			"the marker facts":              markerFacts(),
			"an empty value":                {"bride": "", "groom": groomDeva},
			"keys that sort by byte":        {"b": "1", "a": "2", "a_1": "3", "ab": "4", "a1": "5", "B": "6", "Z": "7"},
			"a key that is not well-formed": {"Not A Key": "v", "": "w", "ক": "x"},
			"values with spaces and lines":  {"venue": "  Rajbari Bawali \n Kolkata\t", "date": " 14 February 2027 "},
			"a long value":                  {"note": strings.Repeat(brideBangla+" ", 400)},
		}
		for name, values := range cases {
			got := carddoc.HashFacts(values)
			if want := refHash(plain(values)); got != want {
				t.Errorf("%s: HashFacts = %s, want %s", name, got, want)
			}
			if len(got) != 64 || strings.Trim(got, "0123456789abcdef") != "" {
				t.Errorf("%s: HashFacts = %q, want 64 lower-case hexadecimal digits", name, got)
			}
		}
	})

	t.Run("does not depend on the insertion order and leaves the map alone", func(t *testing.T) {
		source := markerFacts()
		want := refHash(plain(source))
		keys := slices.Sorted(maps.Keys(source))
		rng := rand.New(rand.NewPCG(14, 2))
		for i := range 100 {
			order := slices.Clone(keys)
			rng.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
			m := map[carddoc.FactKey]string{}
			for _, k := range order {
				m[k] = source[k]
			}
			if got := carddoc.HashFacts(m); got != want {
				t.Fatalf("round %d: HashFacts = %s with the insertion order %v, want %s", i, got, order, want)
			}
			if !maps.Equal(m, source) {
				t.Fatalf("round %d: HashFacts changed its argument", i)
			}
		}
	})

	t.Run("changes with every byte", func(t *testing.T) {
		base := map[carddoc.FactKey]string{"bride": brideBangla, "groom": groomDeva, "date": dateValue}
		pairs := []struct {
			name string
			a, b map[carddoc.FactKey]string
		}{
			{"the separator moved from key to value", map[carddoc.FactKey]string{"ab": "c"}, map[carddoc.FactKey]string{"a": "bc"}},
			{"a trailing space in a value", map[carddoc.FactKey]string{"a": "x"}, map[carddoc.FactKey]string{"a": "x "}},
			{"a leading space in a value", map[carddoc.FactKey]string{"a": "x"}, map[carddoc.FactKey]string{"a": " x"}},
			{"NFC against NFD", map[carddoc.FactKey]string{"a": "Renée"}, map[carddoc.FactKey]string{"a": "Renée"}},
			{"NFC against NFD of one letter", map[carddoc.FactKey]string{"a": "é"}, map[carddoc.FactKey]string{"a": "é"}},
			{"an empty value against no fact", map[carddoc.FactKey]string{"a": ""}, map[carddoc.FactKey]string{}},
			{"an empty value against nil", map[carddoc.FactKey]string{"a": ""}, nil},
			{"the case of a value", map[carddoc.FactKey]string{"a": "Anwesha"}, map[carddoc.FactKey]string{"a": "anwesha"}},
			{"the case of a key", map[carddoc.FactKey]string{"a": "x"}, map[carddoc.FactKey]string{"A": "x"}},
			{"one byte of a key", map[carddoc.FactKey]string{"bride": brideLatin}, map[carddoc.FactKey]string{"bridf": brideLatin}},
			{"one byte of a value", map[carddoc.FactKey]string{"date": "14 February 2027"}, map[carddoc.FactKey]string{"date": "15 February 2027"}},
			{"values swapped between keys", map[carddoc.FactKey]string{"a": "x", "b": "y"}, map[carddoc.FactKey]string{"a": "y", "b": "x"}},
			{"two facts against one joined fact", map[carddoc.FactKey]string{"a": "x", "b": "y"}, map[carddoc.FactKey]string{"a": "xby"}},
			{"a fact added", base, map[carddoc.FactKey]string{"bride": brideBangla, "groom": groomDeva, "date": dateValue, "venue": venueValue}},
			{"a fact removed", base, map[carddoc.FactKey]string{"bride": brideBangla, "groom": groomDeva}},
			{"a Bangla name and its Latin spelling", map[carddoc.FactKey]string{"bride": brideBangla}, map[carddoc.FactKey]string{"bride": brideLatin}},
			{"a zero-width joiner in a value", map[carddoc.FactKey]string{"bride": "র্য"}, map[carddoc.FactKey]string{"bride": "র‍্য"}},
		}
		for _, p := range pairs {
			ha, hb := carddoc.HashFacts(p.a), carddoc.HashFacts(p.b)
			if ha == hb {
				t.Errorf("%s: both maps hash to %s", p.name, ha)
			}
			if ha != refHash(plain(p.a)) || hb != refHash(plain(p.b)) {
				t.Errorf("%s: the hashes %s and %s are not those of the documented encoding", p.name, ha, hb)
			}
		}
	})
}

// TestParseFactRef proves AC-04-8: a well-formed reference gives its key, every
// other string gives an empty key and ErrFactRef without repeating the input,
// and Ref is the inverse for well-formed keys (B47, B48).
func TestParseFactRef(t *testing.T) {
	if carddoc.FactPrefix != "fact:" || carddoc.CopyPrefix != "copy." || carddoc.AssetPrefix != "asset:" {
		t.Fatalf("the prefixes are %q, %q and %q", carddoc.FactPrefix, carddoc.CopyPrefix, carddoc.AssetPrefix)
	}

	accepted := []struct {
		ref string
		key carddoc.FactKey
	}{
		{"fact:bride", "bride"},
		{"fact:a", "a"},
		{"fact:venue_2", "venue_2"},
		{"fact:a_b_c9", "a_b_c9"},
		{"fact:groom", "groom"},
		{"fact:date", "date"},
		{"fact:x9", "x9"},
		{"fact:a__", "a__"},
		{"fact:fact", "fact"},
		{"fact:" + strings.Repeat("k", 5000), carddoc.FactKey(strings.Repeat("k", 5000))},
	}
	for _, tc := range accepted {
		t.Run("accepts "+tc.ref[:min(len(tc.ref), 24)], func(t *testing.T) {
			key, err := carddoc.ParseFactRef(tc.ref)
			if err != nil {
				t.Fatalf("ParseFactRef fails: %v", err)
			}
			if key != tc.key {
				t.Errorf("ParseFactRef = %q, want %q", key, tc.key)
			}
			if got := tc.key.Ref(); got != tc.ref {
				t.Errorf("Ref() = %q, want %q", got, tc.ref)
			}
			if back, err := carddoc.ParseFactRef(key.Ref()); err != nil || back != key {
				t.Errorf("ParseFactRef(k.Ref()) = %q, %v; want %q", back, err, key)
			}
		})
	}

	rejected := []struct{ name, ref string }{
		{"empty", ""},
		{"missing prefix", "bride"},
		{"empty key", "fact:"},
		{"upper-case letter in the key", "fact:Bride"},
		{"upper-case letter inside the key", "fact:brIde"},
		{"upper-case prefix", "Fact:bride"},
		{"prefix all in upper case", "FACT:bride"},
		{"leading digit", "fact:9lives"},
		{"leading underscore", "fact:_bride"},
		{"space after the prefix", "fact: bride"},
		{"trailing space", "fact:bride "},
		{"leading space", " fact:bride"},
		{"space inside the key", "fact:bride name"},
		{"tab", "fact:bride\t"},
		{"line break", "fact:bride\n"},
		{"NUL byte", "fact:bride\x00"},
		{"hyphen", "fact:bride-name"},
		{"dot", "fact:bride.name"},
		{"exclamation mark", "fact:bride!"},
		{"slash", "fact:bride/name"},
		{"colon in the key", "fact:bride:name"},
		{"doubled prefix", "fact:fact:bride"},
		{"dot instead of the colon", "fact.bride"},
		{"slot syntax", "{{fact.bride}}"},
		{"copy reference", "copy.invocation"},
		{"asset reference", "asset:alpona-frame-07"},
		{"prefix without its colon", "factbride"},
		{"non-ASCII Latin letter", "fact:brïde"},
		{"Bangla key", "fact:কনে"},
		{"Devanagari key", "fact:वधू"},
		{"Arabic-script key", "fact:دلہن"},
		{"full-width colon", "fact：bride"},
		{"invalid UTF-8", "fact:bride\xff"},
		{"a value instead of a reference", brideLatin},
	}
	for _, tc := range rejected {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			key, err := carddoc.ParseFactRef(tc.ref)
			if !errors.Is(err, carddoc.ErrFactRef) {
				t.Fatalf("ParseFactRef(%q) = %q, %v; want ErrFactRef", tc.ref, key, err)
			}
			if key != "" {
				t.Errorf("ParseFactRef(%q) returns the key %q with the error", tc.ref, key)
			}
			if tc.ref != "" && strings.Contains(err.Error(), tc.ref) {
				t.Errorf("the error text repeats the input %q: %q", tc.ref, err)
			}
		})
	}

	t.Run("Ref does not validate", func(t *testing.T) {
		for key, want := range map[carddoc.FactKey]string{
			"":          "fact:",
			"Not A Key": "fact:Not A Key",
			"9":         "fact:9",
			"কনে":       "fact:কনে",
		} {
			if got := key.Ref(); got != want {
				t.Errorf("FactKey(%q).Ref() = %q, want %q", key, got, want)
			}
			if got := key.Ref(); got != carddoc.FactPrefix+string(key) {
				t.Errorf("FactKey(%q).Ref() = %q, want the prefix and the key", key, got)
			}
		}
	})

	t.Run("the required keys are well-formed references", func(t *testing.T) {
		want := []carddoc.FactKey{"bride", "groom", "date", "venue"}
		if !slices.Equal(carddoc.RequiredFacts, want) {
			t.Fatalf("RequiredFacts = %v, want %v", carddoc.RequiredFacts, want)
		}
		for _, k := range carddoc.RequiredFacts {
			if back, err := carddoc.ParseFactRef(k.Ref()); err != nil || back != k {
				t.Errorf("ParseFactRef(%q) = %q, %v; want %q", k.Ref(), back, err, k)
			}
		}
	})
}

// TestFactValues proves AC-04-13: Value, Keys (sorted and detached), SHA256
// equal to HashFacts, Ref, Missing in the order of RequiredFacts with an empty
// value counted as missing; the argument map is copied; the zero value is the
// empty set (B51–B53, B57).
func TestFactValues(t *testing.T) {
	t.Run("Value returns each value byte for byte", func(t *testing.T) {
		src := markerFacts()
		src["empty"] = ""
		src["padded"] = "  two spaces  "
		src["nfd"] = "Renée"
		fv := carddoc.NewFactValues(src)
		for k, want := range src {
			got, ok := fv.Value(k)
			if !ok || got != want {
				t.Errorf("Value(%q) = %q, %t; want %q, true", k, got, ok, want)
			}
		}
		for _, k := range []carddoc.FactKey{"", "nosuch", "Bride", "bride ", "fact:bride"} {
			if got, ok := fv.Value(k); ok || got != "" {
				t.Errorf("Value(%q) = %q, %t; want \"\", false", k, got, ok)
			}
		}
	})

	t.Run("keys are kept as given, without validation", func(t *testing.T) {
		src := map[carddoc.FactKey]string{"Not A Key": "v1", "": "v2", "কনে": "v3", "bride": "v4"}
		fv := carddoc.NewFactValues(src)
		for k, want := range src {
			if got, ok := fv.Value(k); !ok || got != want {
				t.Errorf("Value(%q) = %q, %t; want %q, true", k, got, ok, want)
			}
		}
		if got, want := fv.Keys(), []carddoc.FactKey{"", "Not A Key", "bride", "কনে"}; !slices.Equal(got, want) {
			t.Errorf("Keys() = %q, want %q", got, want)
		}
		if got, want := fv.SHA256(), refHash(plain(src)); got != want {
			t.Errorf("SHA256() = %s, want %s", got, want)
		}
	})

	t.Run("Keys is sorted by byte and detached", func(t *testing.T) {
		fv := carddoc.NewFactValues(map[carddoc.FactKey]string{"b": "1", "a": "2", "a_1": "3", "ab": "4", "a1": "5", "B": "6"})
		want := []carddoc.FactKey{"B", "a", "a1", "a_1", "ab", "b"}
		got := fv.Keys()
		if !slices.Equal(got, want) {
			t.Fatalf("Keys() = %q, want %q", got, want)
		}
		got[0], got[5] = "changed", "changed"
		slices.Reverse(got)
		if again := fv.Keys(); !slices.Equal(again, want) {
			t.Errorf("changing the returned slice changed Keys(): %q", again)
		}
		if _, ok := fv.Value("changed"); ok {
			t.Errorf("changing the returned slice added a key")
		}
		if got := fv.Ref().Keys; !slices.Equal(got, want) {
			t.Errorf("Ref().Keys = %q, want %q", got, want)
		}
	})

	t.Run("the argument map is copied", func(t *testing.T) {
		src := markerFacts()
		fv := carddoc.NewFactValues(src)
		wantKeys := slices.Sorted(maps.Keys(src))
		wantHash := refHash(plain(src))

		src["bride"] = "someone else"
		src["added"] = "later"
		delete(src, "venue")

		if got, ok := fv.Value("bride"); !ok || got != brideLatin {
			t.Errorf("Value(bride) = %q, %t after the argument changed; want %q", got, ok, brideLatin)
		}
		if got, ok := fv.Value("venue"); !ok || got != venueValue {
			t.Errorf("Value(venue) = %q, %t after the argument lost the key; want %q", got, ok, venueValue)
		}
		if _, ok := fv.Value("added"); ok {
			t.Errorf("a key added to the argument afterwards is present")
		}
		if got := fv.Keys(); !slices.Equal(got, wantKeys) {
			t.Errorf("Keys() = %q, want %q", got, wantKeys)
		}
		if got := fv.SHA256(); got != wantHash {
			t.Errorf("SHA256() = %s after the argument changed, want %s", got, wantHash)
		}
	})

	t.Run("SHA256 and Ref", func(t *testing.T) {
		for name, src := range map[string]map[carddoc.FactKey]string{
			"a and b":       {"a": "x", "b": "y"},
			"marker facts":  markerFacts(),
			"empty value":   {"bride": ""},
			"nil":           nil,
			"empty non-nil": {},
		} {
			fv := carddoc.NewFactValues(src)
			wantHash := refHash(plain(src))
			if got := fv.SHA256(); got != wantHash || got != carddoc.HashFacts(src) {
				t.Errorf("%s: SHA256() = %s, want %s", name, got, wantHash)
			}
			ref := fv.Ref()
			if ref.SHA256 != wantHash {
				t.Errorf("%s: Ref().SHA256 = %s, want %s", name, ref.SHA256, wantHash)
			}
			if wantKeys := slices.Sorted(maps.Keys(src)); !slices.Equal(ref.Keys, wantKeys) {
				t.Errorf("%s: Ref().Keys = %q, want %q", name, ref.Keys, wantKeys)
			}
		}
		if got := carddoc.NewFactValues(map[carddoc.FactKey]string{"a": "x", "b": "y"}).SHA256(); got != abFactsHash {
			t.Errorf("SHA256() of a=x, b=y is %s, want %s", got, abFactsHash)
		}
	})

	t.Run("a FactsRef encodes keys and hash only", func(t *testing.T) {
		ref := carddoc.NewFactValues(map[carddoc.FactKey]string{"b": "y", "a": "x"}).Ref()
		got, err := json.Marshal(ref)
		if err != nil {
			t.Fatalf("Marshal of a FactsRef fails: %v", err)
		}
		if want := `{"keys":["a","b"],"sha256":"` + abFactsHash + `"}`; string(got) != want {
			t.Errorf("the JSON of the FactsRef is %s, want %s", got, want)
		}

		empty, err := json.Marshal(carddoc.FactValues{}.Ref())
		if err != nil {
			t.Fatalf("Marshal of the empty FactsRef fails: %v", err)
		}
		if want := `{"keys":[],"sha256":"` + emptyFactsHash + `"}`; string(empty) != want {
			t.Errorf("the JSON of the empty FactsRef is %s, want %s", empty, want)
		}

		facts := markerFacts()
		fv := carddoc.NewFactValues(facts)
		enc, err := json.Marshal(fv.Ref())
		if err != nil {
			t.Fatalf("Marshal of a FactsRef fails: %v", err)
		}
		for k, v := range facts {
			if bytes.Contains(enc, []byte(v)) {
				t.Errorf("the JSON of the FactsRef shows the value of %q: %s", k, enc)
			}
		}
		if !bytes.Contains(enc, []byte(fv.SHA256())) {
			t.Errorf("the JSON of the FactsRef does not carry the hash: %s", enc)
		}
		var back carddoc.FactsRef
		if err := json.Unmarshal(enc, &back); err != nil {
			t.Fatalf("Unmarshal of a FactsRef fails: %v", err)
		}
		if back.SHA256 != fv.SHA256() || !slices.Equal(back.Keys, fv.Keys()) {
			t.Errorf("the FactsRef read back is %+v", back)
		}
		for _, text := range []string{fmt.Sprintf("%v", fv.Ref()), fmt.Sprintf("%+v", fv.Ref()), fmt.Sprintf("%#v", fv.Ref())} {
			for k, v := range facts {
				if strings.Contains(text, v) {
					t.Errorf("a formatted FactsRef shows the value of %q: %s", k, text)
				}
			}
		}
	})

	t.Run("Missing", func(t *testing.T) {
		all := func(change func(m map[carddoc.FactKey]string)) map[carddoc.FactKey]string {
			m := map[carddoc.FactKey]string{"bride": brideBangla, "groom": groomDeva, "date": dateValue, "venue": venueValue}
			if change != nil {
				change(m)
			}
			return m
		}
		cases := []struct {
			name string
			src  map[carddoc.FactKey]string
			want []carddoc.FactKey
		}{
			{"all present", all(nil), nil},
			{"all present with other facts", all(func(m map[carddoc.FactKey]string) { m["host"] = hostNastaliq; m["rsvp"] = "" }), nil},
			{"one absent", all(func(m map[carddoc.FactKey]string) { delete(m, "date") }), []carddoc.FactKey{"date"}},
			{"one empty", all(func(m map[carddoc.FactKey]string) { m["groom"] = "" }), []carddoc.FactKey{"groom"}},
			{"a value of spaces only is present", all(func(m map[carddoc.FactKey]string) { m["venue"] = "   " }), nil},
			{"the first and the last, in the order of RequiredFacts",
				all(func(m map[carddoc.FactKey]string) { delete(m, "venue"); m["bride"] = "" }),
				[]carddoc.FactKey{"bride", "venue"}},
			{"the two in the middle",
				all(func(m map[carddoc.FactKey]string) { m["date"] = ""; delete(m, "groom") }),
				[]carddoc.FactKey{"groom", "date"}},
			{"a key in another case does not count",
				all(func(m map[carddoc.FactKey]string) { delete(m, "bride"); m["Bride"] = brideLatin }),
				[]carddoc.FactKey{"bride"}},
			{"only facts that are not required", map[carddoc.FactKey]string{"host": hostNastaliq},
				[]carddoc.FactKey{"bride", "groom", "date", "venue"}},
			{"nil map", nil, []carddoc.FactKey{"bride", "groom", "date", "venue"}},
			{"all four empty", map[carddoc.FactKey]string{"bride": "", "groom": "", "date": "", "venue": ""},
				[]carddoc.FactKey{"bride", "groom", "date", "venue"}},
		}
		for _, tc := range cases {
			got := carddoc.NewFactValues(tc.src).Missing()
			if len(got) != len(tc.want) || !slices.Equal(got, tc.want) && len(tc.want) != 0 {
				t.Errorf("%s: Missing() = %q, want %q", tc.name, got, tc.want)
			}
		}
		if want := []carddoc.FactKey{"bride", "groom", "date", "venue"}; !slices.Equal(carddoc.RequiredFacts, want) {
			t.Errorf("RequiredFacts = %q, want %q", carddoc.RequiredFacts, want)
		}
	})

	t.Run("the zero value is the empty set", func(t *testing.T) {
		var zero carddoc.FactValues
		sets := map[string]carddoc.FactValues{
			"the zero value":           zero,
			"NewFactValues(nil)":       carddoc.NewFactValues(nil),
			"NewFactValues(empty map)": carddoc.NewFactValues(map[carddoc.FactKey]string{}),
		}
		for name, fv := range sets {
			if got := fv.Keys(); len(got) != 0 {
				t.Errorf("%s: Keys() = %q, want none", name, got)
			}
			if got, ok := fv.Value("bride"); ok || got != "" {
				t.Errorf("%s: Value(bride) = %q, %t; want \"\", false", name, got, ok)
			}
			if got := fv.SHA256(); got != emptyFactsHash {
				t.Errorf("%s: SHA256() = %s, want %s", name, got, emptyFactsHash)
			}
			if ref := fv.Ref(); len(ref.Keys) != 0 || ref.SHA256 != emptyFactsHash {
				t.Errorf("%s: Ref() = %+v, want no key and the hash of the empty input", name, ref)
			}
			if got := fv.Missing(); !slices.Equal(got, []carddoc.FactKey{"bride", "groom", "date", "venue"}) {
				t.Errorf("%s: Missing() = %q, want the four required keys", name, got)
			}
			if got, want := fv.String(), "FactValues(sha256="+emptyFactsHash+")"; got != want {
				t.Errorf("%s: String() = %q, want %q", name, got, want)
			}
			if got, want := fmt.Sprintf("%v|%+v|%#v", fv, fv, fv), strings.Repeat("|FactValues(sha256="+emptyFactsHash+")", 3)[1:]; got != want {
				t.Errorf("%s: formatted as %q, want %q", name, got, want)
			}
		}
	})

	t.Run("safe for concurrent use", func(t *testing.T) {
		src := markerFacts()
		fv := carddoc.NewFactValues(src)
		wantHash := refHash(plain(src))
		wantKeys := slices.Sorted(maps.Keys(src))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				<-start
				for range 50 {
					if got := fv.SHA256(); got != wantHash {
						t.Errorf("SHA256() = %s, want %s", got, wantHash)
					}
					keys := fv.Keys()
					if !slices.Equal(keys, wantKeys) {
						t.Errorf("Keys() = %q, want %q", keys, wantKeys)
					}
					if len(keys) > 0 {
						keys[0] = "scribble"
					}
					if got, ok := fv.Value("groom"); !ok || got != groomDeva {
						t.Errorf("Value(groom) = %t", ok)
					}
					if got := fv.Missing(); len(got) != 0 {
						t.Errorf("Missing() = %q, want none", got)
					}
					_ = fv.Ref()
					_ = fv.String()
					_ = fv.LogValue()
				}
			})
		}
		close(start)
		wg.Wait()
	})
}

// TestFactValuesNeverPrint proves AC-04-7: fmt with every verb, slog through
// the text and the JSON handler, and JSON encoding never produce a fact value
// or a key; formatting gives exactly FactValues(sha256=<hash>) and JSON
// encoding fails with ErrFactValuesJSON (B54, B55).
func TestFactValuesNeverPrint(t *testing.T) {
	facts := markerFacts()
	fv := carddoc.NewFactValues(facts)
	hash := refHash(plain(facts))
	want := "FactValues(sha256=" + hash + ")"

	t.Run("String and GoString", func(t *testing.T) {
		if got := fv.SHA256(); got != hash {
			t.Fatalf("SHA256() = %s, want %s", got, hash)
		}
		if got := fv.String(); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
		if got := fv.GoString(); got != want {
			t.Errorf("GoString() = %q, want %q", got, want)
		}
		var _ fmt.Stringer = fv
		var _ fmt.GoStringer = fv
		var _ fmt.Formatter = fv
		var _ slog.LogValuer = fv
	})

	t.Run("fmt verbs", func(t *testing.T) {
		verbs := []string{
			"%v", "%+v", "%#v", "%s", "%q", "%x", "%d",
			"%X", "%+q", "%#q", "%#x", "% x", "%c", "%U", "%t", "%e", "%b", "%o",
			"%10v", "%-100v", "%100s", "%.3s", "%.0v", "%+.2q", "%080d", "% 5d", "%#100.3x", "%z",
		}
		for _, verb := range verbs {
			if got := fmt.Sprintf(verb, fv); got != want {
				t.Errorf("Sprintf(%q, value) = %q, want %q", verb, got, want)
			}
			if got := fmt.Sprintf(verb, &fv); got != want {
				t.Errorf("Sprintf(%q, pointer) = %q, want %q", verb, got, want)
			}
			checkNoFact(t, "Sprintf("+verb+", value)", fmt.Sprintf(verb, fv), facts)
			checkNoFact(t, "Sprintf("+verb+", pointer)", fmt.Sprintf(verb, &fv), facts)
		}
	})

	t.Run("fmt of a value that contains it", func(t *testing.T) {
		type exported struct {
			Card  string
			Facts carddoc.FactValues
		}
		type exportedPtr struct{ Facts *carddoc.FactValues }
		wrapped := []any{
			exported{"c1", fv},
			&exported{"c1", fv},
			exportedPtr{&fv},
			[]carddoc.FactValues{fv, fv},
			[1]carddoc.FactValues{fv},
			map[string]carddoc.FactValues{"k": fv},
			[]any{fv, &fv},
			struct{ Any any }{fv},
		}
		for _, w := range wrapped {
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
				checkNoFact(t, fmt.Sprintf("Sprintf(%s, %T)", verb, w), fmt.Sprintf(verb, w), facts)
			}
		}
		for name, got := range map[string]string{
			"Sprint":         fmt.Sprint(fv),
			"Sprintln":       strings.TrimSuffix(fmt.Sprintln(fv), "\n"),
			"Sprint of ptr":  fmt.Sprint(&fv),
			"Errorf":         strings.TrimPrefix(fmt.Errorf("lock: %v", fv).Error(), "lock: "),
			"Errorf %w-free": strings.TrimPrefix(fmt.Errorf("lock: %s", &fv).Error(), "lock: "),
		} {
			if got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
	})

	t.Run("slog", func(t *testing.T) {
		if got := fv.LogValue(); got.Kind() != slog.KindString || got.String() != want {
			t.Errorf("LogValue() = %v (%v), want the string %q", got, got.Kind(), want)
		}
		type exported struct{ Facts carddoc.FactValues }
		handlers := map[string]func(*bytes.Buffer) slog.Handler{
			"text": func(b *bytes.Buffer) slog.Handler {
				return slog.NewTextHandler(b, &slog.HandlerOptions{Level: slog.LevelDebug, AddSource: false})
			},
			"json": func(b *bytes.Buffer) slog.Handler {
				return slog.NewJSONHandler(b, &slog.HandlerOptions{Level: slog.LevelDebug, AddSource: false})
			},
		}
		for name, newHandler := range handlers {
			var buf bytes.Buffer
			logger := slog.New(newHandler(&buf))

			logger.Info("locked", slog.Any("facts", fv))
			line := buf.String()
			checkNoFact(t, "the "+name+" handler", line, facts)
			if !strings.Contains(line, want) {
				t.Errorf("the %s handler does not log %q: %s", name, want, line)
			}

			buf.Reset()
			logger.Info("locked", slog.Any("facts", &fv))
			line = buf.String()
			checkNoFact(t, "the "+name+" handler given a pointer", line, facts)
			if !strings.Contains(line, hash) {
				t.Errorf("the %s handler given a pointer does not log the hash: %s", name, line)
			}

			buf.Reset()
			logger.With("held", fv).WithGroup("run").Warn("locked",
				"facts", fv,
				slog.Group("inner", slog.Any("facts", fv)),
				slog.Any("wrapped", exported{fv}),
				slog.Any("list", []carddoc.FactValues{fv}),
				slog.Any("err", fmt.Errorf("lock %v", fv)),
				slog.String("text", fv.String()),
			)
			line = buf.String()
			checkNoFact(t, "the "+name+" handler with groups and wrappers", line, facts)
			if !strings.Contains(line, hash) {
				t.Errorf("the %s handler with groups does not log the hash: %s", name, line)
			}
		}
	})

	t.Run("JSON encoding fails", func(t *testing.T) {
		type exported struct {
			Card  string             `json:"card"`
			Facts carddoc.FactValues `json:"facts"`
		}
		type exportedPtr struct {
			Facts *carddoc.FactValues `json:"facts"`
		}
		got, err := fv.MarshalJSON()
		if !errors.Is(err, carddoc.ErrFactValuesJSON) {
			t.Errorf("MarshalJSON() = %q, %v; want ErrFactValuesJSON", got, err)
		}
		if got != nil {
			t.Errorf("MarshalJSON() returns %d bytes, want nil", len(got))
		}
		var _ interface{ MarshalJSON() ([]byte, error) } = fv

		values := map[string]any{
			"the value":                    fv,
			"a pointer":                    &fv,
			"a struct":                     exported{"c1", fv},
			"a pointer to a struct":        &exported{"c1", fv},
			"a struct holding a pointer":   exportedPtr{&fv},
			"a slice":                      []carddoc.FactValues{fv},
			"an array":                     [2]carddoc.FactValues{fv, fv},
			"a map":                        map[string]carddoc.FactValues{"facts": fv},
			"a slice of any":               []any{"c1", fv},
			"a map of any":                 map[string]any{"facts": &fv},
			"the zero value":               carddoc.FactValues{},
			"the empty set":                carddoc.NewFactValues(nil),
			"a slice holding the zero set": []carddoc.FactValues{{}},
		}
		for name, v := range values {
			enc, err := json.Marshal(v)
			if err == nil {
				t.Errorf("%s: Marshal succeeds with %s, want ErrFactValuesJSON", name, enc)
				continue
			}
			if !errors.Is(err, carddoc.ErrFactValuesJSON) {
				t.Errorf("%s: Marshal fails with %v, want an error that is ErrFactValuesJSON", name, err)
			}
			checkNoFact(t, name+": the bytes of Marshal", string(enc), facts)
			checkNoFact(t, name+": the error of Marshal", err.Error(), facts)

			var buf bytes.Buffer
			if err := json.MarshalWrite(&buf, v, json.Deterministic(true)); !errors.Is(err, carddoc.ErrFactValuesJSON) {
				t.Errorf("%s: MarshalWrite fails with %v, want ErrFactValuesJSON", name, err)
			}
			checkNoFact(t, name+": the bytes of MarshalWrite", buf.String(), facts)
		}
	})
}

// holder keeps a FactValues where fmt cannot call its methods: in an
// unexported field of a struct of another package.
type holder struct {
	card string
	v    carddoc.FactValues
}

// nested keeps a holder one level deeper, by value and behind a pointer.
type nested struct {
	inner holder
	ptr   *holder
	list  []holder
	byKey map[string]holder
}

// TestFactValuesHiddenInUnexportedField proves AC-04-12: a FactValues in an
// unexported field of a struct, formatted with %v, %+v and %#v, shows no fact
// value, although fmt prints there what reflection sees (B56).
func TestFactValuesHiddenInUnexportedField(t *testing.T) {
	facts := markerFacts()
	fv := carddoc.NewFactValues(facts)
	h := holder{card: "c1", v: fv}
	values := map[string]any{
		"holder":               h,
		"pointer to holder":    &h,
		"nested holder":        nested{inner: h, ptr: &h, list: []holder{h}, byKey: map[string]holder{"k": h}},
		"pointer to nested":    &nested{inner: h, ptr: &h, list: []holder{h}, byKey: map[string]holder{"k": h}},
		"slice of holders":     []holder{h, h},
		"array of holders":     [1]holder{h},
		"map of holders":       map[string]holder{"k": h},
		"anonymous struct":     struct{ v carddoc.FactValues }{fv},
		"anonymous with a ptr": struct{ v *carddoc.FactValues }{&fv},
		"interface field":      struct{ v any }{fv},
	}
	for name, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v"} {
			out := fmt.Sprintf(verb, v)
			if out == "" {
				t.Errorf("Sprintf(%s, %s) is empty", verb, name)
			}
			// Only the values are promised hidden here: a key is not a value,
			// and the name of the field is the test's own.
			for k, value := range facts {
				quoted := strconv.QuoteToASCII(value)
				for form, text := range map[string]string{
					"in clear":       value,
					"in hexadecimal": hex.EncodeToString([]byte(value)),
					"escaped":        quoted[1 : len(quoted)-1],
					"as byte values": strings.Trim(fmt.Sprint([]byte(value)), "[]"),
				} {
					if strings.Contains(out, text) {
						t.Errorf("Sprintf(%s, %s) shows the value of %q %s: %s", verb, name, k, form, out)
					}
				}
			}
		}
	}

	t.Run("the zero value in an unexported field formats without panic", func(t *testing.T) {
		out := fmt.Sprintf("%v %+v %#v", holder{}, &holder{}, nested{})
		if out == "" {
			t.Errorf("the formatted text is empty")
		}
	})
}
