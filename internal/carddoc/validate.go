package carddoc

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
	panic("harness:stub phase-04")
}

// Validate checks every rule on every element of the document. It returns nil,
// ErrNilDoc for a nil document, or a *ValidationError with every issue sorted
// by path. It does not modify the document.
func Validate(d *Doc) error {
	panic("harness:stub phase-04")
}
