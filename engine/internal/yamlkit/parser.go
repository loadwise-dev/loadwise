// Port of node_modules/yaml/dist/parse/parser.js (npm yaml 2.9.1).
package yamlkit

import "strings"

func includesToken(list []*Token, tokenType TokenType) bool {
	for _, token := range list {
		if token.Type == tokenType {
			return true
		}
	}
	return false
}

func findNonEmptyIndex(list []*Token) int {
	for index, token := range list {
		switch token.Type {
		case TypeSpace, TypeComment, TypeNewline:
		default:
			return index
		}
	}
	return -1
}

func isFlowToken(token *Token) bool {
	if token == nil {
		return false
	}
	switch token.Type {
	case TypeAlias, TypeScalar, TypeSingleQuoted, TypeDoubleQuoted, TypeFlowCollection:
		return true
	}
	return false
}

// getPrevProps returns a pointer to the array the JS returns, so that getFirstKeyStartProps can splice it.
func getPrevProps(parent *Token) *[]*Token {
	switch parent.Type {
	case TypeDocument:
		return &parent.Start
	case TypeBlockMap:
		item := parent.Items[len(parent.Items)-1]
		if item.Sep != nil {
			return &item.Sep
		}
		return &item.Start
	case TypeBlockSeq:
		return &parent.Items[len(parent.Items)-1].Start
	}
	empty := []*Token{}
	return &empty
}

// cloneTokens copies a token slice so that a spliced-off tail does not share its backing array.
func cloneTokens(tokens []*Token) []*Token {
	return append([]*Token{}, tokens...)
}

// splice is `array.splice(from, array.length)`: it removes and returns the tail.
func splice(list *[]*Token, from int) []*Token {
	tail := cloneTokens((*list)[from:])
	*list = (*list)[:from]
	return tail
}

// getFirstKeyStartProps: note that it modifies the input array.
func getFirstKeyStartProps(prev *[]*Token) []*Token {
	if len(*prev) == 0 {
		return []*Token{}
	}
	index := len(*prev)
loop:
	for {
		index--
		if index < 0 {
			break
		}
		switch (*prev)[index].Type {
		case TypeDocStart, TypeExplicitKeyInd, TypeMapValueInd, TypeSeqItemInd, TypeNewline:
			break loop
		}
	}
	for {
		index++
		if index < len(*prev) && (*prev)[index].Type == TypeSpace {
			continue
		}
		break
	}
	return splice(prev, index)
}

// fixFlowSeqItems moves the items of a flow sequence that have a `sep` but neither a value nor an
// indicator into the key's end.
func fixFlowSeqItems(collection *Token) {
	if collection.FlowStart.Type != TypeFlowSeqStart {
		return
	}
	for _, item := range collection.Items {
		if item.Sep != nil &&
			item.Value == nil &&
			!includesToken(item.Start, TypeExplicitKeyInd) &&
			!includesToken(item.Sep, TypeMapValueInd) {
			if item.Key != nil {
				item.Value = item.Key
			}
			item.HasKey = false
			item.Key = nil
			switch {
			case !isFlowToken(item.Value):
				item.Start = append(item.Start, item.Sep...)
			case item.Value.End != nil:
				item.Value.End = append(item.Value.End, item.Sep...)
			default:
				item.Value.End = item.Sep
			}
			item.Sep = nil
		}
	}
}

// Parser is a YAML concrete syntax tree (CST) parser. Tokens are passed to the emit function of Parse in
// the order the JS generator yields them.
type Parser struct {
	// atNewLine: if true, space and sequence indicators count as indentation.
	atNewLine bool
	// atScalar: if true, the next token is a scalar value.
	atScalar bool
	// indent is the current indentation level.
	indent int
	// offset is the current offset since the start of parsing, in UTF-16 code units.
	offset int
	// onKeyLine: on the same line with a block map key.
	onKeyLine bool
	// stack: the top indicates the node that's currently being built.
	stack []*Token
	// source and tokenType are those of the current token, set in next().
	source    string
	tokenType TokenType
	lexer     *Lexer
	onNewLine func(offset int)
	emit      func(*Token)
}

// NewParser returns a parser. If onNewLine is not nil, it is called separately with the start position
// of each new line (in Parse, including the start of input).
func NewParser(onNewLine func(offset int)) *Parser {
	return &Parser{atNewLine: true, lexer: NewLexer(), onNewLine: onNewLine}
}

// Parse parses source as a YAML stream. If incomplete, a part of the last line may be left as a buffer
// for the next call.
//
// Errors are not thrown, but emitted as tokens of type TypeError.
func (parser *Parser) Parse(source string, incomplete bool, emit func(*Token)) {
	parser.emit = emit
	if parser.onNewLine != nil && parser.offset == 0 {
		parser.onNewLine(0)
	}
	parser.lexer.Lex(source, incomplete, parser.next)
	if !incomplete {
		parser.end()
	}
}

// ParseAll runs Parse on a complete source and returns the tokens.
func ParseAll(source string, onNewLine func(offset int)) []*Token {
	var tokens []*Token
	NewParser(onNewLine).Parse(source, false, func(token *Token) { tokens = append(tokens, token) })
	return tokens
}

// next advances the parser by the source of one lexical token.
func (parser *Parser) next(source string) {
	parser.source = source
	if parser.atScalar {
		parser.atScalar = false
		parser.step()
		parser.offset += UTF16Length(source)
		return
	}
	tokenType := TokenTypeOf(source)
	if tokenType == "" {
		message := "Not a YAML token: " + source
		parser.pop(&Token{Type: TypeError, Offset: parser.offset, Message: message, Source: source})
		parser.offset += UTF16Length(source)
	} else if tokenType == TypeScalar {
		parser.atNewLine = false
		parser.atScalar = true
		parser.tokenType = TypeScalar
	} else {
		parser.tokenType = tokenType
		parser.step()
		length := UTF16Length(source)
		switch tokenType {
		case TypeNewline:
			parser.atNewLine = true
			parser.indent = 0
			if parser.onNewLine != nil {
				parser.onNewLine(parser.offset + length)
			}
		case TypeSpace:
			if parser.atNewLine && source[0] == ' ' {
				parser.indent += length
			}
		case TypeExplicitKeyInd, TypeMapValueInd, TypeSeqItemInd:
			if parser.atNewLine {
				parser.indent += length
			}
		case TypeDocMode, TypeFlowErrorEnd:
			return
		default:
			parser.atNewLine = false
		}
		parser.offset += length
	}
}

// end is called at the end of input to push out any remaining constructions.
func (parser *Parser) end() {
	for len(parser.stack) > 0 {
		parser.pop(nil)
	}
}

func (parser *Parser) sourceToken() *Token {
	return &Token{Type: parser.tokenType, Offset: parser.offset, Indent: parser.indent, Source: parser.source}
}

func (parser *Parser) step() {
	top := parser.peek(1)
	if parser.tokenType == TypeDocEnd && (top == nil || top.Type != TypeDocEnd) {
		for len(parser.stack) > 0 {
			parser.pop(nil)
		}
		parser.stack = append(parser.stack, &Token{Type: TypeDocEnd, Offset: parser.offset, Source: parser.source})
		return
	}
	if top == nil {
		parser.stream()
		return
	}
	switch top.Type {
	case TypeDocument:
		parser.document(top)
		return
	case TypeAlias, TypeScalar, TypeSingleQuoted, TypeDoubleQuoted:
		parser.scalar(top)
		return
	case TypeBlockScalar:
		parser.blockScalar(top)
		return
	case TypeBlockMap:
		parser.blockMap(top)
		return
	case TypeBlockSeq:
		parser.blockSequence(top)
		return
	case TypeFlowCollection:
		parser.flowCollection(top)
		return
	case TypeDocEnd:
		parser.documentEnd(top)
		return
	}
	parser.pop(nil)
}

// peek is `this.stack[this.stack.length - n]`, nil when out of range.
func (parser *Parser) peek(n int) *Token {
	index := len(parser.stack) - n
	if index < 0 || index >= len(parser.stack) {
		return nil
	}
	return parser.stack[index]
}

func (parser *Parser) pop(errorToken *Token) {
	token := errorToken
	if token == nil {
		if len(parser.stack) > 0 {
			token = parser.stack[len(parser.stack)-1]
			parser.stack = parser.stack[:len(parser.stack)-1]
		}
	}
	if token == nil {
		parser.emit(&Token{Type: TypeError, Offset: parser.offset, Source: "", Message: "Tried to pop an empty stack"})
		return
	}
	if len(parser.stack) == 0 {
		parser.emit(token)
		return
	}
	top := parser.peek(1)
	if token.Type == TypeBlockScalar {
		// Block scalars use their parent rather than header indent
		token.Indent = top.Indent // documents and doc-ends carry no indent: zero
	} else if token.Type == TypeFlowCollection && top.Type == TypeDocument {
		// Ignore all indent for top-level flow collections
		token.Indent = 0
	}
	if token.Type == TypeFlowCollection {
		fixFlowSeqItems(token)
	}
	switch top.Type {
	case TypeDocument:
		top.Value = token
	case TypeBlockScalar:
		top.Props = append(top.Props, token) // error
	case TypeBlockMap:
		item := top.Items[len(top.Items)-1]
		if item.Value != nil {
			top.Items = append(top.Items, &CollectionItem{Start: []*Token{}, HasKey: true, Key: token, Sep: []*Token{}})
			parser.onKeyLine = true
			return
		} else if item.Sep != nil {
			item.Value = token
		} else {
			item.HasKey = true
			item.Key = token
			item.Sep = []*Token{}
			parser.onKeyLine = !item.ExplicitKey
			return
		}
	case TypeBlockSeq:
		item := top.Items[len(top.Items)-1]
		if item.Value != nil {
			top.Items = append(top.Items, &CollectionItem{Start: []*Token{}, Value: token})
		} else {
			item.Value = token
		}
	case TypeFlowCollection:
		var item *CollectionItem
		if len(top.Items) > 0 {
			item = top.Items[len(top.Items)-1]
		}
		if item == nil || item.Value != nil {
			top.Items = append(top.Items, &CollectionItem{Start: []*Token{}, HasKey: true, Key: token, Sep: []*Token{}})
		} else if item.Sep != nil {
			item.Value = token
		} else {
			item.HasKey = true
			item.Key = token
			item.Sep = []*Token{}
		}
		return
	default:
		parser.pop(nil)
		parser.pop(token)
	}
	if (top.Type == TypeDocument || top.Type == TypeBlockMap || top.Type == TypeBlockSeq) &&
		(token.Type == TypeBlockMap || token.Type == TypeBlockSeq) {
		var last *CollectionItem
		if len(token.Items) > 0 {
			last = token.Items[len(token.Items)-1]
		}
		if last != nil &&
			last.Sep == nil &&
			last.Value == nil &&
			len(last.Start) > 0 &&
			findNonEmptyIndex(last.Start) == -1 &&
			(token.Indent == 0 || everyCommentIndented(last.Start, token.Indent)) {
			if top.Type == TypeDocument {
				top.End = last.Start
			} else {
				top.Items = append(top.Items, &CollectionItem{Start: last.Start})
			}
			token.Items = token.Items[:len(token.Items)-1]
		}
	}
}

// everyCommentIndented is `start.every(st => st.type !== 'comment' || st.indent < indent)`.
func everyCommentIndented(start []*Token, indent int) bool {
	for _, token := range start {
		if token.Type == TypeComment && token.Indent >= indent {
			return false
		}
	}
	return true
}

func (parser *Parser) stream() {
	switch parser.tokenType {
	case TypeDirectiveLine:
		parser.emit(&Token{Type: TypeDirective, Offset: parser.offset, Source: parser.source})
		return
	case TypeByteOrderMark, TypeSpace, TypeComment, TypeNewline:
		parser.emit(parser.sourceToken())
		return
	case TypeDocMode, TypeDocStart:
		document := &Token{Type: TypeDocument, Offset: parser.offset, Start: []*Token{}}
		if parser.tokenType == TypeDocStart {
			document.Start = append(document.Start, parser.sourceToken())
		}
		parser.stack = append(parser.stack, document)
		return
	}
	parser.emit(&Token{
		Type:    TypeError,
		Offset:  parser.offset,
		Message: "Unexpected " + string(parser.tokenType) + " token in YAML stream",
		Source:  parser.source,
	})
}

func (parser *Parser) document(document *Token) {
	if document.Value != nil {
		parser.lineEnd(document)
		return
	}
	switch parser.tokenType {
	case TypeDocStart:
		if findNonEmptyIndex(document.Start) != -1 {
			parser.pop(nil)
			parser.step()
		} else {
			document.Start = append(document.Start, parser.sourceToken())
		}
		return
	case TypeAnchor, TypeTag, TypeSpace, TypeComment, TypeNewline:
		document.Start = append(document.Start, parser.sourceToken())
		return
	}
	blockValue := parser.startBlockValue(document)
	if blockValue != nil {
		parser.stack = append(parser.stack, blockValue)
	} else {
		parser.emit(&Token{
			Type:    TypeError,
			Offset:  parser.offset,
			Message: "Unexpected " + string(parser.tokenType) + " token in YAML document",
			Source:  parser.source,
		})
	}
}

func (parser *Parser) scalar(scalar *Token) {
	if parser.tokenType != TypeMapValueInd {
		parser.lineEnd(scalar)
		return
	}
	prev := getPrevProps(parser.peek(2))
	start := getFirstKeyStartProps(prev)
	var sep []*Token
	if scalar.End != nil {
		sep = append(scalar.End, parser.sourceToken())
		scalar.End = nil
	} else {
		sep = []*Token{parser.sourceToken()}
	}
	blockMap := &Token{
		Type:   TypeBlockMap,
		Offset: scalar.Offset,
		Indent: scalar.Indent,
		Items:  []*CollectionItem{{Start: start, HasKey: true, Key: scalar, Sep: sep}},
	}
	parser.onKeyLine = true
	parser.stack[len(parser.stack)-1] = blockMap
}

func (parser *Parser) blockScalar(scalar *Token) {
	switch parser.tokenType {
	case TypeSpace, TypeComment, TypeNewline:
		scalar.Props = append(scalar.Props, parser.sourceToken())
		return
	case TypeScalar:
		scalar.Source = parser.source
		// block-scalar source includes trailing newline
		parser.atNewLine = true
		parser.indent = 0
		if parser.onNewLine != nil {
			parser.reportNewLines()
		}
		parser.pop(nil)
		return
	}
	parser.pop(nil)
	parser.step()
}

// reportNewLines calls onNewLine for each newline of the current source, as a UTF-16 offset. The UTF-16
// length is summed line by line so that a long block scalar stays linear.
func (parser *Parser) reportNewLines() {
	lineStart := 0
	units := 0
	newline := strings.IndexByte(parser.source, '\n') + 1
	for newline != 0 {
		units += UTF16Length(parser.source[lineStart:newline])
		lineStart = newline
		parser.onNewLine(parser.offset + units)
		found := strings.IndexByte(parser.source[newline:], '\n')
		if found == -1 {
			break
		}
		newline += found + 1
	}
}

func lastToken(list []*Token) *Token {
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

// joinIndentedComment moves a comment indented past its collection, with the blank lines before it, from the last
// item to the end of the previous item's value. It reports whether it did.
func (parser *Parser) joinIndentedComment(collection *Token, item *CollectionItem) bool {
	if !parser.atIndentedComment(item.Start, collection.Indent) || len(collection.Items) < 2 {
		return false
	}
	previous := collection.Items[len(collection.Items)-2]
	if previous.Value == nil || previous.Value.End == nil {
		return false
	}
	end := append(previous.Value.End, item.Start...)
	previous.Value.End = append(end, parser.sourceToken())
	collection.Items = collection.Items[:len(collection.Items)-1]
	return true
}

// secondNewline is the index of the second newline of separator that no other content follows, -1 without one.
func secondNewline(separator []*Token, mapIndent int) int {
	var newlines []int
	for index, token := range separator {
		switch token.Type {
		case TypeNewline:
			newlines = append(newlines, index)
		case TypeSpace:
		case TypeComment:
			if token.Indent > mapIndent {
				newlines = newlines[:0]
			}
		default:
			newlines = newlines[:0]
		}
	}
	if len(newlines) < 2 {
		return -1
	}
	return newlines[1]
}

func (parser *Parser) blockMap(blockMap *Token) {
	item := blockMap.Items[len(blockMap.Items)-1]
	// item.Sep is non-nil if the pair already has a key or : separator
	switch parser.tokenType {
	case TypeNewline:
		parser.onKeyLine = false
		if item.Value != nil {
			end := item.Value.End
			last := lastToken(end)
			if last != nil && last.Type == TypeComment {
				item.Value.End = append(end, parser.sourceToken())
			} else {
				blockMap.Items = append(blockMap.Items, &CollectionItem{Start: []*Token{parser.sourceToken()}})
			}
		} else if item.Sep != nil {
			item.Sep = append(item.Sep, parser.sourceToken())
		} else {
			item.Start = append(item.Start, parser.sourceToken())
		}
		return
	case TypeSpace, TypeComment:
		if item.Value != nil {
			blockMap.Items = append(blockMap.Items, &CollectionItem{Start: []*Token{parser.sourceToken()}})
		} else if item.Sep != nil {
			item.Sep = append(item.Sep, parser.sourceToken())
		} else {
			if parser.joinIndentedComment(blockMap, item) {
				return
			}
			item.Start = append(item.Start, parser.sourceToken())
		}
		return
	}
	if parser.indent >= blockMap.Indent {
		atMapIndent := !parser.onKeyLine && parser.indent == blockMap.Indent
		atNextItem := atMapIndent &&
			(item.Sep != nil || item.ExplicitKey) &&
			parser.tokenType != TypeSeqItemInd
		// For empty nodes, assign newline-separated not indented empty tokens to following node
		start := []*Token{}
		if atNextItem && item.Sep != nil && item.Value == nil {
			if from := secondNewline(item.Sep, blockMap.Indent); from != -1 {
				start = splice(&item.Sep, from)
			}
		}
		switch parser.tokenType {
		case TypeAnchor, TypeTag:
			if atNextItem || item.Value != nil {
				start = append(start, parser.sourceToken())
				blockMap.Items = append(blockMap.Items, &CollectionItem{Start: start})
				parser.onKeyLine = true
			} else if item.Sep != nil {
				item.Sep = append(item.Sep, parser.sourceToken())
			} else {
				item.Start = append(item.Start, parser.sourceToken())
			}
			return
		case TypeExplicitKeyInd:
			if item.Sep == nil && !item.ExplicitKey {
				item.Start = append(item.Start, parser.sourceToken())
				item.ExplicitKey = true
			} else if atNextItem || item.Value != nil {
				start = append(start, parser.sourceToken())
				blockMap.Items = append(blockMap.Items, &CollectionItem{Start: start, ExplicitKey: true})
			} else {
				parser.stack = append(parser.stack, &Token{
					Type:   TypeBlockMap,
					Offset: parser.offset,
					Indent: parser.indent,
					Items:  []*CollectionItem{{Start: []*Token{parser.sourceToken()}, ExplicitKey: true}},
				})
			}
			parser.onKeyLine = true
			return
		case TypeMapValueInd:
			parser.blockMapValueIndicator(blockMap, item, start, atNextItem)
			return
		case TypeAlias, TypeScalar, TypeSingleQuoted, TypeDoubleQuoted:
			flowScalar := parser.flowScalar(parser.tokenType)
			if atNextItem || item.Value != nil {
				blockMap.Items = append(blockMap.Items, &CollectionItem{Start: start, HasKey: true, Key: flowScalar, Sep: []*Token{}})
				parser.onKeyLine = true
			} else if item.Sep != nil {
				parser.stack = append(parser.stack, flowScalar)
			} else {
				item.HasKey = true
				item.Key = flowScalar
				item.Sep = []*Token{}
				parser.onKeyLine = true
			}
			return
		default:
			blockValue := parser.startBlockValue(blockMap)
			if blockValue != nil {
				isSequence := blockValue.Type == TypeBlockSeq
				if isSequence && !item.ExplicitKey && item.Sep != nil && !includesToken(item.Sep, TypeNewline) {
					parser.pop(&Token{
						Type:    TypeError,
						Offset:  parser.offset,
						Message: "Unexpected block-seq-ind on same line with key",
						Source:  parser.source,
					})
					return
				}
				if !isSequence && atMapIndent {
					blockMap.Items = append(blockMap.Items, &CollectionItem{Start: start})
				}
				parser.stack = append(parser.stack, blockValue)
				return
			}
		}
	}
	parser.pop(nil)
	parser.step()
}

// blockMapValueIndicator handles a : in a block map; item is the map's last one and start holds the tokens of the
// next item.
func (parser *Parser) blockMapValueIndicator(blockMap *Token, item *CollectionItem, start []*Token, atNextItem bool) {
	if item.ExplicitKey {
		if item.Sep == nil {
			if includesToken(item.Start, TypeNewline) {
				item.HasKey = true
				item.Key = nil
				item.Sep = []*Token{parser.sourceToken()}
			} else {
				itemStart := getFirstKeyStartProps(&item.Start)
				parser.stack = append(parser.stack, &Token{
					Type:   TypeBlockMap,
					Offset: parser.offset,
					Indent: parser.indent,
					Items:  []*CollectionItem{{Start: itemStart, HasKey: true, Key: nil, Sep: []*Token{parser.sourceToken()}}},
				})
			}
		} else if item.Value != nil {
			blockMap.Items = append(blockMap.Items, &CollectionItem{Start: []*Token{}, HasKey: true, Key: nil, Sep: []*Token{parser.sourceToken()}})
		} else if includesToken(item.Sep, TypeMapValueInd) {
			parser.stack = append(parser.stack, &Token{
				Type:   TypeBlockMap,
				Offset: parser.offset,
				Indent: parser.indent,
				Items:  []*CollectionItem{{Start: start, HasKey: true, Key: nil, Sep: []*Token{parser.sourceToken()}}},
			})
		} else if isFlowToken(item.Key) && !includesToken(item.Sep, TypeNewline) {
			itemStart := getFirstKeyStartProps(&item.Start)
			key := item.Key
			sep := item.Sep
			sep = append(sep, parser.sourceToken())
			item.HasKey = false
			item.Key = nil
			item.Sep = nil
			parser.stack = append(parser.stack, &Token{
				Type:   TypeBlockMap,
				Offset: parser.offset,
				Indent: parser.indent,
				Items:  []*CollectionItem{{Start: itemStart, HasKey: true, Key: key, Sep: sep}},
			})
		} else if len(start) > 0 {
			// Not actually at next item
			joined := append(cloneTokens(item.Sep), start...)
			item.Sep = append(joined, parser.sourceToken())
		} else {
			item.Sep = append(item.Sep, parser.sourceToken())
		}
	} else {
		if item.Sep == nil {
			item.HasKey = true
			item.Key = nil
			item.Sep = []*Token{parser.sourceToken()}
		} else if item.Value != nil || atNextItem {
			blockMap.Items = append(blockMap.Items, &CollectionItem{Start: start, HasKey: true, Key: nil, Sep: []*Token{parser.sourceToken()}})
		} else if includesToken(item.Sep, TypeMapValueInd) {
			parser.stack = append(parser.stack, &Token{
				Type:   TypeBlockMap,
				Offset: parser.offset,
				Indent: parser.indent,
				Items:  []*CollectionItem{{Start: []*Token{}, HasKey: true, Key: nil, Sep: []*Token{parser.sourceToken()}}},
			})
		} else {
			item.Sep = append(item.Sep, parser.sourceToken())
		}
	}
	parser.onKeyLine = true
}

func (parser *Parser) blockSequence(sequence *Token) {
	item := sequence.Items[len(sequence.Items)-1]
	switch parser.tokenType {
	case TypeNewline:
		if item.Value != nil {
			end := item.Value.End
			last := lastToken(end)
			if last != nil && last.Type == TypeComment {
				item.Value.End = append(end, parser.sourceToken())
			} else {
				sequence.Items = append(sequence.Items, &CollectionItem{Start: []*Token{parser.sourceToken()}})
			}
		} else {
			item.Start = append(item.Start, parser.sourceToken())
		}
		return
	case TypeSpace, TypeComment:
		if item.Value != nil {
			sequence.Items = append(sequence.Items, &CollectionItem{Start: []*Token{parser.sourceToken()}})
		} else {
			if parser.joinIndentedComment(sequence, item) {
				return
			}
			item.Start = append(item.Start, parser.sourceToken())
		}
		return
	case TypeAnchor, TypeTag:
		if !(item.Value != nil || parser.indent <= sequence.Indent) {
			item.Start = append(item.Start, parser.sourceToken())
			return
		}
	case TypeSeqItemInd:
		if parser.indent == sequence.Indent {
			if item.Value != nil || includesToken(item.Start, TypeSeqItemInd) {
				sequence.Items = append(sequence.Items, &CollectionItem{Start: []*Token{parser.sourceToken()}})
			} else {
				item.Start = append(item.Start, parser.sourceToken())
			}
			return
		}
	}
	if parser.indent > sequence.Indent {
		blockValue := parser.startBlockValue(sequence)
		if blockValue != nil {
			parser.stack = append(parser.stack, blockValue)
			return
		}
	}
	parser.pop(nil)
	parser.step()
}

func (parser *Parser) flowCollection(collection *Token) {
	var item *CollectionItem
	if len(collection.Items) > 0 {
		item = collection.Items[len(collection.Items)-1]
	}
	if parser.tokenType == TypeFlowErrorEnd {
		for {
			parser.pop(nil)
			top := parser.peek(1)
			if top == nil || top.Type != TypeFlowCollection {
				break
			}
		}
		return
	}
	if len(collection.End) == 0 {
		switch parser.tokenType {
		case TypeComma, TypeExplicitKeyInd:
			if item == nil || item.Sep != nil {
				collection.Items = append(collection.Items, &CollectionItem{Start: []*Token{parser.sourceToken()}})
			} else {
				item.Start = append(item.Start, parser.sourceToken())
			}
			return
		case TypeMapValueInd:
			if item == nil || item.Value != nil {
				collection.Items = append(collection.Items, &CollectionItem{Start: []*Token{}, HasKey: true, Key: nil, Sep: []*Token{parser.sourceToken()}})
			} else if item.Sep != nil {
				item.Sep = append(item.Sep, parser.sourceToken())
			} else {
				item.HasKey = true
				item.Key = nil
				item.Sep = []*Token{parser.sourceToken()}
			}
			return
		case TypeSpace, TypeComment, TypeNewline, TypeAnchor, TypeTag:
			if item == nil || item.Value != nil {
				collection.Items = append(collection.Items, &CollectionItem{Start: []*Token{parser.sourceToken()}})
			} else if item.Sep != nil {
				item.Sep = append(item.Sep, parser.sourceToken())
			} else {
				item.Start = append(item.Start, parser.sourceToken())
			}
			return
		case TypeAlias, TypeScalar, TypeSingleQuoted, TypeDoubleQuoted:
			flowScalar := parser.flowScalar(parser.tokenType)
			if item == nil || item.Value != nil {
				collection.Items = append(collection.Items, &CollectionItem{Start: []*Token{}, HasKey: true, Key: flowScalar, Sep: []*Token{}})
			} else if item.Sep != nil {
				parser.stack = append(parser.stack, flowScalar)
			} else {
				item.HasKey = true
				item.Key = flowScalar
				item.Sep = []*Token{}
			}
			return
		case TypeFlowMapEnd, TypeFlowSeqEnd:
			collection.End = append(collection.End, parser.sourceToken())
			return
		}
		blockValue := parser.startBlockValue(collection)
		if blockValue != nil {
			parser.stack = append(parser.stack, blockValue)
		} else {
			parser.pop(nil)
			parser.step()
		}
		return
	}
	parent := parser.peek(2)
	if parent.Type == TypeBlockMap &&
		((parser.tokenType == TypeMapValueInd && parent.Indent == collection.Indent) ||
			(parser.tokenType == TypeNewline && parent.Items[len(parent.Items)-1].Sep == nil)) {
		parser.pop(nil)
		parser.step()
	} else if parser.tokenType == TypeMapValueInd && parent.Type != TypeFlowCollection {
		prev := getPrevProps(parent)
		start := getFirstKeyStartProps(prev)
		fixFlowSeqItems(collection)
		sep := splice(&collection.End, 1)
		sep = append(sep, parser.sourceToken())
		blockMap := &Token{
			Type:   TypeBlockMap,
			Offset: collection.Offset,
			Indent: collection.Indent,
			Items:  []*CollectionItem{{Start: start, HasKey: true, Key: collection, Sep: sep}},
		}
		parser.onKeyLine = true
		parser.stack[len(parser.stack)-1] = blockMap
	} else {
		parser.lineEnd(collection)
	}
}

func (parser *Parser) flowScalar(tokenType TokenType) *Token {
	if parser.onNewLine != nil {
		parser.reportNewLines()
	}
	return &Token{Type: tokenType, Offset: parser.offset, Indent: parser.indent, Source: parser.source}
}

func (parser *Parser) startBlockValue(parent *Token) *Token {
	switch parser.tokenType {
	case TypeAlias, TypeScalar, TypeSingleQuoted, TypeDoubleQuoted:
		return parser.flowScalar(parser.tokenType)
	case TypeBlockScalarHeader:
		return &Token{
			Type:   TypeBlockScalar,
			Offset: parser.offset,
			Indent: parser.indent,
			Props:  []*Token{parser.sourceToken()},
			Source: "",
		}
	case TypeFlowMapStart, TypeFlowSeqStart:
		return &Token{
			Type:      TypeFlowCollection,
			Offset:    parser.offset,
			Indent:    parser.indent,
			FlowStart: parser.sourceToken(),
			Items:     []*CollectionItem{},
			End:       []*Token{},
		}
	case TypeSeqItemInd:
		return &Token{
			Type:   TypeBlockSeq,
			Offset: parser.offset,
			Indent: parser.indent,
			Items:  []*CollectionItem{{Start: []*Token{parser.sourceToken()}}},
		}
	case TypeExplicitKeyInd:
		parser.onKeyLine = true
		prev := getPrevProps(parent)
		start := getFirstKeyStartProps(prev)
		start = append(start, parser.sourceToken())
		return &Token{
			Type:   TypeBlockMap,
			Offset: parser.offset,
			Indent: parser.indent,
			Items:  []*CollectionItem{{Start: start, ExplicitKey: true}},
		}
	case TypeMapValueInd:
		parser.onKeyLine = true
		prev := getPrevProps(parent)
		start := getFirstKeyStartProps(prev)
		return &Token{
			Type:   TypeBlockMap,
			Offset: parser.offset,
			Indent: parser.indent,
			Items:  []*CollectionItem{{Start: start, HasKey: true, Key: nil, Sep: []*Token{parser.sourceToken()}}},
		}
	}
	return nil
}

func (parser *Parser) atIndentedComment(start []*Token, indent int) bool {
	if parser.tokenType != TypeComment {
		return false
	}
	if parser.indent <= indent {
		return false
	}
	for _, token := range start {
		if token.Type != TypeNewline && token.Type != TypeSpace {
			return false
		}
	}
	return true
}

func (parser *Parser) documentEnd(documentEnd *Token) {
	if parser.tokenType == TypeDocMode {
		return
	}
	if documentEnd.End != nil {
		documentEnd.End = append(documentEnd.End, parser.sourceToken())
	} else {
		documentEnd.End = []*Token{parser.sourceToken()}
	}
	if parser.tokenType == TypeNewline {
		parser.pop(nil)
	}
}

func (parser *Parser) lineEnd(token *Token) {
	switch parser.tokenType {
	case TypeComma, TypeDocStart, TypeDocEnd, TypeFlowSeqEnd, TypeFlowMapEnd, TypeMapValueInd:
		parser.pop(nil)
		parser.step()
		return
	case TypeNewline:
		parser.onKeyLine = false
	}
	// all other values are errors
	if token.End != nil {
		token.End = append(token.End, parser.sourceToken())
	} else {
		token.End = []*Token{parser.sourceToken()}
	}
	if parser.tokenType == TypeNewline {
		parser.pop(nil)
	}
}
