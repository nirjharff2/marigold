package carddoc

import (
	"strconv"
	"strings"
)

// Outline returns the model's view of the card: one header line, one line per
// layer and one indented line per node with its id, type, binding or
// reference, style and position, joined by "\n" without a trailing newline. It
// never contains copy text or a fact value, is identical for equal documents,
// and is "" for a nil receiver.
func (d *Doc) Outline() string {
	if d == nil {
		return ""
	}
	facts := "open"
	if d.FactsSHA256 != "" {
		facts = "locked"
	}
	lines := []string{
		"card " + outlineToken(d.ID) +
			" v" + strconv.Itoa(d.Version) +
			" size=" + outlineNumber(d.Size.WMM) + "x" + outlineNumber(d.Size.HMM) +
			" bleed=" + outlineNumber(d.Size.BleedMM) +
			" safe=" + outlineNumber(d.Size.SafeMM) +
			" lang=" + outlineToken(d.Locale.Lang) +
			" script=" + outlineToken(d.Locale.Script) +
			" dir=" + outlineToken(d.Locale.Dir) +
			" facts=" + facts,
	}
	for i := range d.Layers {
		l := &d.Layers[i]
		lines = append(lines, "layer "+outlineToken(l.ID)+" "+outlineToken(string(l.Plate))+" "+outlineToken(l.Name))
		for j := range l.Nodes {
			lines = append(lines, outlineNode(&l.Nodes[j]))
		}
	}
	return strings.Join(lines, "\n")
}

// outlineNode writes the line of one node: its id, type, references, style,
// paints and position, never its path, stroke width or opacity.
func outlineNode(n *Node) string {
	fields := []string{outlineToken(n.ID), outlineToken(string(n.Type))}
	for _, ref := range []string{n.Bind, n.Copy, n.Ref} {
		if ref != "" {
			fields = append(fields, outlineToken(ref))
		}
	}
	if n.Style != "" {
		fields = append(fields, "style="+outlineToken(n.Style))
	}
	if n.StyleOver != nil {
		fields = append(fields, "over")
	}
	if n.Fill != "" {
		fields = append(fields, "fill="+outlineToken(n.Fill))
	}
	if n.Stroke != "" {
		fields = append(fields, "stroke="+outlineToken(n.Stroke))
	}
	if n.AtMM != nil {
		fields = append(fields, "at="+outlineNumbers(n.AtMM[:]))
	}
	if n.BoxMM != nil {
		fields = append(fields, "box="+outlineNumbers(n.BoxMM[:]))
	}
	if n.RotateDeg != 0 {
		fields = append(fields, "rot="+outlineNumber(n.RotateDeg))
	}
	return "  " + strings.Join(fields, " ")
}

// outlineToken writes s verbatim when it is non-empty and made of the bytes
// A-Z a-z 0-9 _ . : - only, and quoted otherwise, so that no space or line
// break of a document can forge a field or a line.
func outlineToken(s string) string {
	if s == "" {
		return strconv.Quote(s)
	}
	for i := range len(s) {
		c := s[i]
		plain := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '_' || c == '.' || c == ':' || c == '-'
		if !plain {
			return strconv.Quote(s)
		}
	}
	return s
}

// outlineNumber writes v without an exponent and without trailing zeros.
// Negative zero is written 0.
func outlineNumber(v float64) string {
	if v == 0 {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func outlineNumbers(vs []float64) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = outlineNumber(v)
	}
	return strings.Join(parts, ",")
}
