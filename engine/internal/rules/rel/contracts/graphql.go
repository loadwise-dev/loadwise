// Breaking changes between two versions of a GraphQL schema written in SDL. Reads only the type-system subset.
package contracts

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

type sdlToken struct {
	value        string
	line, column int
}

type typeReference struct {
	kind string // list, nonNull or named
	of   *typeReference
	name string
}

type location struct {
	line, column int
}

type inputValue struct {
	location
	name       string
	valueType  *typeReference
	hasDefault bool
}

type fieldDefinition struct {
	inputValue
	args *jskit.Map[string, *inputValue]
}

type enumValueDefinition struct {
	location
	name string
}

type typeDefinition struct {
	location
	kind   string
	name   string
	fields *jskit.Map[string, *fieldDefinition]
	values *jskit.Map[string, *enumValueDefinition]
}

type sdlDocument struct {
	types          *jskit.Map[string, *typeDefinition]
	rootNames      map[string]string
	explicitSchema bool
}

func (document *sdlDocument) rootName(implicit string) string {
	declared, found := document.rootNames[strings.ToLower(implicit)]
	if found || document.explicitSchema {
		return declared
	}
	return implicit
}

var definitionKeywords = map[string]bool{"type": true, "interface": true, "input": true, "enum": true, "union": true, "scalar": true, "schema": true, "directive": true}

var rootOperationNames = []string{"Query", "Mutation", "Subscription"}

// isJavaScriptSpace is \s in a JavaScript regular expression.
func isJavaScriptSpace(character rune) bool {
	switch character {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return character >= 0x2000 && character <= 0x200a
}

func isASCIIDigit(character byte) bool {
	return character >= '0' && character <= '9'
}

func isNameStart(character byte) bool {
	return character == '_' || (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z')
}

// sdlLexer remembers a string that never closed: searching for its end again from each later quote takes quadratic
// time.
type sdlLexer struct {
	text string
	// Every quote before quoteFailedAt is escaped inside a string that already failed there.
	quoteFailedAt int
	noBlockEnd    bool
}

// blockStringLength matches """(?:\\"""|[\s\S])*?""" at the start of text.
func blockStringLength(text string) (int, bool) {
	for index := 3; index < len(text); {
		switch {
		case strings.HasPrefix(text[index:], `\"""`):
			index += 4
		case strings.HasPrefix(text[index:], `"""`):
			return index + 3, true
		default:
			_, size := utf8.DecodeRuneInString(text[index:])
			index += size
		}
	}
	return 0, false
}

// tokenLength is the length of the token at offset, and whether the token is ignored (white space, commas, or a comment
// without a U+2028 or U+2029 in it).
func (lexer *sdlLexer) tokenLength(offset int) (int, bool) {
	rest := lexer.text[offset:]
	if strings.HasPrefix(rest, `"""`) && !lexer.noBlockEnd {
		if length, ok := blockStringLength(rest); ok {
			return length, false
		}
		lexer.noBlockEnd = true
	}
	if rest[0] == '"' && offset >= lexer.quoteFailedAt {
		length, ok := quotedLength(rest)
		if ok {
			return length, false
		}
		lexer.quoteFailedAt = offset + length
	}
	switch {
	case rest[0] == '#':
		length := strings.IndexAny(rest, "\r\n")
		if length < 0 {
			length = len(rest)
		}
		return length, !strings.ContainsAny(rest[:length], "\u2028\u2029")
	case strings.HasPrefix(rest, "..."):
		return 3, false
	case strings.ContainsRune("!$&():=@[]{|}", rune(rest[0])):
		return 1, false
	case isNameStart(rest[0]):
		length := 1
		for length < len(rest) && (isNameStart(rest[length]) || isASCIIDigit(rest[length])) {
			length++
		}
		return length, false
	case isASCIIDigit(rest[0]) || (rest[0] == '-' && len(rest) > 1 && isASCIIDigit(rest[1])):
		length := 1
		if rest[0] == '-' {
			length = 2
		}
		for length < len(rest) && (isASCIIDigit(rest[length]) || strings.ContainsRune(".eE+-", rune(rest[length]))) {
			length++
		}
		return length, false
	}
	length := 0
	for length < len(rest) {
		character, size := utf8.DecodeRuneInString(rest[length:])
		if character != ',' && !isJavaScriptSpace(character) {
			break
		}
		length += size
	}
	if length > 0 {
		return length, true
	}
	_, size := utf8.DecodeRuneInString(rest)
	return size, false
}

// quotedLength matches "(?:[^"\\\n]|\\.)*" at the start of text; where it does not, the length is up to the failure.
func quotedLength(text string) (int, bool) {
	for index := 1; index < len(text); {
		switch text[index] {
		case '"':
			return index + 1, true
		case '\n':
			return index, false
		case '\\':
			escaped, size := utf8.DecodeRuneInString(text[index+1:])
			if size == 0 || escaped == '\n' || escaped == '\r' || escaped == 0x2028 || escaped == 0x2029 {
				return index, false
			}
			index += 1 + size
		default:
			_, size := utf8.DecodeRuneInString(text[index:])
			index += size
		}
	}
	return len(text), false
}

func utf16Length(text string) int {
	length := 0
	for _, character := range text {
		length += utf16.RuneLen(character)
	}
	return length
}

func tokenize(text string) []sdlToken {
	var tokens []sdlToken
	lexer := &sdlLexer{text: text}
	line, lineStart, position := 1, 0, 0
	for offset := 0; offset < len(text); {
		length, ignored := lexer.tokenLength(offset)
		value := text[offset : offset+length]
		if !ignored {
			// JavaScript matches one UTF-16 code unit of a character outside the BMP at a time.
			if character, _ := utf8.DecodeRuneInString(value); length == len(value) && utf16.RuneLen(character) == 2 && utf8.RuneLen(character) == length {
				tokens = append(tokens, sdlToken{value: "\ufffd", line: line, column: position - lineStart + 1}, sdlToken{value: "\ufffd", line: line, column: position - lineStart + 2})
			} else {
				tokens = append(tokens, sdlToken{value: value, line: line, column: position - lineStart + 1})
			}
		}
		rest, passed := value, 0
		for newline := strings.IndexByte(rest, '\n'); newline >= 0; newline = strings.IndexByte(rest, '\n') {
			line++
			passed += utf16Length(rest[:newline]) + 1
			lineStart = position + passed
			rest = rest[newline+1:]
		}
		position += utf16Length(value)
		offset += length
	}
	return tokens
}

func isStringToken(token *sdlToken) bool {
	return token != nil && strings.HasPrefix(token.value, `"`)
}

func isNameToken(token *sdlToken) bool {
	return token != nil && token.value != "" && isNameStart(token.value[0])
}

// contractError is a failure deep in a comparison, which panics with it; recoverContractError turns it into an error.
type contractError struct{ message string }

// operationDocumentError marks a client GraphQL operation document so it is skipped quietly without hiding broken schemas.
type operationDocumentError struct{ message string }

func (e operationDocumentError) Error() string { return e.message }

var operationDocumentStarts = map[string]bool{
	"query": true, "mutation": true, "subscription": true, "fragment": true, "{": true,
}

func recoverContractError(err *error) {
	switch failure := recover().(type) {
	case nil:
	case contractError:
		*err = errors.New(failure.message)
	case operationDocumentError:
		*err = failure
	default:
		panic(failure)
	}
}

// maxNesting bounds the recursion a document controls. JavaScript runs out of stack at about this depth and throws;
// Go would grow the stack to its limit and end the process.
const maxNesting = 5_000

func checkNesting(depth int) {
	if depth > maxNesting {
		panic(contractError{message: "Maximum call stack size exceeded"})
	}
}

type sdlParser struct {
	tokens []sdlToken
	index  int
}

func (p *sdlParser) peek() *sdlToken {
	if p.index < len(p.tokens) {
		return &p.tokens[p.index]
	}
	return nil
}

func (p *sdlParser) next() *sdlToken {
	token := p.peek()
	p.index++
	return token
}

func (p *sdlParser) fail(message string) {
	at := "end of file"
	if token := p.peek(); token != nil {
		at = strconv.Itoa(token.line)
	}
	panic(contractError{message: message + " at line " + at})
}

func (p *sdlParser) accept(value string) bool {
	if token := p.peek(); token == nil || token.value != value {
		return false
	}
	p.index++
	return true
}

func (p *sdlParser) expect(value string) {
	if !p.accept(value) {
		p.fail(`Expected "` + value + `"`)
	}
}

func (p *sdlParser) skipDescription() {
	for isStringToken(p.peek()) {
		p.index++
	}
}

func (p *sdlParser) name() *sdlToken {
	if !isNameToken(p.peek()) {
		p.fail("Expected a name")
	}
	return p.next()
}

var closers = map[string]string{"[": "]", "{": "}", "(": ")"}

// skipValue skips a balanced value such as a default or a directive argument.
func (p *sdlParser) skipValue() {
	token := p.next()
	if token == nil {
		p.fail("Unexpected end of file")
	}
	if _, opens := closers[token.value]; !opens {
		return
	}
	for depth := 1; depth > 0; {
		inner := p.next()
		if inner == nil {
			p.fail("Unbalanced brackets")
		}
		if _, opens := closers[inner.value]; opens {
			depth++
		} else if inner.value == "]" || inner.value == "}" || inner.value == ")" {
			depth--
		}
	}
}

func (p *sdlParser) skipDirectives() {
	for p.accept("@") {
		p.name()
		if token := p.peek(); token != nil && token.value == "(" {
			p.skipValue()
		}
	}
}

func (p *sdlParser) typeReference(depth int) *typeReference {
	checkNesting(depth)
	var reference *typeReference
	if p.accept("[") {
		reference = &typeReference{kind: "list", of: p.typeReference(depth + 1)}
		p.expect("]")
	} else {
		reference = &typeReference{kind: "named", name: p.name().value}
	}
	if p.accept("!") {
		return &typeReference{kind: "nonNull", of: reference}
	}
	return reference
}

func (p *sdlParser) inputValue() *inputValue {
	p.skipDescription()
	token := p.name()
	p.expect(":")
	valueType := p.typeReference(0)
	hasDefault := p.accept("=")
	if hasDefault {
		p.skipValue()
	}
	p.skipDirectives()
	return &inputValue{location: location{token.line, token.column}, name: token.value, valueType: valueType, hasDefault: hasDefault}
}

func (p *sdlParser) argumentList() *jskit.Map[string, *inputValue] {
	args := jskit.NewMap[string, *inputValue]()
	if !p.accept("(") {
		return args
	}
	for !p.accept(")") {
		argument := p.inputValue()
		args.Set(argument.name, argument)
	}
	return args
}

func (p *sdlParser) fieldList(isInput bool) *jskit.Map[string, *fieldDefinition] {
	fields := jskit.NewMap[string, *fieldDefinition]()
	if !p.accept("{") {
		return fields
	}
	for !p.accept("}") {
		p.skipDescription()
		token := p.name()
		args := jskit.NewMap[string, *inputValue]()
		if !isInput {
			args = p.argumentList()
		}
		p.expect(":")
		valueType := p.typeReference(0)
		hasDefault := p.accept("=")
		if hasDefault {
			p.skipValue()
		}
		p.skipDirectives()
		fields.Set(token.value, &fieldDefinition{
			inputValue: inputValue{location: location{token.line, token.column}, name: token.value, valueType: valueType, hasDefault: hasDefault},
			args:       args,
		})
	}
	return fields
}

func (p *sdlParser) enumValues() *jskit.Map[string, *enumValueDefinition] {
	values := jskit.NewMap[string, *enumValueDefinition]()
	if !p.accept("{") {
		return values
	}
	for !p.accept("}") {
		p.skipDescription()
		token := p.name()
		p.skipDirectives()
		values.Set(token.value, &enumValueDefinition{location: location{token.line, token.column}, name: token.value})
	}
	return values
}

func definitionFor(types *jskit.Map[string, *typeDefinition], kind string, token *sdlToken) *typeDefinition {
	if existing, ok := types.Get(token.value); ok {
		return existing
	}
	created := &typeDefinition{
		location: location{token.line, token.column},
		kind:     kind,
		name:     token.value,
		fields:   jskit.NewMap[string, *fieldDefinition](),
		values:   jskit.NewMap[string, *enumValueDefinition](),
	}
	types.Set(token.value, created)
	return created
}

func (p *sdlParser) definitionKeyword(atStart bool, extended bool) *sdlToken {
	keyword := p.next()
	if keyword == nil {
		panic(contractError{message: `Unexpected end of file after "extend"`})
	}
	if !definitionKeywords[keyword.value] {
		message := `"` + keyword.value + `" at line ` + strconv.Itoa(keyword.line) + " is not a type-system definition"
		if atStart && !extended && operationDocumentStarts[keyword.value] {
			panic(operationDocumentError{message: message})
		}
		panic(contractError{message: message})
	}
	return keyword
}

func (p *sdlParser) parseDefinition(document *sdlDocument, atStart bool) {
	p.skipDescription()
	if p.peek() == nil {
		return
	}
	extended := p.accept("extend")
	keyword := p.definitionKeyword(atStart, extended)
	switch keyword.value {
	case "schema":
		p.skipDirectives()
		if !extended {
			document.explicitSchema = true
		}
		// `extend schema @link(...)` with no operation types opens every Apollo Federation 2 subgraph.
		if token := p.peek(); extended && (token == nil || token.value != "{") {
			return
		}
		p.expect("{")
		for !p.accept("}") {
			operation := p.name().value
			p.expect(":")
			document.rootNames[operation] = p.name().value
		}
		return
	case "directive":
		p.expect("@")
		p.name()
		p.argumentList()
		p.accept("repeatable")
		p.expect("on")
		p.accept("|")
		p.name()
		for p.accept("|") {
			p.name()
		}
		return
	}
	definition := definitionFor(document.types, keyword.value, p.name())
	p.skipImplementedInterfaces()
	p.skipDirectives()
	switch keyword.value {
	case "enum":
		values := p.enumValues()
		values.Each(func(name string, value *enumValueDefinition) { definition.values.Set(name, value) })
	case "union":
		if p.accept("=") {
			p.accept("|")
			for {
				member := p.name()
				definition.values.Set(member.value, &enumValueDefinition{location: location{member.line, member.column}, name: member.value})
				if !p.accept("|") {
					break
				}
			}
		}
	case "scalar":
	default:
		fields := p.fieldList(keyword.value == "input")
		fields.Each(func(name string, field *fieldDefinition) { definition.fields.Set(name, field) })
	}
}

// isInterfaceName: the legacy `implements A, B` form arrives without its commas, so a name that does not start the
// next definition is another interface.
func isInterfaceName(token *sdlToken) bool {
	return isNameToken(token) && !definitionKeywords[token.value] && token.value != "extend"
}

func (p *sdlParser) skipImplementedInterfaces() {
	if p.accept("implements") {
		p.accept("&")
		p.name()
		for p.accept("&") || isInterfaceName(p.peek()) {
			p.name()
		}
	}
}

func parseSdl(text string) (document *sdlDocument, err error) {
	parser := &sdlParser{tokens: tokenize(text)}
	document = &sdlDocument{types: jskit.NewMap[string, *typeDefinition](), rootNames: map[string]string{}}
	defer recoverContractError(&err)
	atStart := true
	for parser.peek() != nil {
		parser.parseDefinition(document, atStart)
		atStart = false
	}
	return document, nil
}

func typeText(reference *typeReference) string {
	switch reference.kind {
	case "list":
		return "[" + typeText(reference.of) + "]"
	case "nonNull":
		return typeText(reference.of) + "!"
	}
	return reference.name
}

// isSubtype reports whether every value of candidate is also a value of target.
func isSubtype(candidate *typeReference, target *typeReference) bool {
	switch {
	case target.kind == "nonNull":
		return candidate.kind == "nonNull" && isSubtype(candidate.of, target.of)
	case candidate.kind == "nonNull":
		return isSubtype(candidate.of, target)
	case target.kind == "list":
		return candidate.kind == "list" && isSubtype(candidate.of, target.of)
	}
	return candidate.kind == "named" && candidate.name == target.name
}

func unwrapNonNull(reference *typeReference) *typeReference {
	if reference.kind == "nonNull" {
		return reference.of
	}
	return reference
}

type graphqlReport func(ruleID string, side string, at location, message string)

func compareInputValue(report graphqlReport, label string, oldValue *inputValue, newValue *inputValue) {
	widened := unwrapNonNull(newValue.valueType)
	if oldValue == nil {
		if newValue.valueType.kind == "nonNull" && !newValue.hasDefault {
			report("api-required-input", "new", newValue.location, label+" is new and non-null without a default. Clients that omit it get a validation error.")
		}
		return
	}
	if isSubtype(oldValue.valueType, newValue.valueType) {
		if newValue.valueType.kind == "nonNull" && oldValue.hasDefault && !newValue.hasDefault {
			report("api-required-input", "new", newValue.location, label+" lost its default. Clients that omit it now get a validation error.")
		}
		return
	}
	becameRequired := newValue.valueType.kind == "nonNull" && isSubtype(oldValue.valueType, widened) && !newValue.hasDefault
	ruleID, omitted := "api-type-changed", ""
	if becameRequired {
		ruleID, omitted = "api-required-input", "or omit it "
	}
	report(ruleID, "new", newValue.location,
		label+" changed from "+typeText(oldValue.valueType)+" to "+typeText(newValue.valueType)+". Clients that send the old type "+omitted+"get a validation error.")
}

func compareArguments(report graphqlReport, label string, oldField *fieldDefinition, newField *fieldDefinition) {
	oldField.args.Each(func(name string, oldArgument *inputValue) {
		if !newField.args.Has(name) {
			report("api-removed-field", "old", oldArgument.location, "Argument "+label+"("+name+") was removed. Clients that pass it get a validation error.")
		}
	})
	newField.args.Each(func(name string, newArgument *inputValue) {
		oldArgument, _ := oldField.args.Get(name)
		compareInputValue(report, "Argument "+label+"("+name+")", oldArgument, newArgument)
	})
}

func compareTypeFields(report graphqlReport, oldType *typeDefinition, newType *typeDefinition, isOperation bool) {
	typeName := oldType.name
	isInput := oldType.kind == "input"
	oldType.fields.Each(func(fieldName string, oldField *fieldDefinition) {
		label := typeName + "." + fieldName
		newField, found := newType.fields.Get(fieldName)
		if !found {
			ruleID, noun, clients := "api-removed-field", "Field", "Clients that select it"
			if isOperation {
				ruleID, noun, clients = "api-removed-operation", "Operation", "Clients that call it"
			}
			if isInput {
				clients = "Clients that send it"
			}
			report(ruleID, "old", oldField.location, noun+" "+label+" was removed. "+clients+" get a validation error.")
			return
		}
		if isInput {
			compareInputValue(report, "Input field "+label, &oldField.inputValue, &newField.inputValue)
		} else if !isSubtype(newField.valueType, oldField.valueType) {
			report("api-type-changed", "new", newField.location,
				"Field "+label+" changed from "+typeText(oldField.valueType)+" to "+typeText(newField.valueType)+". Clients that rely on the old type break.")
		}
		compareArguments(report, label, oldField, newField)
	})
	if isInput {
		newType.fields.Each(func(fieldName string, newField *fieldDefinition) {
			if !oldType.fields.Has(fieldName) {
				compareInputValue(report, "Input field "+typeName+"."+fieldName, nil, &newField.inputValue)
			}
		})
	}
}

func compareGraphql(oldText string, newText string) ([]*rule.Finding, error) {
	oldDocument, err := parseSdl(oldText)
	if err != nil {
		return nil, err
	}
	newDocument, err := parseSdl(newText)
	if err != nil {
		return nil, err
	}
	roots := map[string]string{}
	for _, name := range rootOperationNames {
		if root := oldDocument.rootName(name); root != "" {
			roots[root] = newDocument.rootName(name)
		}
	}
	findings := []*rule.Finding{}
	report := func(ruleID string, side string, at location, message string) {
		findings = append(findings, rule.EmptyFinding().
			Set("ruleId", ruleID).
			Set("side", side).
			Set("line", at.line).
			Set("column", at.column).
			Set("message", message))
	}
	oldDocument.types.Each(func(typeName string, oldType *typeDefinition) {
		target, isRoot := roots[typeName]
		// Changing a schema mapping can remove operations even when both named types survive.
		// Keep comparing their named fields separately for clients using fragments.
		if isRoot && oldType.kind == "type" && target != typeName {
			if target == "" {
				compareTypeFields(report, oldType, &typeDefinition{fields: jskit.NewMap[string, *fieldDefinition]()}, true)
			} else if newRoot, exists := newDocument.types.Get(target); exists && newRoot.kind == "type" {
				compareTypeFields(report, oldType, newRoot, true)
			}
		}
		newType, found := newDocument.types.Get(typeName)
		if !found {
			report("api-removed-field", "old", oldType.location, oldType.kind+" "+typeName+" was removed. Clients that query, send or select it get a validation error.")
			return
		}
		if oldType.kind != newType.kind {
			report("api-type-changed", "new", newType.location, typeName+" changed from "+oldType.kind+" to "+newType.kind+".")
			return
		}
		compareTypeFields(report, oldType, newType, isRoot && target == typeName && oldType.kind == "type")
		oldType.values.Each(func(valueName string, oldValue *enumValueDefinition) {
			if newType.values.Has(valueName) {
				return
			}
			if oldType.kind == "union" {
				report("api-removed-field", "old", oldValue.location, valueName+" is no longer a member of union "+typeName+". Clients that spread on "+valueName+" never match it.")
				return
			}
			report("api-enum-value-removed", "old", oldValue.location, "Enum value "+typeName+"."+valueName+" was removed. Clients that send it, or that handle it in a response, break.")
		})
	})
	return findings, nil
}
