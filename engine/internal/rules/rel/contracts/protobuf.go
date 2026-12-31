// Removed RPCs and fields whose wire type changed, with imported message and enum types read from the same revision.
package contracts

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

type protoToken struct {
	value  string
	offset int
}

type protoField struct {
	fieldType string
	offset    int
	// entryKey and entryValue are set for a map.
	entryKey, entryValue string
}

func (f protoField) isMap() bool { return f.entryKey != "" }

type protoMessage struct {
	name   string
	fields *jskit.Map[float64, protoField]
}

type protoRPC struct {
	name   string
	offset int
}

type protoImport struct {
	filename string
	required bool
}

type protoModule struct {
	imports    []protoImport
	messages   []*protoMessage
	enums      []string
	operations []protoRPC
}

var wellKnownProtos = map[string]struct{ messages, enums []string }{
	"google/protobuf/timestamp.proto": {messages: []string{"google.protobuf.Timestamp"}},
	"google/protobuf/duration.proto":  {messages: []string{"google.protobuf.Duration"}},
	"google/protobuf/any.proto":       {messages: []string{"google.protobuf.Any"}},
	"google/protobuf/empty.proto":     {messages: []string{"google.protobuf.Empty"}},
	"google/protobuf/struct.proto": {
		messages: []string{"google.protobuf.Struct", "google.protobuf.Value", "google.protobuf.ListValue"},
		enums:    []string{"google.protobuf.NullValue"},
	},
	"google/protobuf/field_mask.proto": {messages: []string{"google.protobuf.FieldMask"}},
	"google/protobuf/wrappers.proto": {messages: []string{
		"google.protobuf.DoubleValue", "google.protobuf.FloatValue", "google.protobuf.Int64Value",
		"google.protobuf.UInt64Value", "google.protobuf.Int32Value", "google.protobuf.UInt32Value",
		"google.protobuf.BoolValue", "google.protobuf.StringValue", "google.protobuf.BytesValue",
	}},
}

// These use only ASCII classes and literal spaces, so Go's linear-time regexp matches as JavaScript does.
var (
	protoIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	protoRPCHeader  = regexp.MustCompile(`^rpc [a-zA-Z_]\w* \( (?:stream )?(?:\. )?[a-zA-Z_]\w*(?: \. [a-zA-Z_]\w*)* \) returns \( (?:stream )?(?:\. )?[a-zA-Z_]\w*(?: \. [a-zA-Z_]\w*)* \)$`)
	protoFieldLine  = regexp.MustCompile(`^(\.?[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*) ([A-Za-z_]\w*) = (\d+)$`)
	protoMapLine    = regexp.MustCompile(`^[Mm][Aa][Pp] < (\.?[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*) , ?(\.?[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*) > ([A-Za-z_]\w*) = (\d+)$`)
	protoDotSpaces  = regexp.MustCompile(` ?\. ?`)
	protoImportName = regexp.MustCompile(`^["'][A-Za-z0-9_./-]+["']$`)
)

var protoFieldLabels = map[string]bool{"optional": true, "required": true, "repeated": true}

var protoScalarWireType = map[string]string{
	"double": "64-bit", "fixed64": "64-bit", "sfixed64": "64-bit", "float": "32-bit", "fixed32": "32-bit",
	"sfixed32": "32-bit", "int32": "varint", "int64": "varint", "uint32": "varint", "uint64": "varint",
	"sint32": "varint", "sint64": "varint", "bool": "varint", "string": "length-delimited", "bytes": "length-delimited",
}

// protoLexer is the `tokens` expression of the TypeScript, scanned once: a failed comment or string is remembered,
// since a backtracking expression rescans the rest of the file from every later opener.
type protoLexer struct {
	text      string
	noComment bool
	// A quote before failedUntil is escaped within a string that already failed there.
	failedUntil map[byte]int
}

func (l *protoLexer) quoted(start int) (int, bool) {
	quote := l.text[start]
	if start < l.failedUntil[quote] {
		return 0, false
	}
	index := start + 1
	for index < len(l.text) {
		switch l.text[index] {
		case quote:
			return index + 1, true
		case '\\':
			rest := l.text[index+1:]
			if rest == "" || rest[0] == '\n' || rest[0] == '\r' || strings.HasPrefix(rest, "\u2028") || strings.HasPrefix(rest, "\u2029") {
				l.failedUntil[quote] = index
				return 0, false
			}
			index++
		}
		index++
	}
	l.failedUntil[quote] = len(l.text)
	return 0, false
}

func isASCIILetter(character byte) bool {
	return character == '_' || character|0x20 >= 'a' && character|0x20 <= 'z'
}

// end is where the token starting at start ends.
func (l *protoLexer) end(start int) int {
	rest := l.text[start:]
	character := rest[0]
	switch {
	case strings.HasPrefix(rest, "/*") && !l.noComment:
		if length := strings.Index(rest[2:], "*/"); length >= 0 {
			return start + length + 4
		}
		l.noComment = true
	case strings.HasPrefix(rest, "//"):
		if length := strings.IndexAny(rest, "\r\n"); length >= 0 {
			return start + length
		}
		return len(l.text)
	case character == '"' || character == '\'':
		if end, ok := l.quoted(start); ok {
			return end
		}
	case isASCIILetter(character) || isDigit(character):
		end := start + 1
		for end < len(l.text) && (isDigit(l.text[end]) || (!isDigit(character) && isASCIILetter(l.text[end]))) {
			end++
		}
		return end
	}
	_, size := utf8.DecodeRuneInString(rest)
	return start + size
}

func isDigit(character byte) bool { return character >= '0' && character <= '9' }

func protoTokens(text string) []protoToken {
	lexer := &protoLexer{text: text, failedUntil: map[byte]int{}}
	var tokens []protoToken
	for index := 0; index < len(text); {
		character, size := utf8.DecodeRuneInString(text[index:])
		if jskit.IsWhitespace(character) {
			index += size
			continue
		}
		end := lexer.end(index)
		if value := text[index:end]; !strings.HasPrefix(value, "//") && !strings.HasPrefix(value, "/*") {
			tokens = append(tokens, protoToken{value: value, offset: index})
		}
		index = end
	}
	return tokens
}

func joinTokens(statement []protoToken, separator string) string {
	values := make([]string, len(statement))
	for index, token := range statement {
		values[index] = token.value
	}
	return strings.Join(values, separator)
}

type protoBlock int

const (
	protoFile protoBlock = iota
	protoMessageBlock
	protoService
	protoUnknown
)

func protoFail(message string) {
	panic(contractError{message: message})
}

type protoParser struct {
	source      []protoToken
	cursor      int
	module      protoModule
	packageName string
}

func (p *protoParser) serviceMember(statement []protoToken, prefix string) {
	if len(statement) == 0 || statement[0].value == "option" {
		return
	}
	if !protoRPCHeader.MatchString(joinTokens(statement, " ")) {
		protoFail("Invalid Protobuf service member.")
	}
	p.module.operations = append(p.module.operations, protoRPC{name: p.qualified(prefix, statement[1].value), offset: statement[0].offset})
}

func (p *protoParser) qualified(prefix string, name string) string {
	// Scope names are bounded, or deeply nested declarations build quadratically much text.
	if len(prefix) > maxProtoNameBytes {
		protoFail("Maximum call stack size exceeded")
	}
	return prefix + "." + name
}

const (
	maxProtoNameBytes = 64 * 1024
	maxProtoBytes     = 4 * 1024 * 1024
)

func messageFieldStatement(statement []protoToken, message *protoMessage) {
	if len(statement) == 0 {
		return
	}
	end := slices.IndexFunc(statement, func(token protoToken) bool { return token.value == "[" })
	if end < 0 {
		end = len(statement)
	}
	start := 0
	if protoFieldLabels[statement[0].value] {
		start = 1
	}
	text := protoDotSpaces.ReplaceAllString(joinTokens(statement[min(start, end):end], " "), ".")
	offset := statement[0].offset
	if field := protoFieldLine.FindStringSubmatch(text); field != nil {
		message.fields.Set(fieldNumber(field[3]), protoField{fieldType: field[1], offset: offset})
		return
	}
	if field := protoMapLine.FindStringSubmatch(text); field != nil {
		message.fields.Set(fieldNumber(field[4]), protoField{
			fieldType: "map<" + field[1] + ", " + field[2] + ">", offset: offset, entryKey: field[1], entryValue: field[2],
		})
	}
}

// fieldNumber is Number(digits), which is Infinity past the float range.
func fieldNumber(digits string) float64 {
	number, _ := strconv.ParseFloat(digits, 64)
	return number
}

func (p *protoParser) openDeclaration(kind protoBlock, prefix string, statement []protoToken, message *protoMessage, depth int) {
	keyword, name := "", ""
	if len(statement) > 0 {
		keyword = statement[0].value
	}
	if len(statement) > 1 {
		name = statement[1].value
	}
	if kind == protoFile && !slices.Contains([]string{"message", "enum", "service", "extend", "option"}, keyword) {
		protoFail("Unknown top-level Protobuf declaration.")
	}
	fullName := name
	if prefix != "" {
		fullName = p.qualified(prefix, name)
	} else if p.packageName != "" {
		fullName = p.qualified(p.packageName, name)
	}
	if protoIdentifier.MatchString(name) && p.declaredBlock(kind, keyword, fullName, depth) {
		return
	}
	if kind == protoService {
		p.serviceMember(statement, prefix)
	}
	inner := protoUnknown
	if kind == protoMessageBlock && keyword == "oneof" {
		inner = protoMessageBlock
	}
	if keyword != "oneof" {
		message = nil
	}
	p.block(inner, prefix, message, depth+1)
}

func (p *protoParser) declaredBlock(kind protoBlock, keyword string, fullName string, depth int) bool {
	if kind == protoFile && keyword == "service" {
		p.block(protoService, fullName, nil, depth+1)
		return true
	}
	if kind != protoFile && kind != protoMessageBlock {
		return false
	}
	switch keyword {
	case "message":
		child := &protoMessage{name: fullName, fields: jskit.NewMap[float64, protoField]()}
		p.module.messages = append(p.module.messages, child)
		p.block(protoMessageBlock, fullName, child, depth+1)
		return true
	case "enum":
		p.module.enums = append(p.module.enums, fullName)
		p.block(protoUnknown, fullName, nil, depth+1)
		return true
	}
	return false
}

func (p *protoParser) fileStatement(statement []protoToken) {
	if len(statement) == 0 {
		return
	}
	keyword := statement[0].value
	if !slices.Contains([]string{"syntax", "edition", "package", "import", "option"}, keyword) {
		protoFail("Unknown top-level Protobuf statement.")
	}
	if keyword == "package" {
		p.packageName = joinTokens(statement[1:], "")
	}
	if keyword != "import" {
		return
	}
	filename := statement[len(statement)-1].value
	if !protoImportName.MatchString(filename) {
		protoFail("Invalid import in Protobuf source.")
	}
	required := len(statement) < 2 || statement[1].value != "weak"
	p.module.imports = append(p.module.imports, protoImport{filename: filename[1 : len(filename)-1], required: required})
}

func (p *protoParser) finishStatement(kind protoBlock, prefix string, statement []protoToken, message *protoMessage) {
	switch kind {
	case protoFile:
		p.fileStatement(statement)
	case protoService:
		p.serviceMember(statement, prefix)
	}
	if message != nil {
		messageFieldStatement(statement, message)
	}
}

// skipFieldOptions moves past the "]" of a field's options, whose values can hold braces of their own.
func (p *protoParser) skipFieldOptions() {
	for depth := 1; p.cursor < len(p.source) && depth > 0; p.cursor++ {
		switch p.source[p.cursor].value {
		case "[":
			depth++
		case "]":
			depth--
		}
	}
}

func (p *protoParser) block(kind protoBlock, prefix string, message *protoMessage, depth int) {
	checkNesting(depth)
	start := p.cursor
	for p.cursor < len(p.source) {
		at := p.cursor
		p.cursor++
		switch p.source[at].value {
		case "[":
			if kind == protoMessageBlock {
				p.skipFieldOptions()
			}
			continue
		case "}":
			if kind == protoFile {
				protoFail("Unexpected closing brace in Protobuf source.")
			}
			if kind != protoUnknown && at > start {
				protoFail("Incomplete statement in Protobuf source.")
			}
			return
		case "{":
			p.openDeclaration(kind, prefix, p.source[start:at], message, depth)
		case ";":
			p.finishStatement(kind, prefix, p.source[start:at], message)
		default:
			continue
		}
		start = p.cursor
	}
	if kind != protoFile {
		protoFail("Unclosed block in Protobuf source.")
	}
	if len(p.source) > start {
		protoFail("Incomplete statement in Protobuf source.")
	}
}

// parseProto panics with a contractError for a source that is not Protobuf.
func parseProto(text string) protoModule {
	if len(text) > maxProtoBytes {
		protoFail("Maximum call stack size exceeded")
	}
	parser := &protoParser{source: protoTokens(text)}
	parser.block(protoFile, "", nil, 0)
	return parser.module
}

func protobufRPCNames(text string) (names []string, err error) {
	err = contractPanic(func() {
		for _, operation := range parseProto(text).operations {
			names = append(names, operation.name)
		}
	})
	return names, err
}

type protoReader func(side string, file string) (string, bool)

type protoSnapshot struct {
	root                 protoModule
	messages, enums      map[string]bool
	unavailable, missing *jskit.Set[string]
}

type protoVisit struct {
	*protoSnapshot
	side    string
	read    protoReader
	exists  func(side, file string) bool
	seen    map[string]bool
	visited int
}

// maxProtoImports bounds the files one comparison follows.
const maxProtoImports = 4_000

func (v *protoVisit) add(messages []string, enums []string) {
	for _, name := range messages {
		v.messages[name] = true
	}
	for _, name := range enums {
		v.enums[name] = true
	}
}

func (v *protoVisit) imported(candidate string, text string, readable bool, depth int) {
	if !readable {
		// A failed read of a preferred file must not substitute a differently scoped declaration.
		v.unavailable.Add(candidate)
		return
	}
	v.seen[candidate] = true
	err := contractPanic(func() {
		v.visited++
		if v.visited > maxProtoImports {
			protoFail("Maximum call stack size exceeded")
		}
		child := parseProto(text)
		for _, message := range child.messages {
			v.messages[message.name] = true
		}
		v.add(nil, child.enums)
		v.visit(candidate, child, depth+1)
	})
	if err != nil {
		v.unavailable.Add(candidate)
	}
}

func (v *protoVisit) resolveImport(from string, filename string, depth int) bool {
	candidates := []string{posixJoin(path.Dir(from), filename)}
	if candidates[0] != filename {
		candidates = append(candidates, filename)
	}
	for _, candidate := range candidates {
		if path.IsAbs(candidate) || candidate == ".." || strings.HasPrefix(candidate, "../") {
			continue
		}
		if v.seen[candidate] {
			return true
		}
		text, readable := v.read(v.side, candidate)
		if !readable && (v.exists == nil || !v.exists(v.side, candidate)) {
			continue
		}
		v.imported(candidate, text, readable, depth)
		return true
	}
	return false
}

func (v *protoVisit) visit(from string, module protoModule, depth int) {
	checkNesting(depth)
	for _, imported := range module.imports {
		if v.resolveImport(from, imported.filename, depth) || !imported.required {
			continue
		}
		if wellKnown, ok := wellKnownProtos[imported.filename]; ok {
			v.add(wellKnown.messages, wellKnown.enums)
		} else {
			v.missing.Add(imported.filename)
		}
	}
}

func snapshotProto(side, file, text string, read protoReader, exists func(side, file string) bool) *protoSnapshot {
	root := parseProto(text)
	snapshot := &protoSnapshot{
		root: root, messages: map[string]bool{}, enums: map[string]bool{},
		unavailable: jskit.NewSet[string](), missing: jskit.NewSet[string](),
	}
	for _, message := range root.messages {
		snapshot.messages[message.name] = true
	}
	visit := &protoVisit{protoSnapshot: snapshot, side: side, read: read, exists: exists, seen: map[string]bool{file: true}}
	visit.add(nil, root.enums)
	visit.visit(file, root, 0)
	return snapshot
}

// wireType is empty for a type that is not declared.
func (s *protoSnapshot) wireType(scope string, fieldType string) string {
	if scalar, ok := protoScalarWireType[fieldType]; ok {
		return scalar
	}
	named := func(name string) string {
		switch {
		case s.messages[name]:
			return "length-delimited"
		case s.enums[name]:
			return "varint"
		}
		return ""
	}
	if !strings.HasPrefix(fieldType, ".") {
		// The innermost scope wins. A scope longer than any name cannot hold one, which bounds deep packages.
		for end, depth := len(scope), 0; end > 0 && depth < maxNesting; end, depth = strings.LastIndexByte(scope[:end], '.'), depth+1 {
			if found := named(scope[:end] + "." + fieldType); found != "" {
				return found
			}
		}
	}
	return named(strings.TrimPrefix(fieldType, "."))
}

// fieldWireType: against another map its key and value types are compared, against anything else a map is a
// length-delimited message.
func (s *protoSnapshot) fieldWireType(scope string, field protoField, compareEntries bool) string {
	if !field.isMap() {
		return s.wireType(scope, field.fieldType)
	}
	if !compareEntries {
		return "length-delimited"
	}
	key, value := s.wireType(scope, field.entryKey), s.wireType(scope, field.entryValue)
	if key == "" || value == "" {
		return ""
	}
	return "map<" + key + ", " + value + ">"
}

type protoResult struct {
	findings    []*rule.Finding
	unavailable []string
}

// protoRevision is one .proto file before and after the change.
type protoRevision struct{ oldText, newText, file string }

func compareProtobuf(revision protoRevision, read protoReader, movedRPCs map[string]bool, exists func(side, file string) bool) protoResult {
	oldText, newText, file := revision.oldText, revision.newText, revision.file
	before := snapshotProto("old", file, oldText, read, exists)
	after := snapshotProto("new", file, newText, read, exists)
	nextMessages := map[string]*protoMessage{}
	for _, message := range after.root.messages {
		nextMessages[message.name] = message
	}
	nextRPCs := map[string]bool{}
	for _, operation := range after.root.operations {
		nextRPCs[operation.name] = true
	}
	oldLines, newLines := newLineIndex(oldText), newLineIndex(newText)
	var result protoResult
	for _, operation := range before.root.operations {
		if nextRPCs[operation.name] || movedRPCs[operation.name] {
			continue
		}
		result.findings = append(result.findings, locatedFinding(oldLines.position(operation.offset), "api-removed-operation", "old",
			"Protobuf RPC "+operation.name+" was removed."))
	}
	unresolvedTypeChange := false
	for _, message := range before.root.messages {
		next := nextMessages[message.name]
		if next == nil {
			continue
		}
		for _, number := range message.fields.Keys() {
			field, _ := message.fields.Get(number)
			replacement, ok := next.fields.Get(number)
			if !ok {
				continue
			}
			compareEntries := field.isMap() && replacement.isMap()
			oldType := before.fieldWireType(message.name, field, compareEntries)
			newType := after.fieldWireType(message.name, replacement, compareEntries)
			if oldType == "" || newType == "" {
				unresolvedTypeChange = unresolvedTypeChange || field.fieldType != replacement.fieldType
				continue
			}
			if oldType == newType {
				continue
			}
			result.findings = append(result.findings, locatedFinding(newLines.position(replacement.offset), "api-type-changed", "new",
				"Protobuf field "+message.name+" #"+jskit.NumberToString(number)+" changed from "+field.fieldType+" ("+oldType+") to "+
					replacement.fieldType+" ("+newType+")."))
			if len(result.findings) > maxProtoFindings {
				protoFail("Maximum call stack size exceeded")
			}
		}
	}
	unavailable := jskit.NewSet(before.unavailable.Values()...)
	addAll := func(names []string, keep func(string) bool) {
		for _, name := range names {
			if keep(name) {
				unavailable.Add(name)
			}
		}
	}
	addAll(after.unavailable.Values(), func(string) bool { return true })
	addAll(before.missing.Values(), func(name string) bool { return !after.missing.Has(name) })
	addAll(after.missing.Values(), func(name string) bool { return !before.missing.Has(name) })
	if unresolvedTypeChange {
		addAll(before.missing.Values(), after.missing.Has)
	}
	result.unavailable = unavailable.Values()
	return result
}

const maxProtoFindings = 10_000
