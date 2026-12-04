package carddoc

// UpdatePaths returns the closed vocabulary of update paths, in a new slice on
// every call: at_mm, box_mm, fill, stroke, stroke_mm, path, rotate_deg,
// opacity, style, bind, copy, ref, then style.font, style.size_pt,
// style.align, style.leading, style.tracking_em and style.fill, which write
// the node's style override. Any other Set key is ErrUnknownPath.
func UpdatePaths() []string {
	panic("harness:stub phase-05")
}
