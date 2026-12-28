// Port of node_modules/yaml/dist/compose/{compose-node,compose-scalar,compose-collection,compose-doc}.js (npm yaml 2.9.1).
package yamlkit

import (
	"fmt"
	"strings"
)

// composeContext is the `ctx` of the compose functions.
type composeContext struct {
	atKey      bool
	atRoot     bool
	directives *Directives
	options    *Options
	schema     *Schema
	// depth counts the collections being composed.
	depth int
}

// maxCollectionDepth stands for the call stack of the JS, where npm yaml gives up on a collection somewhere between
// 1,000 and 2,000 levels. A Go stack overflow cannot be recovered from: it would end the process.
const maxCollectionDepth = 1000

// composeFailure stands for an exception of the JS composer that composeNode reports as RESOURCE_EXHAUSTION.
type composeFailure struct{ message string }

func composeDoc(options *Options, directives *Directives, token *Token, onError errorHandler) *Document {
	doc := newComposedDocument(options, directives)
	ctx := &composeContext{atKey: false, atRoot: true, directives: doc.Directives, options: doc.Options, schema: doc.Schema}
	next := token.Value
	if next == nil && len(token.End) > 0 {
		next = token.End[0]
	}
	docProps := resolveProps(token.Start, propsOptions{
		indicator: TypeDocStart, next: next, offset: token.Offset, parentIndent: 0, startOnNewline: true,
	}, onError)
	if docProps.found != nil {
		doc.Directives.DocStart = true
		if token.Value != nil && (token.Value.Type == TypeBlockMap || token.Value.Type == TypeBlockSeq) && !docProps.hasNewline {
			onError(offsetPos(docProps.end), CodeMissingChar, "Block collection cannot start on same line with directives-end marker", false)
		}
	}
	if token.Value != nil {
		doc.Contents = composeNode(ctx, token.Value, docProps, onError)
	} else {
		doc.Contents = composeEmptyNode(ctx, docProps.end, token.Start, docProps, onError)
	}
	contentEnd := doc.Contents.Base().Range[2]
	comment, resolvedEnd := resolveEnd(token.End, contentEnd, false, onError)
	if comment != "" {
		doc.Comment = comment
	}
	doc.Range = [3]int{token.Offset, contentEnd, resolvedEnd}
	doc.HasRange = true
	return doc
}

func composeNode(ctx *composeContext, token *Token, nodeProps props, onError errorHandler) Node {
	atKey := ctx.atKey
	var node Node
	switch token.Type {
	case TypeAlias:
		node = composeAlias(ctx, token, onError)
		if nodeProps.anchor != nil || nodeProps.tag != nil {
			onError(tokenPos(token), CodeAliasProps, "An alias node must not specify any properties", false)
		}
	case TypeScalar, TypeSingleQuoted, TypeDoubleQuoted, TypeBlockScalar:
		scalar := composeScalar(ctx, token, nodeProps.tag, onError)
		node = scalar
		if nodeProps.anchor != nil {
			scalar.Anchor = nodeProps.anchor.Source[1:]
		}
	case TypeBlockMap, TypeBlockSeq, TypeFlowCollection:
		func() {
			ctx.depth++
			defer func() {
				ctx.depth--
				// Almost certainly here due to a stack overflow
				if recovered := recover(); recovered != nil {
					failure, isFailure := recovered.(composeFailure)
					if !isFailure {
						panic(recovered)
					}
					node = nil
					onError(tokenPos(token), CodeResourceExhaustion, failure.message, false)
				}
			}()
			if ctx.depth > maxCollectionDepth {
				panic(composeFailure{message: "Maximum call stack size exceeded"})
			}
			node = composeCollection(ctx, token, nodeProps, onError)
			if nodeProps.anchor != nil {
				node.Base().Anchor = nodeProps.anchor.Source[1:]
			}
		}()
	default:
		message := "Unsupported token (type: " + string(token.Type) + ")"
		if token.Type == TypeError {
			message = token.Message
		}
		onError(tokenPos(token), CodeUnexpectedToken, message, false)
	}
	if node == nil {
		node = composeEmptyNode(ctx, token.Offset, nil, nodeProps, onError)
	}
	base := node.Base()
	if nodeProps.anchor != nil && !IsAlias(node) && base.Anchor == "" {
		onError(tokenPos(nodeProps.anchor), CodeBadAlias, "Anchor cannot be an empty string", false)
	}
	if atKey && ctx.options.StringKeys {
		scalar := AsScalar(node)
		isString := false
		if scalar != nil {
			_, isString = scalar.Value.(string)
		}
		if scalar == nil || !isString || (base.Tag != "" && base.Tag != StringTag) {
			errorToken := token
			if nodeProps.tag != nil {
				errorToken = nodeProps.tag
			}
			onError(tokenPos(errorToken), CodeNonStringKey, "With stringKeys, all keys must be strings", false)
		}
	}
	if nodeProps.spaceBefore {
		base.SpaceBefore = true
	}
	if nodeProps.comment != "" {
		if token.Type == TypeScalar && token.Source == "" {
			base.Comment = nodeProps.comment
		} else {
			base.CommentBefore = nodeProps.comment
		}
	}
	return node
}

// composeEmptyNode composes the empty scalar of a missing key or value.
func composeEmptyNode(ctx *composeContext, offset int, before []*Token, nodeProps props, onError errorHandler) Node {
	token := &Token{Type: TypeScalar, Offset: emptyScalarPosition(offset, before, -1), Indent: -1, Source: ""}
	node := composeScalar(ctx, token, nodeProps.tag, onError)
	if nodeProps.anchor != nil {
		node.Anchor = nodeProps.anchor.Source[1:]
		if node.Anchor == "" {
			onError(tokenPos(nodeProps.anchor), CodeBadAlias, "Anchor cannot be an empty string", false)
		}
	}
	if nodeProps.spaceBefore {
		node.SpaceBefore = true
	}
	if nodeProps.comment != "" {
		node.Comment = nodeProps.comment
		node.Range[2] = nodeProps.end
	}
	return node
}

func composeAlias(ctx *composeContext, token *Token, onError errorHandler) *Alias {
	alias := &Alias{Source: token.Source[1:]}
	if alias.Source == "" {
		onError(offsetPos(token.Offset), CodeBadAlias, "Alias cannot be an empty string", false)
	}
	if strings.HasSuffix(alias.Source, ":") {
		onError(offsetPos(token.Offset+UTF16Length(token.Source)-1), CodeBadAlias, "Alias ending in : is ambiguous", true)
	}
	valueEnd := token.Offset + UTF16Length(token.Source)
	comment, end := resolveEnd(token.End, valueEnd, ctx.options.Strict, onError)
	alias.Range = [3]int{token.Offset, valueEnd, end}
	alias.HasRange = true
	if comment != "" {
		alias.Comment = comment
	}
	return alias
}

func composeScalar(ctx *composeContext, token *Token, tagToken *Token, onError errorHandler) *Scalar {
	var resolution scalarResolution
	if token.Type == TypeBlockScalar {
		resolution = resolveBlockScalar(ctx, token, onError)
	} else {
		resolution = resolveFlowScalar(token, ctx.options.Strict, onError)
	}
	tagName, hasTagName := "", false
	if tagToken != nil {
		reportTag := func(message string) { onError(tokenPos(tagToken), CodeTagResolveFailed, message, false) }
		tagName, hasTagName = ctx.directives.tagName(tagToken.Source, reportTag)
	}
	errorToken := token
	if tagToken != nil {
		errorToken = tagToken
	}
	var tag *Tag
	switch {
	case ctx.options.StringKeys && ctx.atKey:
		tag = ctx.schema.stringTag
	case hasTagName && tagName != "":
		tag = findScalarTagByName(ctx.schema, resolution.value, tagName, tagToken, onError)
	case token.Type == TypeScalar:
		tag = findScalarTagByTest(ctx, resolution.value)
	default:
		tag = ctx.schema.stringTag
	}
	reportResolve := func(message string) { onError(tokenPos(errorToken), CodeTagResolveFailed, message, false) }
	scalar, err := tag.resolveScalar(resolution.value, reportResolve, ctx.options)
	if err != nil {
		reportResolve(err.Error())
		scalar = NewScalar(resolution.value)
	}
	scalar.Range = resolution.rng
	scalar.HasRange = true
	scalar.Source = resolution.value
	if resolution.typ != "" {
		scalar.Type = resolution.typ
	}
	if hasTagName && tagName != "" {
		scalar.Tag = tagName
	}
	if tag.Format != "" {
		scalar.Format = tag.Format
	}
	if resolution.comment != "" {
		scalar.Comment = resolution.comment
	}
	return scalar
}

func findScalarTagByName(schema *Schema, value string, tagName string, tagToken *Token, onError errorHandler) *Tag {
	if tagName == "!" {
		return schema.stringTag // non-specific tag
	}
	var matchWithTest []*Tag
	for _, tag := range schema.Tags {
		if tag.Collection == "" && tag.Tag == tagName {
			// `tag.default` is truthy for the merge tag's 'key' as well
			if tag.Default != defaultNever && tag.Test != nil {
				matchWithTest = append(matchWithTest, tag)
			} else {
				return tag
			}
		}
	}
	for _, tag := range matchWithTest {
		if tag.Test != nil && tag.Test.MatchString(value) {
			return tag
		}
	}
	if known := schema.KnownTags[tagName]; known != nil && known.Collection == "" {
		// Ensure that the known tag is available for stringifying,
		// but does not get used by default.
		hidden := *known
		hidden.Default = defaultNever
		hidden.Test = nil
		schema.Tags = append(schema.Tags, &hidden)
		return known
	}
	onError(tokenPos(tagToken), CodeTagResolveFailed, "Unresolved tag: "+tagName, tagName != StringTag)
	return schema.stringTag
}

func findScalarTagByTest(ctx *composeContext, value string) *Tag {
	for _, tag := range ctx.schema.Tags {
		if (tag.Default == defaultAlways || (ctx.atKey && tag.Default == defaultAtKey)) && tag.Test != nil && tag.Test.MatchString(value) {
			return tag
		}
	}
	return ctx.schema.stringTag
}

// composeCollection composes a block or flow collection, with the custom tags of the schema.
func composeCollection(ctx *composeContext, token *Token, nodeProps props, onError errorHandler) Node {
	tagToken := nodeProps.tag
	tagName, hasTagName := "", false
	if tagToken != nil {
		reportTag := func(message string) { onError(tokenPos(tagToken), CodeTagResolveFailed, message, false) }
		tagName, hasTagName = ctx.directives.tagName(tagToken.Source, reportTag)
	}
	if token.Type == TypeBlockSeq {
		anchor, newlineAfterProp := nodeProps.anchor, nodeProps.newlineAfterProp
		var lastProp *Token
		switch {
		case anchor != nil && tagToken != nil:
			if anchor.Offset > tagToken.Offset {
				lastProp = anchor
			} else {
				lastProp = tagToken
			}
		case anchor != nil:
			lastProp = anchor
		default:
			lastProp = tagToken
		}
		if lastProp != nil && (newlineAfterProp == nil || newlineAfterProp.Offset < lastProp.Offset) {
			onError(tokenPos(lastProp), CodeMissingChar, "Missing newline after block sequence props", false)
		}
	}
	expectedType := "seq"
	switch {
	case token.Type == TypeBlockMap:
		expectedType = "map"
	case token.Type == TypeBlockSeq:
		expectedType = "seq"
	case token.FlowStart != nil && token.FlowStart.Source == "{":
		expectedType = "map"
	}
	// shortcut: check if it's a generic YAMLMap or YAMLSeq
	// before jumping into the custom tag logic.
	if tagToken == nil || !hasTagName || tagName == "" || tagName == "!" ||
		(tagName == MapTag && expectedType == "map") || (tagName == SeqTag && expectedType == "seq") {
		return resolveCollection(ctx, token, onError, tagName, nil)
	}
	var tag *Tag
	for _, candidate := range ctx.schema.Tags {
		if candidate.Tag == tagName && candidate.Collection == expectedType {
			tag = candidate
			break
		}
	}
	if tag == nil {
		known := ctx.schema.KnownTags[tagName]
		if known == nil || known.Collection != expectedType {
			if known != nil {
				reportWrongCollection(known, expectedType, tagToken, onError)
			} else {
				onError(tokenPos(tagToken), CodeTagResolveFailed, "Unresolved tag: "+tagName, true)
			}
			return resolveCollection(ctx, token, onError, tagName, nil)
		}
		hidden := *known
		hidden.Default = defaultNever
		ctx.schema.Tags = append(ctx.schema.Tags, &hidden)
		tag = known
	}
	collection := resolveCollection(ctx, token, onError, tagName, tag)
	node := collection
	if tag.resolveCollection != nil {
		reportTag := func(message string) { onError(tokenPos(tagToken), CodeTagResolveFailed, message, false) }
		if resolved := tag.resolveCollection(collection, reportTag); resolved != nil {
			node = resolved
		}
	}
	base := node.Base()
	base.Range = collection.Base().Range
	base.HasRange = true
	base.Tag = tagName
	return node
}

// reportWrongCollection reports a known tag used on a collection of another kind than the one it is for.
func reportWrongCollection(known *Tag, expectedType string, tagToken *Token, onError errorHandler) {
	kind := known.Collection
	if kind == "" {
		kind = "scalar"
	}
	onError(tokenPos(tagToken), CodeBadCollectionType, fmt.Sprintf("%s used for %s collection, but expects %s", known.Tag, expectedType, kind), true)
}

func resolveCollection(ctx *composeContext, token *Token, onError errorHandler, tagName string, tag *Tag) Node {
	var collection Node
	switch token.Type {
	case TypeBlockMap:
		collection = resolveBlockMap(ctx, token, onError, tag)
	case TypeBlockSeq:
		collection = resolveBlockSeq(ctx, token, onError, tag)
	default:
		collection = resolveFlowCollection(ctx, token, onError, tag)
	}
	collectionTag := MapTag
	if IsSeq(collection) {
		collectionTag = SeqTag
	}
	// If we got a tagName matching the class, or the tag name is '!',
	// then use the tagName from the node class used to create it.
	if tagName == "!" || tagName == collectionTag {
		collection.Base().Tag = collectionTag
		return collection
	}
	if tagName != "" {
		collection.Base().Tag = tagName
	}
	return collection
}
