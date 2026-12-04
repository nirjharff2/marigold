package shape

import (
	"fmt"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/go-text/typesetting/language"
	"golang.org/x/text/unicode/bidi"
)

// ScriptCommon is the script of an item that holds no character of a real
// script: digits, spaces and punctuation only.
const ScriptCommon = "Zyyy"

// Item is one itemised stretch of a paragraph: one script at one bidi level.
type Item struct {
	Start  int // byte range in the text
	End    int
	Script string // ISO 15924, or ScriptCommon
	Dir    Direction
}

// Itemize splits text by bidi level (UAX #9) and by script, without any font,
// and returns the items in visual order. Common and inherited characters join
// the script before them, or the first real script when they lead the text. It
// fails with ErrInput for an invalid direction, a text longer than MaxTextBytes,
// invalid UTF-8, or a control character or line separator.
func Itemize(text string, dir Direction) ([]Item, error) {
	p, err := analyse(text, dir)
	if err != nil {
		return nil, err
	}
	if len(p.items) == 0 {
		return nil, nil
	}
	out := make([]Item, len(p.items))
	for i, it := range p.items {
		out[i] = p.public(it)
	}
	return out, nil
}

// paragraph is an itemised text: its code points, the byte offset of each of
// them (and of the end of the text), and its items in visual order.
type paragraph struct {
	runes   []rune
	offsets []int // len(runes)+1 entries
	items   []item
}

// item is an Item in code point indices, with the script as go-text names it.
type item struct {
	start, end int // range in paragraph.runes
	script     language.Script
	dir        Direction
}

// public converts an item to byte offsets.
func (p *paragraph) public(it item) Item {
	return Item{Start: p.offsets[it.start], End: p.offsets[it.end], Script: it.script.String(), Dir: it.dir}
}

// levelRun is a maximal stretch of one direction, in code point indices.
type levelRun struct {
	start, end int
	dir        Direction
}

// analyse checks the text and the direction and itemises the text.
func analyse(text string, dir Direction) (*paragraph, error) {
	if dir != LTR && dir != RTL {
		return nil, fmt.Errorf("%w: the direction is neither LTR nor RTL", ErrInput)
	}
	if err := checkText(text); err != nil {
		return nil, err
	}
	p := &paragraph{runes: []rune(text)}
	if len(p.runes) == 0 {
		return p, nil
	}
	p.offsets = make([]int, len(p.runes)+1)
	pos := 0
	for i, r := range p.runes {
		p.offsets[i] = pos
		pos += utf8.RuneLen(r)
	}
	p.offsets[len(p.runes)] = pos

	scripts := resolveScripts(p.runes)
	levels, err := levelRuns(text, p.runes, dir)
	if err != nil {
		return nil, err
	}
	for _, lr := range levels {
		first := len(p.items)
		for i := lr.start; i < lr.end; {
			j := i + 1
			for j < lr.end && scripts[j] == scripts[i] {
				j++
			}
			p.items = append(p.items, item{start: i, end: j, script: scripts[i], dir: lr.dir})
			i = j
		}
		if lr.dir == RTL {
			// A right-to-left level run reads from its last item to its first.
			slices.Reverse(p.items[first:])
		}
	}
	return p, nil
}

// checkText refuses a text that is too long, is not UTF-8, or holds a control
// character, a line separator or a paragraph separator. The error never holds
// any part of the text.
func checkText(text string) error {
	if len(text) > MaxTextBytes {
		return fmt.Errorf("%w: the text is longer than %d bytes", ErrInput, MaxTextBytes)
	}
	if !utf8.ValidString(text) {
		return fmt.Errorf("%w: the text is not valid UTF-8", ErrInput)
	}
	for _, r := range text {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return fmt.Errorf("%w: the text holds a control character or a line separator", ErrInput)
		}
	}
	return nil
}

// weak reports whether a script code says nothing about the writing system:
// Common, Inherited and Unknown.
func weak(s language.Script) bool {
	return s == language.Common || s == language.Inherited || s == language.Unknown
}

// resolveScripts gives every code point a script. A weak code point takes the
// script resolved for the code point before it; weak code points before the
// first real one take the script of that one; a text without a real code point
// is Common throughout.
func resolveScripts(runes []rune) []language.Script {
	out := make([]language.Script, len(runes))
	current := language.Common
	for _, r := range runes {
		if s := language.LookupScript(r); !weak(s) {
			current = s
			break
		}
	}
	for i, r := range runes {
		if s := language.LookupScript(r); !weak(s) {
			current = s
		}
		out[i] = current
	}
	return out
}

// rightToLeft reports whether the bidi class of r can start a right-to-left
// level: R, AL, AN and the right-to-left embedding, override and isolate.
func rightToLeft(r rune) bool {
	props, _ := bidi.LookupRune(r)
	switch props.Class() {
	case bidi.R, bidi.AL, bidi.AN, bidi.RLE, bidi.RLO, bidi.RLI:
		return true
	}
	return false
}

// levelRuns returns the level runs of the text in the order the bidi package
// computes. A text without a right-to-left character is one left-to-right run
// for either paragraph direction.
func levelRuns(text string, runes []rune, dir Direction) ([]levelRun, error) {
	if !slices.ContainsFunc(runes, rightToLeft) {
		return []levelRun{{start: 0, end: len(runes), dir: LTR}}, nil
	}
	def := bidi.LeftToRight
	if dir == RTL {
		def = bidi.RightToLeft
	}
	var para bidi.Paragraph
	if _, err := para.SetString(text, bidi.DefaultDirection(def)); err != nil {
		return nil, fmt.Errorf("%w: the bidirectional analysis refused the text", ErrInput)
	}
	order, err := para.Order()
	if err != nil {
		return nil, fmt.Errorf("%w: the bidirectional analysis refused the text", ErrInput)
	}
	runs := make([]levelRun, 0, order.NumRuns())
	next := 0
	for i := range order.NumRuns() {
		run := order.Run(i)
		// Pos counts in code points, and its end is the last one of the run.
		start, last := run.Pos()
		end := last + 1
		if start != next || end <= start || end > len(runes) {
			return nil, fmt.Errorf("%w: the bidirectional analysis lost a part of the text", ErrInput)
		}
		d := LTR
		if run.Direction() == bidi.RightToLeft {
			d = RTL
		}
		runs = append(runs, levelRun{start: start, end: end, dir: d})
		next = end
	}
	if next != len(runes) {
		return nil, fmt.Errorf("%w: the bidirectional analysis lost a part of the text", ErrInput)
	}
	return runs, nil
}
