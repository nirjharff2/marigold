package carddoc

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
)

// The issue codes of Validate. The set is closed: no other code is reported.
const (
	// CodeIDMissing: the document, a layer or a node has an empty id.
	CodeIDMissing = "id.missing"
	// CodeIDDuplicate: a layer or node id was already used earlier in the document.
	CodeIDDuplicate = "id.duplicate"
	// CodeVersionInvalid: the version is below 1.
	CodeVersionInvalid = "version.invalid"
	// CodeSizeInvalid: a size member is non-finite or outside its range.
	CodeSizeInvalid = "size.invalid"
	// CodeLocaleInvalid: lang, script or dir is malformed.
	CodeLocaleInvalid = "locale.invalid"
	// CodeSwatchInvalid: a swatch has not exactly one of cmyk and spot, or CMYK outside 0..100.
	CodeSwatchInvalid = "swatch.invalid"
	// CodeSwatchUnknown: a fill or stroke names no swatch of the document.
	CodeSwatchUnknown = "swatch.unknown"
	// CodeLayerPlate: a layer's plate is not process, foil or emboss.
	CodeLayerPlate = "layer.plate"
	// CodeNodeType: a node's type is not text, asset, shape or image.
	CodeNodeType = "node.type"
	// CodeTextBinding: a text node has not exactly one of bind and copy, or another node has one.
	CodeTextBinding = "text.binding"
	// CodeTextBindRef: a text node's bind is not a well-formed fact reference.
	CodeTextBindRef = "text.bind_ref"
	// CodeTextCopyRef: a text node's copy names no copy block of the document.
	CodeTextCopyRef = "text.copy_ref"
	// CodeCopyUnapproved: a text node references a copy block that is not approved.
	CodeCopyUnapproved = "copy.unapproved"
	// CodeCopySlot: a copy block's text contains a malformed {{fact.<key>}} slot.
	CodeCopySlot = "copy.slot"
	// CodeAssetRef: an asset or image node's ref is malformed, or another node has one.
	CodeAssetRef = "asset.ref"
	// CodeShapePath: a shape node's path data is malformed, or another node has a path.
	CodeShapePath = "shape.path"
	// CodeGeometryInvalid: a node number is non-finite, or a box size is not positive.
	CodeGeometryInvalid = "geometry.invalid"
	// CodeStyleUnknown: a node's style names no style of the document.
	CodeStyleUnknown = "style.unknown"
	// CodeStyleInvalid: a style or style override has a member outside its range.
	CodeStyleInvalid = "style.invalid"
	// CodeFactsHash: facts_sha256 is not empty and not 64 lower-case hex digits.
	CodeFactsHash = "facts.hash"
)

// Issue is one validation finding. Code is one of the Code constants, Path is a
// JSON Pointer (RFC 6901) to the offending element, and Message is a constant
// sentence for the code that contains nothing taken from the document.
type Issue struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationError is the error of an invalid document. Issues holds every
// finding, sorted by Path byte for byte and then by Code, without repeats.
type ValidationError struct{ Issues []Issue }

// Error returns a short text that starts with "carddoc:". It contains no
// Message and no copy text; its exact wording is not guaranteed.
func (e *ValidationError) Error() string {
	// Paths can hold map keys chosen by a person: only the count is written.
	return "carddoc: invalid document: " + strconv.Itoa(len(e.Issues)) + " issue(s)"
}

// Validate checks every rule on every element of the document. It returns nil,
// ErrNilDoc for a nil document, or a *ValidationError with every issue sorted
// by path. It does not modify the document.
func Validate(d *Doc) error {
	if d == nil {
		return ErrNilDoc
	}
	v := &validator{doc: d, seen: map[string]bool{}}
	v.header()
	v.swatches()
	v.styles()
	v.copyBlocks()
	v.layers()
	if len(v.issues) == 0 {
		return nil
	}
	slices.SortFunc(v.issues, func(a, b Issue) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Code, b.Code))
	})
	return &ValidationError{Issues: v.issues}
}

// The limits of B25, B27 and B39.
const (
	maxSideMM  = 2000
	maxBleedMM = 50
	maxSizePt  = 2000
	maxSpotLen = 32
	hashDigits = 64
)

// validator collects the issues of one document. Each rule reports a given
// code at a given path at most once, so the issues need no deduplication.
type validator struct {
	doc    *Doc
	seen   map[string]bool // the layer and node ids met so far, in document order
	issues []Issue
}

func (v *validator) add(code, path string) {
	v.issues = append(v.issues, Issue{Code: code, Path: path, Message: message(code)})
}

// message returns the constant sentence of a code. It never quotes the
// document.
func message(code string) string {
	switch code {
	case CodeIDMissing:
		return "the id is empty"
	case CodeIDDuplicate:
		return "the id is already used by an earlier layer or node"
	case CodeVersionInvalid:
		return "the version must be at least 1"
	case CodeSizeInvalid:
		return "the size member is not finite or is outside its range"
	case CodeLocaleInvalid:
		return "the language, script or direction is malformed"
	case CodeSwatchInvalid:
		return "a swatch needs a key, exactly one of cmyk within 0..100 and a spot name, and a well-formed preview"
	case CodeSwatchUnknown:
		return "the name is not a swatch of the document"
	case CodeLayerPlate:
		return "the plate must be process, foil or emboss"
	case CodeNodeType:
		return "the node type must be text, asset, shape or image"
	case CodeTextBinding:
		return "a text node needs exactly one of bind and copy, and no other node may have either"
	case CodeTextBindRef:
		return "bind is not a well-formed fact reference"
	case CodeTextCopyRef:
		return "copy does not name a copy block of the document"
	case CodeCopyUnapproved:
		return "the copy block is not approved"
	case CodeCopySlot:
		return "the copy text holds a malformed fact slot"
	case CodeAssetRef:
		return "an asset or image node needs a well-formed asset reference, and no other node may have one"
	case CodeShapePath:
		return "a shape node needs well-formed path data, and no other node may have a path"
	case CodeGeometryInvalid:
		return "the number is not finite or is outside its range"
	case CodeStyleUnknown:
		return "the name is not a style of the document"
	case CodeStyleInvalid:
		return "a style needs a key, a size within 0..2000 pt, a known alignment and finite spacing"
	case CodeFactsHash:
		return "the facts hash must be 64 lower-case hexadecimal digits"
	}
	return "the document is invalid"
}

// header checks the scalar members of the document: B22, B24, B25, B26, B61.
func (v *validator) header() {
	d := v.doc
	if d.ID == "" {
		v.add(CodeIDMissing, "/id")
	}
	if d.Version < 1 {
		v.add(CodeVersionInvalid, "/version")
	}

	s := d.Size
	if !finite(s.WMM) || s.WMM <= 0 || s.WMM > maxSideMM {
		v.add(CodeSizeInvalid, "/size/w_mm")
	}
	if !finite(s.HMM) || s.HMM <= 0 || s.HMM > maxSideMM {
		v.add(CodeSizeInvalid, "/size/h_mm")
	}
	if !finite(s.BleedMM) || s.BleedMM < 0 || s.BleedMM > maxBleedMM {
		v.add(CodeSizeInvalid, "/size/bleed_mm")
	}
	if !finite(s.SafeMM) || s.SafeMM < 0 || 2*s.SafeMM >= math.Min(s.WMM, s.HMM) {
		v.add(CodeSizeInvalid, "/size/safe_mm")
	}

	if !validLang(d.Locale.Lang) {
		v.add(CodeLocaleInvalid, "/locale/lang")
	}
	if sc := d.Locale.Script; len(sc) != 4 || !isUpper(sc[0]) || !allBytes(sc[1:], isLower) {
		v.add(CodeLocaleInvalid, "/locale/script")
	}
	if d.Locale.Dir != "ltr" && d.Locale.Dir != "rtl" {
		v.add(CodeLocaleInvalid, "/locale/dir")
	}

	if h := d.FactsSHA256; h != "" && (len(h) != hashDigits || !allBytes(h, isLowerHex)) {
		v.add(CodeFactsHash, "/facts_sha256")
	}
}

// swatches checks B27.
func (v *validator) swatches() {
	for key, sw := range v.doc.Swatches {
		if key == "" || !validSwatch(sw) {
			v.add(CodeSwatchInvalid, "/swatches/"+pointerToken(key))
		}
	}
}

func validSwatch(sw Swatch) bool {
	if (sw.CMYK != nil) == (sw.Spot != "") {
		return false
	}
	if sw.CMYK != nil {
		for _, c := range sw.CMYK {
			if !finite(c) || c < 0 || c > 100 {
				return false
			}
		}
	}
	if sp := sw.Spot; sp != "" && (len(sp) > maxSpotLen || !isLetter(sp[0]) || !allBytes(sp, isAlnum)) {
		return false
	}
	if p := sw.Preview; p != "" && (len(p) != 7 || p[0] != '#' || !allBytes(p[1:], isHex)) {
		return false
	}
	return true
}

// styles checks the named styles: B28 and B39.
func (v *validator) styles() {
	for key, st := range v.doc.Styles {
		path := "/styles/" + pointerToken(key)
		if key == "" || !validStyle(st) {
			v.add(CodeStyleInvalid, path)
		}
		v.swatchRef(st.Fill, path+"/fill")
	}
}

func validStyle(st TextStyle) bool {
	if !finite(st.SizePt) || st.SizePt < 0 || st.SizePt > maxSizePt {
		return false
	}
	switch st.Align {
	case "", "start", "center", "end":
	default:
		return false
	}
	return finite(st.Leading) && st.Leading >= 0 && finite(st.TrackingEm)
}

// copyBlocks checks every copy block, referenced or not: B26 and B60.
func (v *validator) copyBlocks() {
	for key, block := range v.doc.Copy {
		path := "/copy/" + pointerToken(key)
		if block.Lang != "" && !validLang(block.Lang) {
			v.add(CodeLocaleInvalid, path+"/lang")
		}
		if _, malformed := scanSlots(block.Text); malformed {
			v.add(CodeCopySlot, path+"/text")
		}
	}
}

// layers walks the layers and their nodes in document order: B22, B23, B29.
func (v *validator) layers() {
	for i := range v.doc.Layers {
		l := &v.doc.Layers[i]
		path := "/layers/" + strconv.Itoa(i)
		v.id(l.ID, path+"/id")
		switch l.Plate {
		case PlateProcess, PlateFoil, PlateEmboss:
		default:
			v.add(CodeLayerPlate, path+"/plate")
		}
		for j := range l.Nodes {
			v.node(&l.Nodes[j], path+"/nodes/"+strconv.Itoa(j))
		}
	}
}

// id checks one id of the namespace layers and nodes share.
func (v *validator) id(id, path string) {
	switch {
	case id == "":
		v.add(CodeIDMissing, path)
	case v.seen[id]:
		v.add(CodeIDDuplicate, path)
	default:
		v.seen[id] = true
	}
}

// node checks one node: the rules of its type (B30–B36), then the rules of
// every node (B28, B38, B39).
func (v *validator) node(n *Node, path string) {
	v.id(n.ID, path+"/id")

	switch n.Type {
	case NodeText:
		v.textNode(n, path)
		if n.Ref != "" {
			v.add(CodeAssetRef, path+"/ref")
		}
		if n.Path != "" {
			v.add(CodeShapePath, path+"/path")
		}
	case NodeAsset, NodeImage:
		v.unbound(n, path)
		if !validAssetRef(n.Ref) {
			v.add(CodeAssetRef, path+"/ref")
		}
		if n.Path != "" {
			v.add(CodeShapePath, path+"/path")
		}
	case NodeShape:
		v.unbound(n, path)
		if n.Ref != "" {
			v.add(CodeAssetRef, path+"/ref")
		}
		if !validPathData(n.Path) {
			v.add(CodeShapePath, path+"/path")
		}
	default:
		v.add(CodeNodeType, path+"/type")
	}

	v.swatchRef(n.Fill, path+"/fill")
	v.swatchRef(n.Stroke, path+"/stroke")
	if n.Style != "" {
		if _, ok := v.doc.Styles[n.Style]; !ok {
			v.add(CodeStyleUnknown, path+"/style")
		}
	}
	if n.StyleOver != nil {
		if !validStyle(*n.StyleOver) {
			v.add(CodeStyleInvalid, path+"/style_over")
		}
		v.swatchRef(n.StyleOver.Fill, path+"/style_over/fill")
	}

	if n.AtMM != nil && !allFinite(n.AtMM[:]) {
		v.add(CodeGeometryInvalid, path+"/at_mm")
	}
	if b := n.BoxMM; b != nil && (!allFinite(b[:]) || b[2] <= 0 || b[3] <= 0) {
		v.add(CodeGeometryInvalid, path+"/box_mm")
	}
	if !finite(n.StrokeMM) || n.StrokeMM < 0 {
		v.add(CodeGeometryInvalid, path+"/stroke_mm")
	}
	if !finite(n.RotateDeg) {
		v.add(CodeGeometryInvalid, path+"/rotate_deg")
	}
	if o := n.Opacity; o != nil && (!finite(*o) || *o < 0 || *o > 1) {
		v.add(CodeGeometryInvalid, path+"/opacity")
	}
}

// textNode checks what a text node shows: B31–B34.
func (v *validator) textNode(n *Node, path string) {
	if (n.Bind != "") == (n.Copy != "") {
		v.add(CodeTextBinding, path)
	}
	if n.Bind != "" {
		if _, err := ParseFactRef(n.Bind); err != nil {
			v.add(CodeTextBindRef, path+"/bind")
		}
	}
	if n.Copy != "" {
		key, ok := strings.CutPrefix(n.Copy, CopyPrefix)
		block, found := v.doc.Copy[key]
		switch {
		case !ok || key == "" || !found:
			v.add(CodeTextCopyRef, path+"/copy")
		case !block.Approved:
			v.add(CodeCopyUnapproved, path+"/copy")
		}
	}
}

// unbound checks that a node that is not text shows no fact and no copy: B31.
func (v *validator) unbound(n *Node, path string) {
	if n.Bind != "" || n.Copy != "" {
		v.add(CodeTextBinding, path)
	}
}

// swatchRef checks that a non-empty name is a swatch of the document: B28.
func (v *validator) swatchRef(name, path string) {
	if name == "" {
		return
	}
	if _, ok := v.doc.Swatches[name]; !ok {
		v.add(CodeSwatchUnknown, path)
	}
}

// validAssetRef reports whether ref is AssetPrefix followed by a text matching
// ^[A-Za-z0-9][A-Za-z0-9_.-]*$.
func validAssetRef(ref string) bool {
	id, ok := strings.CutPrefix(ref, AssetPrefix)
	if !ok || id == "" || !isAlnum(id[0]) {
		return false
	}
	return allBytes(id, func(c byte) bool { return isAlnum(c) || c == '_' || c == '.' || c == '-' })
}

// validLang reports whether lang matches ^[a-z]{2,3}$.
func validLang(lang string) bool {
	return (len(lang) == 2 || len(lang) == 3) && allBytes(lang, isLower)
}

// pointerToken escapes a map key as a reference token of a JSON Pointer.
func pointerToken(key string) string {
	return strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func allFinite(fs []float64) bool {
	for _, f := range fs {
		if !finite(f) {
			return false
		}
	}
	return true
}

func allBytes(s string, ok func(byte) bool) bool {
	for i := range len(s) {
		if !ok(s[i]) {
			return false
		}
	}
	return true
}

func isLetter(c byte) bool   { return isLower(c) || isUpper(c) }
func isAlnum(c byte) bool    { return isLetter(c) || isDigit(c) }
func isLowerHex(c byte) bool { return isDigit(c) || c >= 'a' && c <= 'f' }
func isHex(c byte) bool      { return isLowerHex(c) || c >= 'A' && c <= 'F' }

// validPathData reports whether s is well-formed path data (B37): one or more
// segments, the first a moveto, each a command letter followed by a positive
// multiple of its arity in numbers. Arcs are not part of the grammar.
func validPathData(s string) bool {
	i := skipPathSpace(s, 0)
	segments := 0
	for i < len(s) {
		arity, ok := pathArity(s[i])
		if !ok || segments == 0 && s[i] != 'M' && s[i] != 'm' {
			return false
		}
		i++
		count := 0
		for {
			j := skipPathSpace(s, i)
			comma := count > 0 && j < len(s) && s[j] == ','
			if comma {
				j = skipPathSpace(s, j+1)
			}
			end, ok := scanPathNumber(s, j)
			if !ok {
				if comma {
					return false // a comma separates two numbers and nothing else
				}
				i = j
				break
			}
			count++
			i = end
		}
		if arity == 0 && count != 0 || arity > 0 && (count == 0 || count%arity != 0) {
			return false
		}
		segments++
	}
	return segments > 0
}

// pathArity returns the number of arguments of a path command.
func pathArity(c byte) (int, bool) {
	switch c {
	case 'M', 'm', 'L', 'l', 'T', 't':
		return 2, true
	case 'H', 'h', 'V', 'v':
		return 1, true
	case 'S', 's', 'Q', 'q':
		return 4, true
	case 'C', 'c':
		return 6, true
	case 'Z', 'z':
		return 0, true
	}
	return 0, false
}

func skipPathSpace(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\n', '\f', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// scanPathNumber reads, greedily, a number at s[i:] matching
// [+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]+)? and returns the index
// after it. It fails when there is none or its value is not finite.
func scanPathNumber(s string, i int) (int, bool) {
	start := i
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	intDigits := skipDigits(s, i) - i
	i += intDigits
	if i < len(s) && s[i] == '.' {
		fracDigits := skipDigits(s, i+1) - (i + 1)
		if intDigits == 0 && fracDigits == 0 {
			return start, false
		}
		i += 1 + fracDigits
	} else if intDigits == 0 {
		return start, false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		// Without a digit the letter is not an exponent: it is left to the
		// caller, which reads it as a command.
		if end := skipDigits(s, j); end > j {
			i = end
		}
	}
	if _, err := strconv.ParseFloat(s[start:i], 64); err != nil {
		return start, false
	}
	return i, true
}

func skipDigits(s string, i int) int {
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return i
}
