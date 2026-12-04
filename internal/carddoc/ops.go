package carddoc

import (
	"encoding/json/jsontext"
	"maps"
	"slices"
	"strconv"
)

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

// known reports whether the kind is one of the nine constants.
func (k OpKind) known() bool {
	switch k {
	case OpAdd, OpUpdate, OpMove, OpRemove, OpAddLayer, OpRemoveLayer,
		OpSetCopy, OpSetSwatch, OpSetStyle:
		return true
	}
	return false
}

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

// wellFormed reports whether the operation has the members its kind requires
// and none its kind does not use.
func (op *Op) wellFormed() bool {
	node, layer, toLayer := op.Node != "", op.Layer != "", op.ToLayer != ""
	index, key := op.Index != nil, op.Key != ""
	set, value := len(op.Set) > 0, len(op.Value) > 0
	switch op.Op {
	case OpAdd:
		return layer && value && !node && !toLayer && !key && !set
	case OpUpdate:
		return node && set && !layer && !toLayer && !index && !key && !value
	case OpMove:
		return node && (toLayer || index) && !layer && !key && !set && !value
	case OpRemove:
		return node && !layer && !toLayer && !index && !key && !set && !value
	case OpAddLayer:
		return value && !node && !toLayer && !index && !key && !set
	case OpRemoveLayer:
		return layer && !node && !toLayer && !index && !key && !set && !value
	case OpSetCopy, OpSetSwatch, OpSetStyle:
		return key && value && !node && !layer && !toLayer && !index && !set
	}
	return false
}

// working is the clone a patch is applied to, with the ids and keys touched so
// far in order of first touch.
type working struct {
	doc     *Doc
	changed []string
	seen    map[string]bool
}

// touch records an id or key in Changed, once.
func (w *working) touch(id string) {
	if !w.seen[id] {
		w.seen[id] = true
		w.changed = append(w.changed, id)
	}
}

// apply runs one operation on the working document. The error is the sentinel
// of the first rule the operation breaks.
func (w *working) apply(op *Op) error {
	if !op.wellFormed() {
		return ErrInvalidOp
	}
	switch op.Op {
	case OpAdd:
		return w.add(op)
	case OpUpdate:
		return w.update(op)
	case OpMove:
		return w.move(op)
	case OpRemove:
		return w.remove(op)
	case OpAddLayer:
		return w.addLayer(op)
	case OpRemoveLayer:
		return w.removeLayer(op)
	case OpSetCopy:
		return w.setEntry(op, setEntry(&w.doc.Copy, op.Key, op.Value, true))
	case OpSetSwatch:
		return w.setEntry(op, setEntry(&w.doc.Swatches, op.Key, op.Value, false))
	case OpSetStyle:
		return w.setEntry(op, setEntry(&w.doc.Styles, op.Key, op.Value, true))
	}
	return ErrInvalidOp
}

// layer returns the index of the first layer with the id.
func (w *working) layer(id string) (int, bool) {
	for i := range w.doc.Layers {
		if w.doc.Layers[i].ID == id {
			return i, true
		}
	}
	return 0, false
}

// node returns the layer index and the position of the first node, in
// document order, with the id.
func (w *working) node(id string) (li, ni int, ok bool) {
	for i := range w.doc.Layers {
		for j := range w.doc.Layers[i].Nodes {
			if w.doc.Layers[i].Nodes[j].ID == id {
				return i, j, true
			}
		}
	}
	return 0, 0, false
}

// ids returns the ids of every layer and node of the working document.
func (w *working) ids() map[string]bool {
	ids := map[string]bool{}
	for i := range w.doc.Layers {
		ids[w.doc.Layers[i].ID] = true
		for j := range w.doc.Layers[i].Nodes {
			ids[w.doc.Layers[i].Nodes[j].ID] = true
		}
	}
	return ids
}

// The shape of an assigned id: assignedPrefix and one to maxAssignedDigits
// decimal digits.
const (
	assignedPrefix    = "n"
	maxAssignedDigits = 18
)

// nextID returns n<k>, where k is one more than the highest number among the
// ids of the form n<digits>, and 1 when there is none.
func nextID(ids map[string]bool) string {
	var highest int64
	for id := range ids {
		digits := id[min(len(assignedPrefix), len(id)):]
		if id[:len(id)-len(digits)] != assignedPrefix || digits == "" ||
			len(digits) > maxAssignedDigits || !allBytes(digits, isDigit) {
			continue
		}
		// Eighteen digits always fit an int64.
		if k, err := strconv.ParseInt(digits, 10, 64); err == nil {
			highest = max(highest, k)
		}
	}
	return assignedPrefix + strconv.FormatInt(highest+1, 10)
}

// claim gives the node an id when it has none and registers it. It fails with
// ErrDuplicateID when the id is already in use.
func claim(ids map[string]bool, n *Node) error {
	if n.ID == "" {
		n.ID = nextID(ids)
	}
	if ids[n.ID] {
		return ErrDuplicateID
	}
	ids[n.ID] = true
	return nil
}

// position returns where a node goes in a layer of n nodes: index when
// present, which must be within 0..n, and after the last node otherwise.
func position(index *int, n int) (int, error) {
	if index == nil {
		return n, nil
	}
	if *index < 0 || *index > n {
		return 0, ErrInvalidValue
	}
	return *index, nil
}

func (w *working) add(op *Op) error {
	li, ok := w.layer(op.Layer)
	if !ok {
		return ErrUnknownLayer
	}
	n, ok := decodeObject[Node](op.Value)
	if !ok {
		return ErrInvalidValue
	}
	if err := claim(w.ids(), &n); err != nil {
		return err
	}
	l := &w.doc.Layers[li]
	at, err := position(op.Index, len(l.Nodes))
	if err != nil {
		return err
	}
	l.Nodes = slices.Insert(l.Nodes, at, n)
	w.touch(n.ID)
	return nil
}

func (w *working) update(op *Op) error {
	_, n, ok := w.doc.Node(op.Node)
	if !ok {
		return ErrUnknownNode
	}
	// Ascending key order makes the first failing entry independent of the
	// iteration order of the map.
	for _, path := range slices.Sorted(maps.Keys(op.Set)) {
		if err := setPath(n, path, op.Set[path]); err != nil {
			return err
		}
	}
	if n.StyleOver != nil && *n.StyleOver == (TextStyle{}) {
		n.StyleOver = nil
	}
	w.touch(n.ID)
	return nil
}

func (w *working) move(op *Op) error {
	li, ni, ok := w.node(op.Node)
	if !ok {
		return ErrUnknownNode
	}
	dest := li
	if op.ToLayer != "" {
		if dest, ok = w.layer(op.ToLayer); !ok {
			return ErrUnknownLayer
		}
	}
	src := &w.doc.Layers[li]
	n := src.Nodes[ni]
	src.Nodes = slices.Delete(src.Nodes, ni, ni+1)
	dst := &w.doc.Layers[dest]
	at, err := position(op.Index, len(dst.Nodes))
	if err != nil {
		return err
	}
	dst.Nodes = slices.Insert(dst.Nodes, at, n)
	w.touch(n.ID)
	return nil
}

func (w *working) remove(op *Op) error {
	li, ni, ok := w.node(op.Node)
	if !ok {
		return ErrUnknownNode
	}
	l := &w.doc.Layers[li]
	l.Nodes = slices.Delete(l.Nodes, ni, ni+1)
	w.touch(op.Node)
	return nil
}

func (w *working) addLayer(op *Op) error {
	l, ok := decodeObject[Layer](op.Value)
	if !ok {
		return ErrInvalidValue
	}
	switch {
	case l.ID == "":
		l.ID = op.Layer
	case op.Layer != "" && op.Layer != l.ID:
		return ErrInvalidValue
	}
	if l.ID == "" {
		return ErrInvalidValue
	}
	ids := w.ids()
	if ids[l.ID] {
		return ErrDuplicateID
	}
	ids[l.ID] = true
	if l.Nodes == nil {
		l.Nodes = []Node{}
	}
	for i := range l.Nodes {
		if err := claim(ids, &l.Nodes[i]); err != nil {
			return err
		}
	}
	w.doc.Layers = append(w.doc.Layers, l)
	w.touch(l.ID)
	for i := range l.Nodes {
		w.touch(l.Nodes[i].ID)
	}
	return nil
}

func (w *working) removeLayer(op *Op) error {
	li, ok := w.layer(op.Layer)
	if !ok {
		return ErrUnknownLayer
	}
	l := w.doc.Layers[li]
	w.doc.Layers = slices.Delete(w.doc.Layers, li, li+1)
	w.touch(l.ID)
	for i := range l.Nodes {
		w.touch(l.Nodes[i].ID)
	}
	return nil
}

// setEntry records the key of a set_copy, set_swatch or set_style that
// succeeded.
func (w *working) setEntry(op *Op, err error) error {
	if err != nil {
		return err
	}
	w.touch(op.Key)
	return nil
}

// setEntry deletes the entry key of the map when raw is null, and otherwise
// creates it or replaces it as a whole with raw decoded strictly. Deleting a
// missing entry is ErrUnknownKey. With dropEmpty a map left empty becomes nil.
func setEntry[T any](m *map[string]T, key string, raw jsontext.Value, dropEmpty bool) error {
	if isNull(raw) {
		if _, ok := (*m)[key]; !ok {
			return ErrUnknownKey
		}
		delete(*m, key)
		if dropEmpty && len(*m) == 0 {
			*m = nil
		}
		return nil
	}
	v, ok := decodeObject[T](raw)
	if !ok {
		return ErrInvalidValue
	}
	if *m == nil {
		*m = map[string]T{}
	}
	(*m)[key] = v
	return nil
}
