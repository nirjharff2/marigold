package carddoc

import "encoding/json/jsontext"

// OpKind names an operation of a patch. The set is closed: the nine constants.
type OpKind string

// The nine kinds of operation.
const (
	// OpAdd inserts the node in Value into the layer Layer at Index, or last.
	// A node without id is assigned the next free n<k>.
	OpAdd OpKind = "add"
	// OpUpdate writes the entries of Set, keyed by the paths of UpdatePaths, on
	// the node Node. A JSON null clears the member.
	OpUpdate OpKind = "update"
	// OpMove moves the node Node to the layer ToLayer (its own layer when
	// absent) at Index, or last.
	OpMove OpKind = "move"
	// OpRemove deletes the node Node.
	OpRemove OpKind = "remove"
	// OpAddLayer appends the layer in Value, with its nodes, after the last
	// layer. Layer may carry its id instead of the value.
	OpAddLayer OpKind = "add_layer"
	// OpRemoveLayer deletes the layer Layer and all its nodes.
	OpRemoveLayer OpKind = "remove_layer"
	// OpSetCopy creates or replaces the copy block Key with Value, or deletes
	// it when Value is null.
	OpSetCopy OpKind = "set_copy"
	// OpSetSwatch creates or replaces the swatch Key with Value, or deletes it
	// when Value is null.
	OpSetSwatch OpKind = "set_swatch"
	// OpSetStyle creates or replaces the named style Key with Value, or deletes
	// it when Value is null.
	OpSetStyle OpKind = "set_style"
)

// Op is one operation of a patch. Each kind requires some members and forbids
// the others; a member is absent when it has its zero value. Set and Value are
// raw JSON: ParsePatch does not interpret them.
type Op struct {
	Op      OpKind                    `json:"op"`
	Node    string                    `json:"node,omitzero"`     // update, move, remove
	Layer   string                    `json:"layer,omitzero"`    // add, add_layer, remove_layer
	ToLayer string                    `json:"to_layer,omitzero"` // move
	Index   *int                      `json:"index,omitzero"`    // add, move: position in the layer, default last
	Key     string                    `json:"key,omitzero"`      // set_copy, set_swatch, set_style
	Set     map[string]jsontext.Value `json:"set,omitzero"`      // update
	Value   jsontext.Value            `json:"value,omitzero"`    // add: a Node; add_layer: a Layer; set_*: the new value, or null to delete
}
