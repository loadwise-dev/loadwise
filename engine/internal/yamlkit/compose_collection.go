// Port of node_modules/yaml/dist/compose/{resolve-block-map,resolve-block-seq,resolve-flow-collection}.js (npm yaml 2.9.1).
package yamlkit

import "strings"

const (
	startColumnMessage = "All mapping items must start at the same column"
	blockInFlowMessage = "Block collections are not allowed within flow collections"
)

func newMapOf(tag *Tag) *Map {
	collection := &Map{}
	if tag != nil && tag.nodeClass == nodeClassSet {
		collection.Class = MapClassSet
	}
	return collection
}

func newSeqOf(tag *Tag) *Seq {
	collection := &Seq{}
	if tag != nil && tag.nodeClass == nodeClassOMap {
		collection.Class = SeqClassOMap
	}
	return collection
}

// firstOf is `key ?? sep?.[0]`.
func firstOf(key *Token, separator []*Token) *Token {
	if key != nil {
		return key
	}
	if len(separator) > 0 {
		return separator[0]
	}
	return nil
}

func appendComment(existing string, comment string) string {
	if existing != "" {
		return existing + "\n" + comment
	}
	return comment
}

// addComment appends comment to the node's own, if there is one to add.
func addComment(base *NodeBase, comment string) {
	if comment != "" {
		base.Comment = appendComment(base.Comment, comment)
	}
}

// checkImplicitKeyPlacement reports a key without ? that is a block sequence or does not start at the map's column.
func checkImplicitKeyPlacement(key *Token, offset, mapIndent int, onError errorHandler) {
	if key == nil {
		return
	}
	if key.Type == TypeBlockSeq {
		onError(offsetPos(offset), CodeBlockAsImplicitKey, "A block sequence may not be used as an implicit map key", false)
	} else if hasIndent(key) && key.Indent != mapIndent {
		onError(offsetPos(offset), CodeBadIndent, startColumnMessage, false)
	}
}

func checkImplicitKeyLine(key *Token, start []*Token, keyProps props, onError errorHandler) {
	if keyProps.newlineAfterProp == nil && !containsNewline(key) {
		return
	}
	errorToken := key
	if errorToken == nil {
		errorToken = start[len(start)-1]
	}
	onError(tokenPos(errorToken), CodeMultilineImplicit, "Implicit keys need to be on a single line", false)
}

func resolveBlockMap(ctx *composeContext, blockMap *Token, onError errorHandler, tag *Tag) *Map {
	collection := newMapOf(tag)
	if ctx.atRoot {
		ctx.atRoot = false
	}
	offset := blockMap.Offset
	commentEnd, hasCommentEnd := 0, false
	var keys seenKeys
	for _, collItem := range blockMap.Items {
		start, key, separator, value := collItem.Start, collItem.Key, collItem.Sep, collItem.Value
		// key properties
		keyProps := resolveProps(start, propsOptions{
			indicator: TypeExplicitKeyInd, next: firstOf(key, separator), offset: offset,
			parentIndent: blockMap.Indent, startOnNewline: true,
		}, onError)
		implicitKey := keyProps.found == nil
		if implicitKey {
			checkImplicitKeyPlacement(key, offset, blockMap.Indent, onError)
			if keyProps.anchor == nil && keyProps.tag == nil && separator == nil {
				commentEnd, hasCommentEnd = keyProps.end, true
				addComment(&collection.NodeBase, keyProps.comment)
				continue
			}
			checkImplicitKeyLine(key, start, keyProps, onError)
		} else if keyProps.found.Indent != blockMap.Indent {
			onError(offsetPos(offset), CodeBadIndent, startColumnMessage, false)
		}
		// key value
		ctx.atKey = true
		keyStart := keyProps.end
		var keyNode Node
		if key != nil {
			keyNode = composeNode(ctx, key, keyProps, onError)
		} else {
			keyNode = composeEmptyNode(ctx, keyStart, start, keyProps, onError)
		}
		ctx.atKey = false
		if keys.includes(ctx.options, keyNode) {
			onError(offsetPos(keyStart), CodeDuplicateKey, "Map keys must be unique", false)
		}
		// value properties
		valueProps := resolveProps(separator, propsOptions{
			indicator: TypeMapValueInd, next: value, offset: keyNode.Base().Range[2],
			parentIndent: blockMap.Indent, startOnNewline: key == nil || key.Type == TypeBlockScalar,
		}, onError)
		offset = valueProps.end
		if implicitKey && valueProps.found != nil {
			if value != nil && value.Type == TypeBlockMap && !valueProps.hasNewline {
				onError(offsetPos(offset), CodeBlockAsImplicitKey, "Nested mappings are not allowed in compact mappings", false)
			}
			if ctx.options.Strict && keyProps.start < valueProps.found.Offset-1024 {
				onError([2]int{keyNode.Base().Range[0], keyNode.Base().Range[1]}, CodeKeyOver1024Chars,
					"The : indicator must be at most 1024 chars after the start of an implicit block mapping key", false)
			}
		}
		if valueProps.found != nil {
			// value value
			var valueNode Node
			if value != nil {
				valueNode = composeNode(ctx, value, valueProps, onError)
			} else {
				valueNode = composeEmptyNode(ctx, offset, separator, valueProps, onError)
			}
			offset = valueNode.Base().Range[2]
			collection.Items = append(collection.Items, &Pair{Key: keyNode, Value: valueNode})
		} else {
			// key with no value
			if implicitKey {
				onError([2]int{keyNode.Base().Range[0], keyNode.Base().Range[1]}, CodeMissingChar, "Implicit map keys need to be followed by map values", false)
			}
			addComment(keyNode.Base(), valueProps.comment)
			collection.Items = append(collection.Items, &Pair{Key: keyNode})
		}
	}
	// `if (commentEnd && ...)`: a commentEnd of 0 is falsy
	if hasCommentEnd && commentEnd != 0 && commentEnd < offset {
		onError(offsetPos(commentEnd), CodeImpossible, "Map comment with trailing content", false)
	}
	finishRange(&collection.NodeBase, blockMap.Offset, offset, commentEnd, hasCommentEnd)
	return collection
}

// Parser errors have an offset and source but no indent in the JS CST.
func hasIndent(token *Token) bool { return token.Type != TypeDocument && token.Type != TypeError }

func finishRange(base *NodeBase, start, end, commentEnd int, hasCommentEnd bool) {
	if !hasCommentEnd {
		commentEnd = end
	}
	base.Range = [3]int{start, end, commentEnd}
	base.HasRange = true
}

func resolveBlockSeq(ctx *composeContext, blockSeq *Token, onError errorHandler, tag *Tag) *Seq {
	collection := newSeqOf(tag)
	if ctx.atRoot {
		ctx.atRoot = false
	}
	if ctx.atKey {
		ctx.atKey = false
	}
	offset := blockSeq.Offset
	commentEnd, hasCommentEnd := 0, false
	for _, item := range blockSeq.Items {
		start, value := item.Start, item.Value
		itemProps := resolveProps(start, propsOptions{
			indicator: TypeSeqItemInd, next: value, offset: offset, parentIndent: blockSeq.Indent, startOnNewline: true,
		}, onError)
		if itemProps.found == nil && itemProps.anchor == nil && itemProps.tag == nil && value == nil {
			commentEnd, hasCommentEnd = itemProps.end, true
			if itemProps.comment != "" {
				collection.Comment = itemProps.comment
			}
			continue
		}
		if itemProps.found == nil {
			if value != nil && value.Type == TypeBlockSeq {
				onError(offsetPos(itemProps.end), CodeBadIndent, "All sequence items must start at the same column", false)
			} else {
				onError(offsetPos(offset), CodeMissingChar, "Sequence item without - indicator", false)
			}
		}
		var node Node
		if value != nil {
			node = composeNode(ctx, value, itemProps, onError)
		} else {
			node = composeEmptyNode(ctx, itemProps.end, start, itemProps, onError)
		}
		offset = node.Base().Range[2]
		collection.Items = append(collection.Items, node)
	}
	finishRange(&collection.NodeBase, blockSeq.Offset, offset, commentEnd, hasCommentEnd)
	return collection
}

func isBlock(token *Token) bool {
	return token != nil && (token.Type == TypeBlockMap || token.Type == TypeBlockSeq)
}

func resolveFlowCollection(ctx *composeContext, flowCollection *Token, onError errorHandler, tag *Tag) Node {
	isMap := flowCollection.FlowStart.Source == "{"
	flowName := "flow sequence"
	if isMap {
		flowName = "flow map"
	}
	var mapCollection *Map
	var seqCollection *Seq
	var base *NodeBase
	if isMap {
		mapCollection = newMapOf(tag)
		mapCollection.Flow = true
		base = &mapCollection.NodeBase
	} else {
		seqCollection = newSeqOf(tag)
		seqCollection.Flow = true
		base = &seqCollection.NodeBase
	}
	atRoot := ctx.atRoot
	if atRoot {
		ctx.atRoot = false
	}
	if ctx.atKey {
		ctx.atKey = false
	}
	offset := flowCollection.Offset + UTF16Length(flowCollection.FlowStart.Source)
	var keys seenKeys
	for index := 0; index < len(flowCollection.Items); index++ {
		collItem := flowCollection.Items[index]
		start, key, separator, value := collItem.Start, collItem.Key, collItem.Sep, collItem.Value
		itemProps := resolveProps(start, propsOptions{
			flow: flowName, indicator: TypeExplicitKeyInd, next: firstOf(key, separator), offset: offset,
			parentIndent: flowCollection.Indent, startOnNewline: false,
		}, onError)
		if itemProps.found == nil && itemProps.anchor == nil && itemProps.tag == nil && separator == nil && value == nil {
			if index == 0 && itemProps.comma != nil {
				onError(tokenPos(itemProps.comma), CodeUnexpectedToken, "Unexpected , in "+flowName, false)
			} else if index < len(flowCollection.Items)-1 {
				onError(offsetPos(itemProps.start), CodeUnexpectedToken, "Unexpected empty item in "+flowName, false)
			}
			addComment(base, itemProps.comment)
			offset = itemProps.end
			continue
		}
		if itemProps.found == nil && !isMap && ctx.options.Strict && containsNewline(key) {
			onError(tokenPos(key), CodeMultilineImplicit, "Implicit keys of flow sequence pairs need to be on a single line", false)
		}
		if index == 0 {
			if itemProps.comma != nil {
				onError(tokenPos(itemProps.comma), CodeUnexpectedToken, "Unexpected , in "+flowName, false)
			}
		} else {
			if itemProps.comma == nil {
				onError(offsetPos(itemProps.start), CodeMissingChar, "Missing , between "+flowName+" items", false)
			}
			if itemProps.comment != "" {
				moveCommentAfterComma(&itemProps, start, mapCollection, seqCollection)
			}
		}
		if !isMap && separator == nil && itemProps.found == nil {
			// item is a value in a seq
			// → key & sep are empty, start does not include ? or :
			var valueNode Node
			if value != nil {
				valueNode = composeNode(ctx, value, itemProps, onError)
			} else {
				valueNode = composeEmptyNode(ctx, itemProps.end, separator, itemProps, onError)
			}
			seqCollection.Items = append(seqCollection.Items, valueNode)
			offset = valueNode.Base().Range[2]
			if isBlock(value) {
				onError(rangeOf(valueNode), CodeBlockInFlow, blockInFlowMessage, false)
			}
			continue
		}
		// item is a key+value pair
		// key value
		ctx.atKey = true
		keyStart := itemProps.end
		var keyNode Node
		if key != nil {
			keyNode = composeNode(ctx, key, itemProps, onError)
		} else {
			keyNode = composeEmptyNode(ctx, keyStart, start, itemProps, onError)
		}
		if isBlock(key) {
			onError(rangeOf(keyNode), CodeBlockInFlow, blockInFlowMessage, false)
		}
		ctx.atKey = false
		// value properties
		valueProps := resolveProps(separator, propsOptions{
			flow: flowName, indicator: TypeMapValueInd, next: value, offset: keyNode.Base().Range[2],
			parentIndent: flowCollection.Indent, startOnNewline: false,
		}, onError)
		if valueProps.found != nil {
			if !isMap && itemProps.found == nil && ctx.options.Strict {
				checkFlowSeqPairKey(separator, valueProps.found, itemProps.start, onError)
			}
		} else if value != nil {
			if isSourceTokenStartingWith(value, ':') {
				onError(tokenPos(value), CodeMissingChar, "Missing space after : in "+flowName, false)
			} else {
				onError(offsetPos(valueProps.start), CodeMissingChar, "Missing , or : between "+flowName+" items", false)
			}
		}
		// value value
		var valueNode Node
		switch {
		case value != nil:
			valueNode = composeNode(ctx, value, valueProps, onError)
		case valueProps.found != nil:
			valueNode = composeEmptyNode(ctx, valueProps.end, separator, valueProps, onError)
		}
		if valueNode != nil {
			if isBlock(value) {
				onError(rangeOf(valueNode), CodeBlockInFlow, blockInFlowMessage, false)
			}
		} else {
			addComment(keyNode.Base(), valueProps.comment)
		}
		pair := &Pair{Key: keyNode, Value: valueNode}
		if isMap {
			if keys.includes(ctx.options, keyNode) {
				onError(offsetPos(keyStart), CodeDuplicateKey, "Map keys must be unique", false)
			}
			mapCollection.Items = append(mapCollection.Items, pair)
		} else {
			wrapper := &Map{Flow: true, Items: []*Pair{pair}}
			endRange := keyNode.Base().Range
			if valueNode != nil {
				endRange = valueNode.Base().Range
			}
			wrapper.Range = [3]int{keyNode.Base().Range[0], endRange[1], endRange[2]}
			wrapper.HasRange = true
			seqCollection.Items = append(seqCollection.Items, wrapper)
		}
		if valueNode != nil {
			offset = valueNode.Base().Range[2]
		} else {
			offset = valueProps.end
		}
	}
	expectedEnd := "]"
	if isMap {
		expectedEnd = "}"
	}
	var endTokens []*Token
	if len(flowCollection.End) > 0 {
		endTokens = flowCollection.End[1:]
	}
	var closing *Token
	if len(flowCollection.End) > 0 {
		closing = flowCollection.End[0]
	}
	closingPosition := offset
	if closing != nil && closing.Source == expectedEnd {
		closingPosition = closing.Offset + UTF16Length(closing.Source)
	} else {
		name := strings.ToUpper(flowName[:1]) + flowName[1:]
		var message string
		code := CodeMissingChar
		if atRoot {
			message = name + " must end with a " + expectedEnd
		} else {
			message = name + " in block collection must be sufficiently indented and end with a " + expectedEnd
			code = CodeBadIndent
		}
		onError(offsetPos(offset), code, message, false)
		if closing != nil && UTF16Length(closing.Source) != 1 {
			endTokens = append([]*Token{closing}, endTokens...)
		}
	}
	if len(endTokens) > 0 {
		comment, end := resolveEnd(endTokens, closingPosition, ctx.options.Strict, onError)
		addComment(base, comment)
		base.Range = [3]int{flowCollection.Offset, closingPosition, end}
	} else {
		base.Range = [3]int{flowCollection.Offset, closingPosition, closingPosition}
	}
	base.HasRange = true
	if isMap {
		return mapCollection
	}
	return seqCollection
}

// commentAfterComma is the comment that follows an item's comma on the same line, without its #.
func commentAfterComma(start []*Token) string {
	for _, token := range start {
		switch token.Type {
		case TypeComma, TypeSpace:
		case TypeComment:
			return token.Source[1:]
		default:
			return ""
		}
	}
	return ""
}

// moveCommentAfterComma gives the comment that follows an item's comma to the previous item.
func moveCommentAfterComma(itemProps *props, start []*Token, mapCollection *Map, seqCollection *Seq) {
	previousComment := commentAfterComma(start)
	if previousComment == "" {
		return
	}
	previousBase := lastFlowItemNode(mapCollection, seqCollection).Base()
	previousBase.Comment = appendComment(previousBase.Comment, previousComment)
	itemProps.comment = sliceFrom(itemProps.comment, len(previousComment)+1)
}

// checkFlowSeqPairKey reports the implicit key of a flow sequence pair that spans lines or is too long.
func checkFlowSeqPairKey(separator []*Token, indicator *Token, keyStart int, onError errorHandler) {
	for _, token := range separator {
		if token == indicator {
			break
		}
		if token.Type == TypeNewline {
			onError(tokenPos(token), CodeMultilineImplicit, "Implicit keys of flow sequence pairs need to be on a single line", false)
			break
		}
	}
	if keyStart < indicator.Offset-1024 {
		onError(tokenPos(indicator), CodeKeyOver1024Chars,
			"The : indicator must be at most 1024 chars after the start of an implicit flow sequence key", false)
	}
}

func rangeOf(node Node) [2]int {
	rng := node.Base().Range
	return [2]int{rng[0], rng[1]}
}

// isSourceTokenStartingWith is `'source' in value && value.source?.[0] === ch`.
func isSourceTokenStartingWith(token *Token, character byte) bool {
	switch token.Type {
	case TypeDocument, TypeBlockMap, TypeBlockSeq, TypeFlowCollection:
		return false
	}
	return token.Source != "" && token.Source[0] == character
}

// lastFlowItemNode is `prev = coll.items[last]; if isPair(prev) prev = prev.value ?? prev.key`. An empty collection
// is the TypeError of the JS, which composeNode reports as RESOURCE_EXHAUSTION.
func lastFlowItemNode(mapCollection *Map, seqCollection *Seq) Node {
	if mapCollection != nil {
		if len(mapCollection.Items) == 0 {
			panic(composeFailure{message: "Cannot read properties of undefined (reading 'comment')"})
		}
		last := mapCollection.Items[len(mapCollection.Items)-1]
		if last.Value != nil {
			return last.Value
		}
		return last.Key
	}
	if len(seqCollection.Items) == 0 {
		panic(composeFailure{message: "Cannot read properties of undefined (reading 'comment')"})
	}
	node, _ := seqCollection.Items[len(seqCollection.Items)-1].(Node)
	return node
}
