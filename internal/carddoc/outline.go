package carddoc

// Outline returns the model's view of the card: one header line, one line per
// layer and one indented line per node with its id, type, binding or
// reference, style and position, joined by "\n" without a trailing newline. It
// never contains copy text or a fact value, is identical for equal documents,
// and is "" for a nil receiver.
func (d *Doc) Outline() string {
	panic("harness:stub phase-04")
}
