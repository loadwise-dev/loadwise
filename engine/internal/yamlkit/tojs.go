// Port of node_modules/yaml/dist/nodes/{toJS,Alias,addPairToJSMap}.js and the toJS of doc/Document.js (npm yaml 2.9.1),
// with the merge handling of schema/yaml-1.1/merge.js.
package yamlkit

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Object is a plain JavaScript object: string keys listed the way Object.keys does (array-index keys ascending,
// then the others in insertion order).
type Object struct {
	insertion []string
	values    map[string]any
}

// NewObject returns an empty object.
func NewObject() *Object { return &Object{values: map[string]any{}} }

// Set assigns a property; an existing key keeps its place.
func (object *Object) Set(key string, value any) {
	if _, exists := object.values[key]; !exists {
		object.insertion = append(object.insertion, key)
	}
	object.values[key] = value
}

// Get returns the property and whether it exists.
func (object *Object) Get(key string) (any, bool) {
	value, ok := object.values[key]
	return value, ok
}

// Has reports whether the property exists.
func (object *Object) Has(key string) bool {
	_, ok := object.values[key]
	return ok
}

// Len is the number of properties.
func (object *Object) Len() int { return len(object.insertion) }

// Keys is Object.keys(object).
func (object *Object) Keys() []string {
	var indexKeys, otherKeys []string
	for _, key := range object.insertion {
		if _, isIndex := arrayIndexOf(key); isIndex {
			indexKeys = append(indexKeys, key)
		} else {
			otherKeys = append(otherKeys, key)
		}
	}
	if len(indexKeys) == 0 {
		return object.insertion
	}
	sort.SliceStable(indexKeys, func(left, right int) bool {
		leftIndex, _ := arrayIndexOf(indexKeys[left])
		rightIndex, _ := arrayIndexOf(indexKeys[right])
		return leftIndex < rightIndex
	})
	return append(indexKeys, otherKeys...)
}

// arrayIndexOf reports the value of a property name that is an array index in its canonical spelling.
func arrayIndexOf(key string) (uint64, bool) {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	index, err := strconv.ParseUint(key, 10, 64)
	return index, err == nil && index <= 1<<32-2
}

// JSMapEntry is one entry of a JSMap.
type JSMapEntry struct {
	Key   any
	Value any
}

// JSMap is a JavaScript Map as `toJS` returns it for `!!omap`: keys of any value in insertion order. Only Set adds
// entries.
type JSMap struct {
	Entries   []JSMapEntry
	positions keyPositions
}

func (jsMap *JSMap) index(key any) int {
	if position, found := jsMap.positions[positionKey(key)]; found {
		return position
	}
	return -1
}

// keyPositions finds the keys of a JavaScript Map or Set (SameValueZero equality) by hash.
type keyPositions map[any]int

type notANumberKey struct{}

// positionKey is a Go map key that is equal when the JavaScript values are the same key: primitives by value, objects
// by identity. Arrays, buffers, symbols and dates have no identity here and never match.
func positionKey(value any) any {
	switch typed := value.(type) {
	case float64:
		if math.IsNaN(typed) {
			return notANumberKey{}
		}
	case nil, bool, string, *Object, *JSMap, *JSSet:
	default:
		return new(byte)
	}
	return value
}

func (positions *keyPositions) add(value any, position int) {
	if *positions == nil {
		*positions = keyPositions{}
	}
	(*positions)[positionKey(value)] = position
}

// Has reports whether the key is present.
func (jsMap *JSMap) Has(key any) bool { return jsMap.index(key) >= 0 }

// Set is Map.prototype.set.
func (jsMap *JSMap) Set(key any, value any) {
	if index := jsMap.index(key); index >= 0 {
		jsMap.Entries[index].Value = value
		return
	}
	jsMap.positions.add(key, len(jsMap.Entries))
	jsMap.Entries = append(jsMap.Entries, JSMapEntry{Key: key, Value: value})
}

// JSSet is a JavaScript Set as `toJS` returns it for `!!set`. Only Add adds values.
type JSSet struct {
	Values    []any
	positions keyPositions
}

// Add is Set.prototype.add.
func (jsSet *JSSet) Add(value any) {
	if _, found := jsSet.positions[positionKey(value)]; found {
		return
	}
	jsSet.positions.add(value, len(jsSet.Values))
	jsSet.Values = append(jsSet.Values, value)
}

// JSError is an exception of the JavaScript library (a ReferenceError or an Error) that ToJS reports.
type JSError struct {
	Name    string
	Message string
}

func (jsError *JSError) Error() string { return jsError.Message }

// ToJSOptions are the options of `toJS`.
type ToJSOptions struct {
	// MaxAliasCount limits the alias expansion; nil is the default 100, a negative number disables the limit and 0
	// disables alias resolution.
	MaxAliasCount *int
	// JSON is the `json` flag of `toJSON`. It is not supported: with it the JS turns `!!timestamp` dates into ISO
	// strings and `!!binary` buffers into `{ type, data }` objects, while this port keeps Timestamp and []byte.
	JSON bool
}

const defaultMaxAliasCount = 100

type anchorData struct {
	aliasCount int
	count      int
	res        any
	hasRes     bool
}

// toJSContext is the `ctx` of toJS.
type toJSContext struct {
	anchors       map[Node]*anchorData
	doc           *Document
	maxAliasCount int
	onCreate      func(res any)
}

func newToJSContext(doc *Document, options *ToJSOptions) *toJSContext {
	maxAliasCount := defaultMaxAliasCount
	if options != nil && options.MaxAliasCount != nil {
		maxAliasCount = *options.MaxAliasCount
	}
	return &toJSContext{anchors: map[Node]*anchorData{}, doc: doc, maxAliasCount: maxAliasCount}
}

func throwJS(name, message string) {
	panic(&JSError{Name: name, Message: message})
}

func recoverJSError(result *error) {
	if recovered := recover(); recovered != nil {
		jsError, ok := recovered.(*JSError)
		if !ok {
			panic(recovered)
		}
		*result = jsError
	}
}

// ToJS is `doc.toJS(options)`: nil, bool, float64, string, []any, *Object, *JSMap, *JSSet, []byte, Timestamp, or
// MergeKey; an error stands for a thrown ReferenceError or Error.
func (doc *Document) ToJS(options *ToJSOptions) (result any, err error) {
	defer recoverJSError(&err)
	ctx := newToJSContext(doc, options)
	var contents Item
	if doc.Contents != nil {
		contents = doc.Contents
	}
	return ctx.toJS(contents, ""), nil
}

// NodeToJS is `node.toJS(doc, options)`.
func NodeToJS(node Node, doc *Document, options *ToJSOptions) (result any, err error) {
	defer recoverJSError(&err)
	ctx := newToJSContext(doc, options)
	return ctx.toJS(node, ""), nil
}

func (ctx *toJSContext) toJS(item Item, arg any) any {
	if item == nil || isNilItem(item) {
		return nil
	}
	node, isNode := item.(Node)
	if !isNode || !HasAnchor(node) {
		return ctx.toJSON(item, arg)
	}
	data := &anchorData{aliasCount: 0, count: 1}
	ctx.anchors[node] = data
	ctx.onCreate = func(res any) {
		data.res = res
		data.hasRes = true
		ctx.onCreate = nil
	}
	res := ctx.toJSON(item, arg)
	if ctx.onCreate != nil {
		ctx.onCreate(res)
	}
	return res
}

func (ctx *toJSContext) created(res any) {
	if ctx.onCreate != nil {
		ctx.onCreate(res)
	}
}

func (ctx *toJSContext) toJSON(item Item, arg any) any {
	switch typed := item.(type) {
	case *Scalar:
		return typed.Value
	case *Alias:
		source := typed.resolve(ctx.doc, ctx)
		if source == nil {
			throwJS("ReferenceError", "Unresolved alias (the anchor must be set before the alias): "+typed.Source)
		}
		return ctx.anchors[source].res
	case *Map:
		return ctx.mapToJSON(typed)
	case *Seq:
		return ctx.seqToJSON(typed)
	case *Pair:
		object := NewObject()
		ctx.addPairToJSMap(&objectTarget{object: object}, typed)
		return object
	}
	return nil
}

func (ctx *toJSContext) seqToJSON(seq *Seq) any {
	if seq.Class == SeqClassOMap {
		jsMap := &JSMap{}
		ctx.created(jsMap)
		for _, item := range seq.Items {
			var key, value any
			if pair, isPair := item.(*Pair); isPair {
				key = ctx.toJS(nodeItem(pair.Key), "")
				value = ctx.toJS(nodeItem(pair.Value), key)
			} else {
				key = ctx.toJS(item, "")
			}
			if jsMap.Has(key) {
				throwJS("Error", "Ordered maps must not include duplicate keys")
			}
			jsMap.Set(key, value)
		}
		return jsMap
	}
	result := make([]any, len(seq.Items))
	ctx.created(result)
	for index, item := range seq.Items {
		result[index] = ctx.toJS(item, strconv.Itoa(index))
	}
	return result
}

func nodeItem(node Node) Item {
	if node == nil {
		return nil
	}
	return node
}

func (ctx *toJSContext) mapToJSON(mapNode *Map) any {
	if mapNode.Class == MapClassSet {
		jsSet := &JSSet{}
		ctx.created(jsSet)
		for _, pair := range mapNode.Items {
			ctx.addPairToJSMap(&setTarget{set: jsSet}, pair)
		}
		return jsSet
	}
	object := NewObject()
	ctx.created(object)
	for _, pair := range mapNode.Items {
		ctx.addPairToJSMap(&objectTarget{object: object}, pair)
	}
	return object
}

// pairTarget is the `map` argument of addPairToJSMap: an object, a Map or a Set.
type pairTarget interface {
	// setKeyed stores a value under a converted key.
	setKeyed(jsKey any, stringKey string, value any)
}

type objectTarget struct{ object *Object }
type mapTarget struct{ jsMap *JSMap }
type setTarget struct{ set *JSSet }

func (target *objectTarget) setKeyed(_ any, stringKey string, value any) {
	target.object.Set(stringKey, value)
}
func (target *mapTarget) setKeyed(jsKey any, _ string, value any) { target.jsMap.Set(jsKey, value) }
func (target *setTarget) setKeyed(jsKey any, _ string, _ any)     { target.set.Add(jsKey) }

func (ctx *toJSContext) addPairToJSMap(target pairTarget, pair *Pair) {
	keyScalar := AsScalar(pair.Key)
	switch {
	case keyScalar != nil && keyScalar.IsMergeKey:
		ctx.addMergeToJSMap(target, pair.Value)
	case ctx.isMergeKey(pair.Key):
		ctx.addMergeToJSMap(target, pair.Value)
	default:
		jsKey := ctx.toJS(nodeItem(pair.Key), "")
		switch typed := target.(type) {
		case *mapTarget:
			typed.jsMap.Set(jsKey, ctx.toJS(nodeItem(pair.Value), jsKey))
		case *setTarget:
			typed.set.Add(jsKey)
		default:
			stringKey := ctx.stringifyKey(pair.Key, jsKey)
			typed.setKeyed(jsKey, stringKey, ctx.toJS(nodeItem(pair.Value), stringKey))
		}
	}
}

// isMergeKey is `isMergeKey(ctx, key)`: a plain `<<` scalar, when the schema has the default merge tag.
func (ctx *toJSContext) isMergeKey(key Node) bool {
	scalar := AsScalar(key)
	if scalar == nil || (scalar.Type != "" && scalar.Type != ScalarPlain) {
		return false
	}
	if text, isString := scalar.Value.(string); !(isString && text == "<<") {
		if _, isSymbol := scalar.Value.(MergeKey); !isSymbol {
			return false
		}
	}
	for _, tag := range ctx.doc.Schema.Tags {
		if tag.Tag == mergeTag.Tag && tag.Default != defaultNever {
			return true
		}
	}
	return false
}

func (ctx *toJSContext) resolveAliasValue(value Node) Node {
	if alias := AsAlias(value); alias != nil {
		return alias.resolve(ctx.doc, ctx)
	}
	return value
}

func (ctx *toJSContext) addMergeToJSMap(target pairTarget, value Node) {
	source := ctx.resolveAliasValue(value)
	if seq := AsSeq(source); seq != nil {
		for _, item := range seq.Items {
			node, _ := item.(Node)
			ctx.mergeValue(target, node)
		}
		return
	}
	ctx.mergeValue(target, source)
}

func (ctx *toJSContext) mergeValue(target pairTarget, value Node) {
	source := AsMap(ctx.resolveAliasValue(value))
	if source == nil {
		throwJS("Error", "Merge sources must be maps or map aliases")
	}
	sourceMap := &JSMap{}
	ctx.created(sourceMap)
	for _, pair := range source.Items {
		ctx.addPairToJSMap(&mapTarget{jsMap: sourceMap}, pair)
	}
	for _, entry := range sourceMap.Entries {
		switch typed := target.(type) {
		case *mapTarget:
			if !typed.jsMap.Has(entry.Key) {
				typed.jsMap.Set(entry.Key, entry.Value)
			}
		case *setTarget:
			typed.set.Add(entry.Key)
		case *objectTarget:
			key := jsString(entry.Key)
			if !typed.object.Has(key) {
				typed.object.Set(key, entry.Value)
			}
		}
	}
}

// stringifyKey is `stringifyKey(key, jsKey, ctx)`: the string a value takes as a property name. Collections used
// as keys are rendered in a simplified flow form.
func (ctx *toJSContext) stringifyKey(key Node, jsKey any) string {
	switch typed := jsKey.(type) {
	case nil:
		return ""
	case bool, float64, string, MergeKey:
		return jsString(typed)
	}
	if key != nil {
		return nodeFlowString(key)
	}
	return jskit.JSONStringify(jsKey)
}

// resolve is `alias.resolve(doc, ctx)`: the last node with the anchor before the alias; nil when there is none.
func (alias *Alias) resolve(doc *Document, ctx *toJSContext) Node {
	if ctx != nil && ctx.maxAliasCount == 0 {
		throwJS("ReferenceError", "Alias resolution is disabled")
	}
	if doc.aliasTargets == nil {
		doc.indexAliases()
	}
	found := doc.aliasTargets[alias]
	if found != nil && ctx != nil {
		data := ctx.anchors[found]
		if data == nil {
			// Resolve anchors for Node.prototype.toJS()
			ctx.toJS(found, nil)
			data = ctx.anchors[found]
		}
		if data == nil || !data.hasRes {
			throwJS("ReferenceError", "This should not happen: Alias anchor was not resolved?")
		}
		if ctx.maxAliasCount >= 0 {
			data.count++
			if data.aliasCount == 0 {
				data.aliasCount = getAliasCount(doc, found, ctx.anchors)
			}
			if data.count*data.aliasCount > ctx.maxAliasCount {
				throwJS("ReferenceError", "Excessive alias count indicates a resource exhaustion attack")
			}
		}
	}
	return found
}

// indexAliases finds, in one walk, the node each alias of the document stands for: the last one before the alias that
// has its anchor. npm yaml walks the document again for every alias.
func (doc *Document) indexAliases() {
	doc.aliasTargets = map[*Alias]Node{}
	latest := map[string]Node{}
	Visit(doc, func(_ VisitKey, item Item, _ []Item) VisitResult {
		if alias := AsAlias(item); alias != nil {
			if target := latest[alias.Source]; target != nil {
				doc.aliasTargets[alias] = target
			}
		} else if HasAnchor(item) {
			node := item.(Node)
			latest[node.Base().Anchor] = node
		}
		return VisitResult{}
	})
}

// Resolve resolves the value of this alias within doc, finding the last instance of the source anchor before this
// node; nil when there is none.
func (alias *Alias) Resolve(doc *Document) Node { return alias.resolve(doc, nil) }

func getAliasCount(doc *Document, item Item, anchors map[Node]*anchorData) int {
	switch typed := item.(type) {
	case *Alias:
		source := typed.resolve(doc, nil)
		if source == nil {
			return 0
		}
		if data := anchors[source]; data != nil {
			return data.count * data.aliasCount
		}
		return 0
	case *Map:
		count := 0
		for _, pair := range typed.Items {
			if itemCount := getAliasCount(doc, pair, anchors); itemCount > count {
				count = itemCount
			}
		}
		return count
	case *Seq:
		count := 0
		for _, child := range typed.Items {
			if itemCount := getAliasCount(doc, child, anchors); itemCount > count {
				count = itemCount
			}
		}
		return count
	case *Pair:
		keyCount := getAliasCount(doc, nodeItem(typed.Key), anchors)
		valueCount := getAliasCount(doc, nodeItem(typed.Value), anchors)
		return int(math.Max(float64(keyCount), float64(valueCount)))
	case nil:
		return 1
	}
	return 1
}

// timestampString is the `!!timestamp` stringifier: the ISO form without a zero time or zero milliseconds.
func timestampString(value Timestamp) string {
	if math.IsNaN(float64(value)) {
		return ""
	}
	moment := jskitISOString(float64(value))
	moment = strings.TrimSuffix(moment, ".000Z")
	return strings.TrimSuffix(moment, "T00:00:00")
}

func jskitISOString(milliseconds float64) string {
	moment := timeFromMilliseconds(int64(milliseconds))
	return moment.Format("2006-01-02T15:04:05.000Z")
}

// nodeFlowString renders a collection used as a map key the way the stringifier of npm yaml does for the simple
// cases (`{ a: 1, b }`, `[ x, y ]`). Scalar line folding and the rarer quoting rules are not ported.
func nodeFlowString(node Node) string {
	switch typed := node.(type) {
	case *Scalar:
		return scalarFlowString(typed)
	case *Alias:
		return "*" + typed.Source
	case *Map:
		if len(typed.Items) == 0 {
			return "{}"
		}
		parts := make([]string, len(typed.Items))
		for index, pair := range typed.Items {
			key := nodeFlowString(pair.Key)
			if pair.Value == nil || isNullScalar(pair.Value) {
				parts[index] = key
			} else {
				value := nodeFlowString(pair.Value)
				if strings.Contains(value, "\n") {
					parts[index] = key + ":\n" + indentFlowLines(value)
				} else {
					parts[index] = key + ": " + value
				}
			}
		}
		return flowCollectionString("{", parts, "}")
	case *Seq:
		if len(typed.Items) == 0 {
			return "[]"
		}
		parts := make([]string, len(typed.Items))
		for index, item := range typed.Items {
			if child, isNode := item.(Node); isNode {
				parts[index] = nodeFlowString(child)
			} else if pair, isPair := item.(*Pair); isPair {
				parts[index] = nodeFlowString(pair.Key)
			}
		}
		return flowCollectionString("[", parts, "]")
	}
	return ""
}

func flowCollectionString(start string, parts []string, end string) string {
	const defaultLineWidth = 80
	line := start + " " + strings.Join(parts, ", ") + " " + end
	// npm yaml counts a separator for every item, including the final one.
	if !strings.Contains(line, "\n") && UTF16Length(line)+len(parts)-1 <= defaultLineWidth {
		return line
	}
	return start + "\n" + indentFlowLines(strings.Join(parts, ",\n")) + "\n" + end
}

func indentFlowLines(value string) string {
	const indent = "  "
	return indent + strings.ReplaceAll(value, "\n", "\n"+indent)
}

func isNullScalar(node Node) bool {
	scalar := AsScalar(node)
	return scalar != nil && scalar.Value == nil
}

func scalarFlowString(scalar *Scalar) string {
	switch typed := scalar.Value.(type) {
	case nil:
		return ""
	case string:
		if scalar.Type == ScalarQuoteDouble || (scalar.Type == ScalarQuoteSingle && strings.ContainsAny(typed, "\n\x00\x7f")) {
			return jskit.JSONStringify(typed)
		}
		if scalar.Type == ScalarQuoteSingle {
			return "'" + strings.ReplaceAll(typed, "'", "''") + "'"
		}
		if needsQuotes(typed) {
			return jskit.JSONStringify(typed)
		}
		return typed
	case Timestamp:
		return timestampString(typed)
	}
	return jsString(scalar.Value)
}

// needsQuotes reports a string that cannot be written as a plain scalar in a flow collection.
func needsQuotes(text string) bool {
	if text == "" || strings.ContainsAny(text[:1], "-?:,[]{}#&*!|>'\"%@` \t") && !(len(text) > 1 && (text[0] == '-' || text[0] == '?' || text[0] == ':') && text[1] != ' ') {
		return true
	}
	if strings.ContainsAny(text, ",[]{}\n\t") || strings.Contains(text, ": ") || strings.Contains(text, " #") ||
		strings.HasSuffix(text, ":") || strings.HasSuffix(text, " ") {
		return true
	}
	for _, tag := range coreTags {
		if tag.Test != nil && tag.Tag != StringTag && tag.Test.MatchString(text) {
			return true
		}
	}
	return false
}
