package carddoc

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// The closed vocabulary of update paths, in the order of UpdatePaths.
const (
	pathAtMM       = "at_mm"
	pathBoxMM      = "box_mm"
	pathFill       = "fill"
	pathStroke     = "stroke"
	pathStrokeMM   = "stroke_mm"
	pathPath       = "path"
	pathRotateDeg  = "rotate_deg"
	pathOpacity    = "opacity"
	pathStyle      = "style"
	pathBind       = "bind"
	pathCopy       = "copy"
	pathRef        = "ref"
	pathOverFont   = "style.font"
	pathOverSizePt = "style.size_pt"
	pathOverAlign  = "style.align"
	pathOverLead   = "style.leading"
	pathOverTrack  = "style.tracking_em"
	pathOverFill   = "style.fill"
)

// UpdatePaths returns the closed vocabulary of update paths, in a new slice on
// every call: at_mm, box_mm, fill, stroke, stroke_mm, path, rotate_deg,
// opacity, style, bind, copy, ref, then style.font, style.size_pt,
// style.align, style.leading, style.tracking_em and style.fill, which write
// the node's style override. Any other Set key is ErrUnknownPath.
func UpdatePaths() []string {
	return []string{
		pathAtMM, pathBoxMM, pathFill, pathStroke, pathStrokeMM, pathPath,
		pathRotateDeg, pathOpacity, pathStyle, pathBind, pathCopy, pathRef,
		pathOverFont, pathOverSizePt, pathOverAlign, pathOverLead,
		pathOverTrack, pathOverFill,
	}
}

// setPath writes one entry of an update on the node. A null raw value clears
// the member. It fails with ErrUnknownPath for a path outside the vocabulary
// and with ErrInvalidValue for a value of the wrong JSON type. Only JSON types
// are checked: whether the value makes sense is left to Validate.
func setPath(n *Node, path string, raw jsontext.Value) error {
	switch path {
	case pathAtMM:
		return setArray(&n.AtMM, raw)
	case pathBoxMM:
		return setArray(&n.BoxMM, raw)
	case pathFill:
		return setString(&n.Fill, raw)
	case pathStroke:
		return setString(&n.Stroke, raw)
	case pathStrokeMM:
		return setNumber(&n.StrokeMM, raw)
	case pathPath:
		return setString(&n.Path, raw)
	case pathRotateDeg:
		return setNumber(&n.RotateDeg, raw)
	case pathOpacity:
		if isNull(raw) {
			n.Opacity = nil
			return nil
		}
		var o float64
		if err := setNumber(&o, raw); err != nil {
			return err
		}
		n.Opacity = &o
		return nil
	case pathStyle:
		return setString(&n.Style, raw)
	case pathBind:
		return setString(&n.Bind, raw)
	case pathCopy:
		return setString(&n.Copy, raw)
	case pathRef:
		return setString(&n.Ref, raw)
	case pathOverFont:
		return setString(&override(n).Font, raw)
	case pathOverSizePt:
		return setNumber(&override(n).SizePt, raw)
	case pathOverAlign:
		return setString(&override(n).Align, raw)
	case pathOverLead:
		return setNumber(&override(n).Leading, raw)
	case pathOverTrack:
		return setNumber(&override(n).TrackingEm, raw)
	case pathOverFill:
		return setString(&override(n).Fill, raw)
	}
	return ErrUnknownPath
}

// override returns the node's style override, creating an empty one first.
func override(n *Node) *TextStyle {
	if n.StyleOver == nil {
		n.StyleOver = new(TextStyle)
	}
	return n.StyleOver
}

// setString writes a JSON string, or "" for null.
func setString(dst *string, raw jsontext.Value) error {
	if isNull(raw) {
		*dst = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ErrInvalidValue
	}
	*dst = s
	return nil
}

// setNumber writes a JSON number that is a finite float64, or 0 for null.
func setNumber(dst *float64, raw jsontext.Value) error {
	if isNull(raw) {
		*dst = 0
		return nil
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil || !finite(f) {
		return ErrInvalidValue
	}
	*dst = f
	return nil
}

// setArray writes a JSON array of exactly len(A) numbers behind a new pointer,
// or nil for null. A null element is not a number.
func setArray[A [2]float64 | [4]float64](dst **A, raw jsontext.Value) error {
	if isNull(raw) {
		*dst = nil
		return nil
	}
	var elems []jsontext.Value
	if err := json.Unmarshal(raw, &elems); err != nil {
		return ErrInvalidValue
	}
	var arr A
	if len(elems) != len(arr) {
		return ErrInvalidValue
	}
	for i, e := range elems {
		if isNull(e) {
			return ErrInvalidValue
		}
		if err := setNumber(&arr[i], e); err != nil {
			return err
		}
	}
	*dst = &arr
	return nil
}
