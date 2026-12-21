// Port of lib/performance/contracts/openapi-yaml.ts: a YAML document as the value and locator the JSON reader gives.
package contracts

import (
	"errors"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

const (
	maxYAMLDocumentBytes = 10 * 1024 * 1024
	// Aliases share one parsed value, so every later walk visits the shared nodes once per use.
	maxYAMLExpandedNodes = 2_000_000
	// The library's work grows quadratically with the alias uses, and with anchors times aliases.
	maxYAMLAliasUses        = 20_000
	maxYAMLAnchorAliasPairs = maxYAMLAliasUses * maxYAMLAliasUses / 2
)

type yamlAnchor struct {
	node yamlkit.Node
	size float64
}

type aliasIndex struct {
	anchors       map[string]yamlAnchor
	targets       map[*yamlkit.Alias]yamlkit.Node
	aliasUses     int
	anchoredNodes int
}

// sizeOf walks in document order, so an alias finds the nearest anchor defined before it, and counts the nodes the
// value expands to.
func (x *aliasIndex) sizeOf(item yamlkit.Item) float64 {
	if alias := yamlkit.AsAlias(item); alias != nil {
		x.aliasUses++
		anchor, known := x.anchors[alias.Source]
		if known && anchor.size == 0 {
			panic(contractError{message: "Recursive YAML alias. Compare a JSON export instead."})
		}
		x.targets[alias] = anchor.node
		if known {
			return anchor.size
		}
		return 1
	}
	if pair := yamlkit.AsPair(item); pair != nil {
		return x.sizeOfNode(pair.Key) + x.sizeOfNode(pair.Value)
	}
	node, isNode := item.(yamlkit.Node)
	anchor := ""
	if isNode {
		anchor = node.Base().Anchor
	}
	// A zero size marks an anchor whose children are still being indexed.
	if anchor != "" {
		x.anchors[anchor] = yamlAnchor{node: node}
	}
	size := 1.0
	if mapping := yamlkit.AsMap(item); mapping != nil {
		for _, pair := range mapping.Items {
			size += x.sizeOf(pair)
		}
	}
	if sequence := yamlkit.AsSeq(item); sequence != nil {
		for _, child := range sequence.Items {
			size += x.sizeOf(child)
		}
	}
	if anchor != "" {
		x.anchoredNodes++
		if x.anchors[anchor].node == node {
			x.anchors[anchor] = yamlAnchor{node: node, size: size}
		}
	}
	return size
}

// sizeOfNode is sizeOf for a slot that can be empty, which counts as one.
func (x *aliasIndex) sizeOfNode(node yamlkit.Node) float64 {
	if node == nil {
		return 1
	}
	return x.sizeOf(node)
}

func (x *aliasIndex) child(node yamlkit.Node, segment string) (value yamlkit.Node, anchor yamlkit.Node, found bool) {
	if alias := yamlkit.AsAlias(node); alias != nil {
		node = x.targets[alias]
	}
	if mapping := yamlkit.AsMap(node); mapping != nil {
		for _, pair := range mapping.Items {
			if key := yamlkit.AsScalar(pair.Key); key != nil && scalarText(key.Value) == segment {
				return pair.Value, pair.Key, true
			}
		}
		return nil, nil, false
	}
	sequence := yamlkit.AsSeq(node)
	if sequence == nil {
		return nil, nil, false
	}
	index, ok := arrayIndex(segment)
	if !ok || index >= len(sequence.Items) {
		return nil, nil, false
	}
	item, ok := sequence.Items[index].(yamlkit.Node)
	return item, item, ok
}

// scalarText is String(key.value).
func scalarText(value any) string {
	if value == nil {
		return "null"
	}
	return jsString(value)
}

// yamlValues turns what toJS returns into the values of parseDocument, keeping what aliases share shared.
type yamlValues struct {
	objects map[*yamlkit.Object]record
	lists   map[*any][]any
}

func (v *yamlValues) convert(value any) any {
	switch typed := value.(type) {
	case nil:
		return null
	case *yamlkit.Object:
		if converted, ok := v.objects[typed]; ok {
			return converted
		}
		converted := newRecord()
		v.objects[typed] = converted
		for _, key := range typed.Keys() {
			item, _ := typed.Get(key)
			converted.Set(key, v.convert(item))
		}
		return converted
	case []any:
		if len(typed) == 0 {
			return []any{}
		}
		if converted, ok := v.lists[&typed[0]]; ok && len(converted) == len(typed) {
			return converted
		}
		converted := make([]any, len(typed))
		v.lists[&typed[0]] = converted
		for index, item := range typed {
			converted[index] = v.convert(item)
		}
		return converted
	case []byte:
		converted := newRecord()
		for index, item := range typed {
			converted.Set(strconv.Itoa(index), float64(item))
		}
		return converted
	case bool, float64, string:
		return typed
	case yamlkit.MergeKey:
		return null
	}
	// A !!timestamp, !!omap or !!set value is an object without own properties.
	return newRecord()
}

func yamlStart(node yamlkit.Node, fallback int) int {
	if node == nil || !node.Base().HasRange {
		return fallback
	}
	return node.Base().Range[0]
}

func readYAML(text string) (*openAPISource, error) {
	if len(text) > maxYAMLDocumentBytes {
		return nil, errors.New("YAML document is " + strconv.Itoa(len(text)) + " bytes, over the " + strconv.Itoa(maxYAMLDocumentBytes) +
			" byte limit. Compare a JSON export instead.")
	}
	if compactNesting(text) > maxNesting {
		return nil, errors.New("Maximum call stack size exceeded")
	}
	lines := &yamlkit.LineCounter{}
	options := yamlkit.NewOptions()
	options.Merge, options.PrettyErrors, options.LineCounter = true, false, lines
	document := yamlkit.ParseDocument(text, options)
	if len(document.Errors) > 0 {
		return nil, errors.New("invalid YAML: " + document.Errors[0].Message)
	}
	index := &aliasIndex{anchors: map[string]yamlAnchor{}, targets: map[*yamlkit.Alias]yamlkit.Node{}}
	expanded := index.sizeOfNode(document.Contents)
	switch {
	case index.aliasUses > maxYAMLAliasUses:
		return nil, errors.New("YAML document uses " + strconv.Itoa(index.aliasUses) + " aliases, over the " +
			strconv.Itoa(maxYAMLAliasUses) + " alias limit. Compare a JSON export instead.")
	case index.anchoredNodes*index.aliasUses > maxYAMLAnchorAliasPairs:
		return nil, errors.New("YAML document has " + strconv.Itoa(index.anchoredNodes) + " anchors and " +
			strconv.Itoa(index.aliasUses) + " aliases, over the " + strconv.Itoa(maxYAMLAnchorAliasPairs) +
			" anchor-times-alias limit. Compare a JSON export instead.")
	case expanded > maxYAMLExpandedNodes:
		return nil, errors.New("YAML aliases expand to " + jskit.NumberToString(expanded) + " nodes, over the " +
			strconv.Itoa(maxYAMLExpandedNodes) + " node limit. Compare a JSON export instead.")
	}
	unlimited := -1
	value, err := document.ToJS(&yamlkit.ToJSOptions{MaxAliasCount: &unlimited})
	if err != nil {
		return nil, err
	}
	values := &yamlValues{objects: map[*yamlkit.Object]record{}, lists: map[*any][]any{}}
	// A map key is where a reader looks for a field; a sequence item is located by its own start.
	locate := func(segments []string) position {
		node := document.Contents
		offset := yamlStart(node, 0)
		for _, segment := range segments {
			child, anchor, found := index.child(node, segment)
			if !found {
				break
			}
			node = child
			offset = yamlStart(anchor, offset)
		}
		at := lines.LinePos(offset)
		return position{line: at.Line, column: at.Column}
	}
	return &openAPISource{value: values.convert(value), locator: locate}, nil
}

// compactNesting is the most block collections one line opens. The YAML parser recurses once for each of `- - - a`,
// without the bound its composer has; nesting by indentation needs quadratically much text and stays shallow.
func compactNesting(text string) int {
	deepest, open := 0, 0
	for index := 0; index < len(text); index++ {
		switch text[index] {
		case '-', '?', ':':
			if index+1 < len(text) && (text[index+1] == ' ' || text[index+1] == '\t') {
				open++
				deepest = max(deepest, open)
				continue
			}
			open = 0
		case ' ', '\t':
		default:
			open = 0
		}
	}
	return deepest
}

// parseYAML is parseYamlOpenApi.
func parseYAML(text string) (source *openAPISource, err error) {
	if failure := contractPanic(func() { source, err = readYAML(text) }); failure != nil {
		return nil, failure
	}
	return source, err
}
