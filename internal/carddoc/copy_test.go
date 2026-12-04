package carddoc_test

import (
	"slices"
	"strings"
	"testing"

	"marigold/internal/carddoc"
)

// slotCases are copy texts with the keys of their well-formed slots and
// whether they hold a malformed occurrence (B17, B18).
var slotCases = []struct {
	name      string
	text      string
	want      []carddoc.FactKey
	malformed bool
}{
	// The examples of the specification.
	{"two slots", "{{fact.bride}} & {{fact.groom}}", []carddoc.FactKey{"bride", "groom"}, false},
	{"one key twice", "{{fact.date}} {{fact.date}}", []carddoc.FactKey{"date", "date"}, false},
	{"spaces inside the braces", "{{ fact.bride }}", nil, true},
	{"upper-case key", "{{fact.Bride}}", nil, true},
	{"empty key", "{{fact.}}", nil, true},
	{"no fact prefix", "{{bride}}", nil, true},
	{"a copy reference in braces", "{{copy.invocation}}", nil, true},
	{"never closed", "{{fact.bride", nil, true},
	{"three opening braces", "{{{fact.bride}}", nil, true},
	{"three closing braces", "{{fact.bride}}}", []carddoc.FactKey{"bride"}, false},

	// No slot at all.
	{"empty text", "", nil, false},
	{"plain wording", "With the blessings of our elders", nil, false},
	{"wording in Bangla", "শুভ বিবাহ", nil, false},
	{"single braces are ordinary text", "{fact.bride} and { fact.groom }", nil, false},
	{"separated braces are ordinary text", "{ {fact.bride} }", nil, false},
	{"a closing pair that closes nothing", "at seven }} sharp", nil, false},
	{"a closing pair before a slot", "}} {{fact.groom}}", []carddoc.FactKey{"groom"}, false},
	{"a closing pair after a slot", "{{fact.groom}} }}", []carddoc.FactKey{"groom"}, false},

	// Well-formed keys.
	{"the sample invitation line", inviteText, []carddoc.FactKey{"bride", "groom"}, false},
	{"keys with digits and underscores", "{{fact.venue_2}}{{fact.a_b_c9}}", []carddoc.FactKey{"venue_2", "a_b_c9"}, false},
	{"a key of one letter", "{{fact.a}}", []carddoc.FactKey{"a"}, false},
	{"a key that is not required", "RSVP {{fact.rsvp_phone}}", []carddoc.FactKey{"rsvp_phone"}, false},
	{"slots in order of appearance, not of the alphabet",
		"{{fact.venue}}, {{fact.date}}: {{fact.groom}} and {{fact.bride}}",
		[]carddoc.FactKey{"venue", "date", "groom", "bride"}, false},
	{"slots in Bangla wording", "{{fact.bride}} ও {{fact.groom}} এর শুভ বিবাহ", []carddoc.FactKey{"bride", "groom"}, false},
	{"slots across lines", "{{fact.bride}}\n&\n{{fact.groom}}", []carddoc.FactKey{"bride", "groom"}, false},
	{"a slot inside single braces", "{ {{fact.date}} }", []carddoc.FactKey{"date"}, false},
	{"the same key three times", "{{fact.a}}{{fact.a}}{{fact.a}}", []carddoc.FactKey{"a", "a", "a"}, false},

	// Malformed occurrences are skipped and scanning continues after their }}.
	{"malformed, then well-formed", "{{bad}} then {{fact.venue}}", []carddoc.FactKey{"venue"}, true},
	{"well-formed, then malformed", "{{fact.venue}} then {{Fact.date}}", []carddoc.FactKey{"venue"}, true},
	{"well-formed between two malformed", "{{x}}{{fact.date}}{{y}}", []carddoc.FactKey{"date"}, true},
	{"well-formed, then never closed", "{{fact.venue}} then {{fact.bride", []carddoc.FactKey{"venue"}, true},
	{"an unclosed slot swallows the next opening", "{{fact.a{{fact.b}}", nil, true},
	{"four opening and four closing braces", "{{{{fact.bride}}}}", nil, true},
	{"empty braces", "{{}}", nil, true},
	{"an opening pair alone", "{{", nil, true},
	{"an opening pair at the end", "see you there {{", nil, true},
	{"leading underscore", "{{fact._x}}", nil, true},
	{"leading digit", "{{fact.9a}}", nil, true},
	{"a space before the closing braces", "{{fact.bride }}", nil, true},
	{"a space after the opening braces", "{{ fact.bride}}", nil, true},
	{"a hyphen in the key", "{{fact.bride-name}}", nil, true},
	{"a dot in the key", "{{fact.bride.name}}", nil, true},
	{"a colon instead of the dot", "{{fact:bride}}", nil, true},
	{"a non-ASCII letter in the key", "{{fact.brïde}}", nil, true},
	{"a Bangla key", "{{fact.কনে}}", nil, true},
	{"an upper-case prefix", "{{FACT.bride}}", nil, true},
	{"a line break in the braces", "{{fact.bride\n}}", nil, true},
}

// TestCopySlots proves AC-04-11: Slots returns the keys of the well-formed
// {{fact.<key>}} slots in order of appearance, one per occurrence, and Validate
// reports copy.slot once for a block with a malformed occurrence, whether or
// not a node references it (B17, B18, B60).
func TestCopySlots(t *testing.T) {
	for _, tc := range slotCases {
		t.Run(tc.name, func(t *testing.T) {
			block := carddoc.CopyBlock{Text: tc.text, Lang: "en", Approved: true}
			got := block.Slots()
			if len(got) != len(tc.want) || (len(tc.want) != 0 && !slices.Equal(got, tc.want)) {
				t.Errorf("Slots() of %q = %q, want %q", tc.text, got, tc.want)
			}
			if again := block.Slots(); !slices.Equal(again, got) {
				t.Errorf("two calls of Slots() differ: %q and %q", got, again)
			}
			if block.Text != tc.text {
				t.Errorf("Slots() changed the text")
			}
			for _, k := range got {
				if back, err := carddoc.ParseFactRef(k.Ref()); err != nil || back != k {
					t.Errorf("Slots() returns %q, which is not a well-formed key", k)
				}
			}
			// The other members of the block do not matter.
			if other := (carddoc.CopyBlock{Text: tc.text}).Slots(); !slices.Equal(other, got) {
				t.Errorf("Slots() depends on lang or approved: %q and %q", got, other)
			}

			var want []pair
			if tc.malformed {
				want = []pair{{carddoc.CodeCopySlot, "/copy/probe/text"}}
			}

			// A block no node references.
			d := validDoc()
			d.Copy["probe"] = carddoc.CopyBlock{Text: tc.text}
			checkIssues(t, carddoc.Validate(d), want, nil)

			// The same block, approved and shown by a text node.
			d = validDoc()
			d.Copy["probe"] = carddoc.CopyBlock{Text: tc.text, Lang: "en", Approved: true}
			nd(d, 1, 0).Copy = "copy.probe"
			checkIssues(t, carddoc.Validate(d), want, nil)
			if !tc.malformed {
				checkRoundTrip(t, d)
			}
		})
	}

	t.Run("one issue per block, for each block", func(t *testing.T) {
		d := validDoc()
		d.Copy["one"] = carddoc.CopyBlock{Text: "{{bride}} {{groom}} {{fact.}} {{"}
		d.Copy["two"] = carddoc.CopyBlock{Text: "{{ fact.date }}", Lang: "en", Approved: true}
		d.Copy["three"] = carddoc.CopyBlock{Text: "{{fact.date}}", Lang: "en", Approved: true}
		checkIssues(t, carddoc.Validate(d), []pair{
			{carddoc.CodeCopySlot, "/copy/one/text"},
			{carddoc.CodeCopySlot, "/copy/two/text"},
		}, nil)
	})

	t.Run("Slots of a long text", func(t *testing.T) {
		text := strings.Repeat("{{fact.bride}} {{oops}} }} { ", 2000)
		got := carddoc.CopyBlock{Text: text}.Slots()
		if len(got) != 2000 {
			t.Fatalf("Slots() returns %d keys, want 2000", len(got))
		}
		for _, k := range got {
			if k != "bride" {
				t.Fatalf("Slots() returns the key %q, want bride", k)
			}
		}
	})
}

// FuzzCopySlots proves AC-04-11 for arbitrary text: Slots never panics (B18),
// every key it returns is well-formed and written as a slot in the text, and
// it returns no more keys than the text has opening braces.
func FuzzCopySlots(f *testing.F) {
	for _, tc := range slotCases {
		f.Add(tc.text)
	}
	f.Add("{{fact.\xff}}")
	f.Add("}}{{}}{{")
	f.Fuzz(func(t *testing.T, text string) {
		got := carddoc.CopyBlock{Text: text}.Slots()
		if len(got) > strings.Count(text, "{{") {
			t.Fatalf("Slots() returns %d keys for a text with %d opening pairs", len(got), strings.Count(text, "{{"))
		}
		rest := text
		for _, k := range got {
			if back, err := carddoc.ParseFactRef(k.Ref()); err != nil || back != k {
				t.Fatalf("Slots() returns %q, which is not a well-formed key", k)
			}
			slot := "{{fact." + string(k) + "}}"
			at := strings.Index(rest, slot)
			if at < 0 {
				t.Fatalf("the key %q is not written as a slot, in order, in %q", k, text)
			}
			rest = rest[at+len(slot):]
		}
	})
}
