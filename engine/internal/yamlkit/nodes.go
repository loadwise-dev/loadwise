// Port of node_modules/yaml/dist/nodes/{identity,Node,Scalar,Alias,Pair,Collection,YAMLMap,YAMLSeq}.js (npm yaml 2.9.1).
package yamlkit

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// ScalarType is the `type` of a Scalar: how its source was written. "" is an unset type.
type ScalarType string

const (
	ScalarBlockFolded  ScalarType = "BLOCK_FOLDED"
	ScalarBlockLiteral ScalarType = "BLOCK_LITERAL"
	ScalarPlain        ScalarType = "PLAIN"
	ScalarQuoteDouble  ScalarType = "QUOTE_DOUBLE"
	ScalarQuoteSingle  ScalarType = "QUOTE_SINGLE"
)

// Item is anything `visit` reaches: a Document, a Pair or a Node.
type Item interface {
	yamlItem()
}

// Node is an Alias, a Map, a Scalar or a Seq.
type Node interface {
	Item
	// Base returns the properties every node has.
	Base() *NodeBase
}

// Collection is a Map or a Seq.
type Collection interface {
	Node
	// IsFlow reports the `flow` property.
	IsFlow() bool
	// Get is the JS `get(key, keepScalar)`; nil stands for undefined.
	Get(key any, keepScalar bool) any
	// Has is the JS `has(key)`.
	Has(key any) bool
	// ItemCount is the length of the JS `items`.
	ItemCount() int
}

// NodeBase holds the properties that every node shares. The strings are "" for the JS null or undefined
// (the composer only ever sets them to a non-empty string).
type NodeBase struct {
	// Range is `[start, valueEnd, nodeEnd]` in UTF-16 code units; HasRange is false for a node that has none.
	Range    [3]int
	HasRange bool
	// Anchor is the anchor name without the `&`.
	Anchor string
	// Tag is the resolved tag name, for example "tag:yaml.org,2002:str" or "!local".
	Tag           string
	Comment       string
	CommentBefore string
	SpaceBefore   bool
}

// Base returns the receiver, so a node type that embeds NodeBase implements Node.
func (base *NodeBase) Base() *NodeBase { return base }

// MergeKey is the Symbol('<<') value of a scalar resolved with the `!!merge` tag.
type MergeKey struct{}

// Timestamp is the Date value of a scalar resolved with the `!!timestamp` tag: milliseconds since the epoch, NaN
// for an invalid date.
type Timestamp float64

// Scalar is a YAML scalar. Value is nil (null), bool, float64, string, []byte (`!!binary`), Timestamp or MergeKey.
type Scalar struct {
	NodeBase
	Value any
	// Type is how the source was written; "" when unset.
	Type ScalarType
	// Source is the resolved text before the tag turned it into Value.
	Source string
	// Format is "OCT", "HEX" or "EXP" for the number tags that set one.
	Format string
	// MinFractionDigits is set by the float tag for a source such as `1.50`.
	MinFractionDigits int
	// IsMergeKey is the JS own property `addToJSMap` of a `!!merge` scalar.
	IsMergeKey bool
}

// NewScalar is `new Scalar(value)`.
func NewScalar(value any) *Scalar { return &Scalar{Value: value} }

// Alias is an `*anchor` reference.
type Alias struct {
	NodeBase
	// Source is the anchor name without the `*`.
	Source string
}

// Pair is a key and a value of a Map; Value is nil when the pair has no value.
type Pair struct {
	Key   Node
	Value Node
}

// MapClass tells the JS class of a Map: YAMLMap or its subclass YAMLSet.
type MapClass int

const (
	MapClassMap MapClass = iota
	MapClassSet
)

// Map is a YAMLMap (or a YAMLSet when Class is MapClassSet).
type Map struct {
	NodeBase
	Items []*Pair
	Flow  bool
	Class MapClass
}

// SeqClass tells the JS class of a Seq: YAMLSeq or its subclass YAMLOMap.
type SeqClass int

const (
	SeqClassSeq SeqClass = iota
	SeqClassOMap
)

// Seq is a YAMLSeq (or a YAMLOMap when Class is SeqClassOMap). Items are Nodes, or Pairs for `!!omap` and `!!pairs`.
type Seq struct {
	NodeBase
	Items []Item
	Flow  bool
	Class SeqClass
}

func (*Scalar) yamlItem()   {}
func (*Alias) yamlItem()    {}
func (*Pair) yamlItem()     {}
func (*Map) yamlItem()      {}
func (*Seq) yamlItem()      {}
func (*Document) yamlItem() {}

const (
	// MapTag is `YAMLMap.tagName`.
	MapTag = "tag:yaml.org,2002:map"
	// SeqTag is `YAMLSeq.tagName`.
	SeqTag = "tag:yaml.org,2002:seq"
	// StringTag is the tag of the failsafe string schema.
	StringTag = "tag:yaml.org,2002:str"
)

func IsAlias(item any) bool      { return AsAlias(item) != nil }
func IsDocument(item any) bool   { typed, _ := item.(*Document); return typed != nil }
func IsMap(item any) bool        { return AsMap(item) != nil }
func IsPair(item any) bool       { return AsPair(item) != nil }
func IsScalar(item any) bool     { return AsScalar(item) != nil }
func IsSeq(item any) bool        { return AsSeq(item) != nil }
func IsCollection(item any) bool { return IsMap(item) || IsSeq(item) }

// IsNode is `isNode`: an Alias, a Map, a Scalar or a Seq.
func IsNode(item any) bool { return IsAlias(item) || IsCollection(item) || IsScalar(item) }

// AsMap returns the Map of an Item, or nil.
func AsMap(item any) *Map {
	typed, _ := item.(*Map)
	return typed
}

// AsSeq returns the Seq of an Item, or nil.
func AsSeq(item any) *Seq {
	typed, _ := item.(*Seq)
	return typed
}

// AsScalar returns the Scalar of an Item, or nil.
func AsScalar(item any) *Scalar {
	typed, _ := item.(*Scalar)
	return typed
}

// AsAlias returns the Alias of an Item, or nil.
func AsAlias(item any) *Alias {
	typed, _ := item.(*Alias)
	return typed
}

// AsPair returns the Pair of an Item, or nil.
func AsPair(item any) *Pair {
	typed, _ := item.(*Pair)
	return typed
}

// HasAnchor is `hasAnchor`: a Scalar or a collection with a non-empty anchor.
func HasAnchor(item Item) bool {
	switch typed := item.(type) {
	case *Scalar:
		return typed != nil && typed.Anchor != ""
	case *Map:
		return typed != nil && typed.Anchor != ""
	case *Seq:
		return typed != nil && typed.Anchor != ""
	}
	return false
}

func (collection *Map) IsFlow() bool   { return collection.Flow }
func (collection *Seq) IsFlow() bool   { return collection.Flow }
func (collection *Map) ItemCount() int { return len(collection.Items) }
func (collection *Seq) ItemCount() int { return len(collection.Items) }

// strictEquals is JavaScript's `===` for the values a Scalar and a lookup key can hold.
func strictEquals(left, right any) bool {
	switch typedLeft := left.(type) {
	case nil:
		return right == nil
	case bool:
		typedRight, ok := right.(bool)
		return ok && typedLeft == typedRight
	case float64:
		typedRight, ok := right.(float64)
		return ok && typedLeft == typedRight
	case string:
		typedRight, ok := right.(string)
		return ok && typedLeft == typedRight
	case Node:
		typedRight, ok := right.(Node)
		return ok && typedLeft == typedRight
	}
	// Symbols, dates and buffers compare by identity in JavaScript; two parsed values are never the same object.
	return false
}

// normalizeKey turns the Go number types into the float64 a JS number is.
func normalizeKey(key any) any {
	switch typed := key.(type) {
	case int:
		return float64(typed)
	case int32:
		return float64(typed)
	case int64:
		return float64(typed)
	case uint:
		return float64(typed)
	}
	return key
}

// findPair is `findPair(items, key)` of YAMLMap.js.
func findPair(items []*Pair, key any) *Pair {
	key = normalizeKey(key)
	comparable := key
	if scalar := AsScalar(key); scalar != nil {
		comparable = scalar.Value
	}
	for _, pair := range items {
		if pair == nil {
			continue
		}
		var pairKey any
		if pair.Key != nil {
			pairKey = pair.Key
		}
		if strictEquals(pairKey, key) || strictEquals(pairKey, comparable) {
			return pair
		}
		if scalar := AsScalar(pair.Key); scalar != nil && strictEquals(scalar.Value, comparable) {
			return pair
		}
	}
	return nil
}

func nodeOrNil(node Node) any {
	if node == nil {
		return nil
	}
	return node
}

// Get is YAMLMap's `get(key, keepScalar)` (YAMLSet's for a set): the value of the pair, unwrapped from its Scalar
// unless keepScalar; nil when undefined or null.
func (collection *Map) Get(key any, keepScalar bool) any {
	if collection.Class == MapClassSet {
		pair := findPair(collection.Items, key)
		if pair == nil {
			return nil
		}
		if keepScalar {
			return pair
		}
		if scalar := AsScalar(pair.Key); scalar != nil {
			return scalar.Value
		}
		return nodeOrNil(pair.Key)
	}
	pair := findPair(collection.Items, key)
	if pair == nil || pair.Value == nil {
		return nil
	}
	if scalar := AsScalar(pair.Value); scalar != nil && !keepScalar {
		return scalar.Value
	}
	return pair.Value
}

// GetNode is Get(key, true) as a Node: the value node of the pair, nil when there is none.
func (collection *Map) GetNode(key any) Node {
	node, _ := collection.Get(key, true).(Node)
	return node
}

// Has is `has(key)`.
func (collection *Map) Has(key any) bool { return findPair(collection.Items, key) != nil }

// asItemIndex is `asItemIndex(key)` of YAMLSeq.js; ok is false for the JS null.
func asItemIndex(key any) (int, bool) {
	key = normalizeKey(key)
	if scalar := AsScalar(key); scalar != nil {
		key = scalar.Value
	}
	if text, isString := key.(string); isString && text != "" {
		number, valid := jskit.ToNumber(text)
		if !valid {
			number = math.NaN()
		}
		key = number
	}
	number, isNumber := key.(float64)
	if !isNumber || number != math.Trunc(number) || math.IsInf(number, 0) || number < 0 || number > math.MaxInt32 {
		return 0, false
	}
	return int(number), true
}

// Get is YAMLSeq's `get(key, keepScalar)`.
func (collection *Seq) Get(key any, keepScalar bool) any {
	if collection.Class == SeqClassOMap {
		return (&Map{Items: omapPairs(collection)}).Get(key, keepScalar)
	}
	index, ok := asItemIndex(key)
	if !ok || index >= len(collection.Items) {
		return nil
	}
	item := collection.Items[index]
	if scalar := AsScalar(item); scalar != nil && !keepScalar {
		return scalar.Value
	}
	if item == nil {
		return nil
	}
	return item
}

// Has is `has(key)`.
func (collection *Seq) Has(key any) bool {
	if collection.Class == SeqClassOMap {
		return findPair(omapPairs(collection), key) != nil
	}
	index, ok := asItemIndex(key)
	return ok && index < len(collection.Items)
}

// GetIn is Collection's `getIn(path, keepScalar)`.
func GetIn(collection Collection, path []any, keepScalar bool) any {
	if len(path) == 0 {
		// `this.get(undefined, true)` finds nothing
		return nil
	}
	node := collection.Get(path[0], true)
	if len(path) == 1 {
		if scalar := AsScalar(node); scalar != nil && !keepScalar {
			return scalar.Value
		}
		return node
	}
	if next, ok := node.(Collection); ok {
		return GetIn(next, path[1:], keepScalar)
	}
	return nil
}

// HasIn is Collection's `hasIn(path)`.
func HasIn(collection Collection, path []any) bool {
	if len(path) == 0 {
		return false
	}
	if len(path) == 1 {
		return collection.Has(path[0])
	}
	if next, ok := collection.Get(path[0], true).(Collection); ok {
		return HasIn(next, path[1:])
	}
	return false
}

// HasAllNullValues is Collection's `hasAllNullValues(allowScalar)`.
func HasAllNullValues(collection Collection, allowScalar bool) bool {
	switch typed := collection.(type) {
	case *Map:
		for _, pair := range typed.Items {
			if !pairHasNullValue(pair, allowScalar) {
				return false
			}
		}
	case *Seq:
		for _, item := range typed.Items {
			pair, ok := item.(*Pair)
			if !ok || !pairHasNullValue(pair, allowScalar) {
				return false
			}
		}
	}
	return true
}

func pairHasNullValue(pair *Pair, allowScalar bool) bool {
	if pair.Value == nil {
		return true
	}
	scalar := AsScalar(pair.Value)
	return allowScalar && scalar != nil && scalar.Value == nil && scalar.CommentBefore == "" && scalar.Comment == "" && scalar.Tag == ""
}

// omapPairs returns the Pair items of a `!!omap`, which YAMLOMap reads with YAMLMap's methods.
func omapPairs(collection *Seq) []*Pair {
	pairs := make([]*Pair, 0, len(collection.Items))
	for _, item := range collection.Items {
		if pair, ok := item.(*Pair); ok {
			pairs = append(pairs, pair)
		}
	}
	return pairs
}
