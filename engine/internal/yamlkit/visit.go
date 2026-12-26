// Port of node_modules/yaml/dist/visit.js (npm yaml 2.9.1), the synchronous half.
package yamlkit

// VisitKeyKind tells what a VisitKey holds.
type VisitKeyKind int

const (
	// VisitKeyRoot is the JS null: the root node.
	VisitKeyRoot VisitKeyKind = iota
	// VisitKeyIndex is the index of an item of a Map or a Seq.
	VisitKeyIndex
	// VisitKeyKey and VisitKeyValue are the 'key' and 'value' of a Pair.
	VisitKeyKey
	VisitKeyValue
)

// VisitKey is the `key` argument of a visitor.
type VisitKey struct {
	Kind  VisitKeyKind
	Index int
}

// VisitAction is the control a visitor returns.
type VisitAction int

const (
	// VisitContinue is `undefined`: do nothing and continue.
	VisitContinue VisitAction = iota
	// VisitSkip is `visit.SKIP`: do not visit the children of this node, continue with the next sibling.
	VisitSkip
	// VisitBreak is `visit.BREAK`: terminate the traversal completely.
	VisitBreak
	// VisitRemove is `visit.REMOVE`: remove the current node, then continue with the next one.
	VisitRemove
	// VisitReplace replaces the current node by VisitResult.Node, then continues by visiting it.
	VisitReplace
	// VisitSetIndex sets the index of the next step while iterating the items of a Map or a Seq.
	VisitSetIndex
)

// VisitResult is the return value of a visitor. Use the zero value to continue.
type VisitResult struct {
	Action VisitAction
	Node   Item
	Index  int
}

// VisitFn is a visitor: key is where the node sits, item the node (nil for a JS null), path its ancestry (the
// Document first, when visiting a Document).
type VisitFn func(key VisitKey, item Item, path []Item) VisitResult

// Visitor holds one function per node type. The most specific function that is set is used for each node:
// Map, Seq, Pair, Scalar and Alias over Collection (Map and Seq) over Value (Map, Seq and Scalar) over
// Node (Alias, Map, Seq and Scalar).
type Visitor struct {
	Alias      VisitFn
	Collection VisitFn
	Map        VisitFn
	Node       VisitFn
	Pair       VisitFn
	Scalar     VisitFn
	Seq        VisitFn
	Value      VisitFn
}

// Visit applies a visitor function to every value of the tree, including the nil ones, depth first, starting
// from root: a Document or a Node.
func Visit(root Item, visitor VisitFn) {
	visitWith(root, &visitorFunctions{all: visitor})
}

// VisitWith applies a Visitor with one function per node type.
func VisitWith(root Item, visitor Visitor) {
	visitWith(root, initVisitor(visitor))
}

type visitorFunctions struct {
	all        VisitFn
	alias      VisitFn
	mapping    VisitFn
	pair       VisitFn
	scalar     VisitFn
	sequence   VisitFn
	hasNoTypes bool
}

func initVisitor(visitor Visitor) *visitorFunctions {
	functions := &visitorFunctions{
		alias: visitor.Alias, mapping: visitor.Map, pair: visitor.Pair, scalar: visitor.Scalar, sequence: visitor.Seq,
	}
	if visitor.Collection == nil && visitor.Node == nil && visitor.Value == nil {
		return functions
	}
	functions.alias = visitor.Node
	functions.mapping = visitor.Node
	functions.scalar = visitor.Node
	functions.sequence = visitor.Node
	if visitor.Value != nil {
		functions.mapping = visitor.Value
		functions.scalar = visitor.Value
		functions.sequence = visitor.Value
	}
	if visitor.Collection != nil {
		functions.mapping = visitor.Collection
		functions.sequence = visitor.Collection
	}
	if visitor.Alias != nil {
		functions.alias = visitor.Alias
	}
	if visitor.Map != nil {
		functions.mapping = visitor.Map
	}
	if visitor.Seq != nil {
		functions.sequence = visitor.Seq
	}
	if visitor.Scalar != nil {
		functions.scalar = visitor.Scalar
	}
	functions.pair = visitor.Pair
	return functions
}

func visitWith(root Item, visitor *visitorFunctions) {
	if doc, isDocument := root.(*Document); isDocument {
		var contents Item
		if doc.Contents != nil {
			contents = doc.Contents
		}
		result := visitItem(VisitKey{}, contents, visitor, []Item{doc})
		if result.Action == VisitRemove {
			doc.Contents = nil
		}
		return
	}
	visitItem(VisitKey{}, root, visitor, nil)
}

func callVisitor(key VisitKey, item Item, visitor *visitorFunctions, path []Item) VisitResult {
	if visitor.all != nil {
		return visitor.all(key, item, path)
	}
	var function VisitFn
	switch item.(type) {
	case *Map:
		function = visitor.mapping
	case *Seq:
		function = visitor.sequence
	case *Pair:
		function = visitor.pair
	case *Scalar:
		function = visitor.scalar
	case *Alias:
		function = visitor.alias
	}
	if function == nil || isNilItem(item) {
		return VisitResult{}
	}
	return function(key, item, path)
}

// isNilItem reports an Item that holds a typed nil pointer.
func isNilItem(item Item) bool {
	switch typed := item.(type) {
	case nil:
		return true
	case *Map:
		return typed == nil
	case *Seq:
		return typed == nil
	case *Pair:
		return typed == nil
	case *Scalar:
		return typed == nil
	case *Alias:
		return typed == nil
	}
	return false
}

func extendPath(path []Item, item Item) []Item {
	extended := make([]Item, len(path)+1)
	copy(extended, path)
	extended[len(path)] = item
	return extended
}

func visitItem(key VisitKey, item Item, visitor *visitorFunctions, path []Item) VisitResult {
	result := callVisitor(key, item, visitor, path)
	if result.Action == VisitReplace && result.Node != nil && (IsNode(result.Node) || IsPair(result.Node)) {
		replaceNode(key, path, result.Node)
		return visitItem(key, result.Node, visitor, path)
	}
	if result.Action != VisitSkip && result.Action != VisitBreak && result.Action != VisitRemove {
		switch typed := item.(type) {
		case *Map:
			path = extendPath(path, typed)
			for index := 0; index < len(typed.Items); index++ {
				childResult := visitItem(VisitKey{Kind: VisitKeyIndex, Index: index}, typed.Items[index], visitor, path)
				switch childResult.Action {
				case VisitSetIndex:
					index = childResult.Index - 1
				case VisitBreak:
					return VisitResult{Action: VisitBreak}
				case VisitRemove:
					typed.Items = append(typed.Items[:index], typed.Items[index+1:]...)
					index--
				}
			}
		case *Seq:
			path = extendPath(path, typed)
			for index := 0; index < len(typed.Items); index++ {
				childResult := visitItem(VisitKey{Kind: VisitKeyIndex, Index: index}, typed.Items[index], visitor, path)
				switch childResult.Action {
				case VisitSetIndex:
					index = childResult.Index - 1
				case VisitBreak:
					return VisitResult{Action: VisitBreak}
				case VisitRemove:
					typed.Items = append(typed.Items[:index], typed.Items[index+1:]...)
					index--
				}
			}
		case *Pair:
			path = extendPath(path, typed)
			var keyItem, valueItem Item
			if typed.Key != nil {
				keyItem = typed.Key
			}
			keyResult := visitItem(VisitKey{Kind: VisitKeyKey}, keyItem, visitor, path)
			if keyResult.Action == VisitBreak {
				return VisitResult{Action: VisitBreak}
			} else if keyResult.Action == VisitRemove {
				typed.Key = nil
			}
			if typed.Value != nil {
				valueItem = typed.Value
			}
			valueResult := visitItem(VisitKey{Kind: VisitKeyValue}, valueItem, visitor, path)
			if valueResult.Action == VisitBreak {
				return VisitResult{Action: VisitBreak}
			} else if valueResult.Action == VisitRemove {
				typed.Value = nil
			}
		}
	}
	return result
}

func replaceNode(key VisitKey, path []Item, replacement Item) {
	parent := path[len(path)-1]
	switch typed := parent.(type) {
	case *Map:
		typed.Items[key.Index], _ = replacement.(*Pair)
	case *Seq:
		typed.Items[key.Index] = replacement
	case *Pair:
		node, _ := replacement.(Node)
		if key.Kind == VisitKeyKey {
			typed.Key = node
		} else {
			typed.Value = node
		}
	case *Document:
		typed.Contents, _ = replacement.(Node)
	default:
		kind := "scalar"
		if IsAlias(parent) {
			kind = "alias"
		}
		panic("Cannot replace node with " + kind + " parent")
	}
}
